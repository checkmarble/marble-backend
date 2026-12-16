package sargen

import (
	"context"
	"mime"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gocloud.dev/blob"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// CaseFileReader lists the files attached to a case.
type CaseFileReader interface {
	GetCasesFileByCaseId(ctx context.Context, exec repositories.Executor, caseId string) ([]models.CaseFile, error)
}

// blobAttributeReader is an optional capability of BlobStore to read size and
// content type metadata without downloading the file bytes.
type blobAttributeReader interface {
	GetBlobAttributes(ctx context.Context, bucketUrl, key string) (blob.Attributes, error)
}

type prefetchedFileMeta struct {
	mimeType string
	size     *int64
}

func documentConstraintsOf(format core.Format) core.DocumentConstraints {
	if c, ok := format.(core.DocumentConstrainer); ok {
		out := c.DocumentConstraints()
		if out.DeliveryModes == nil {
			out.DeliveryModes = []models.SarDocumentDeliveryMode{}
		}
		if out.AllowedMimeTypes == nil {
			out.AllowedMimeTypes = []string{}
		}
		if out.IdentityTypeCodes == nil {
			out.IdentityTypeCodes = []string{}
		}
		return out
	}
	return core.DocumentConstraints{
		DeliveryModes:     []models.SarDocumentDeliveryMode{models.SarDeliveryModeListedOnly},
		AllowedMimeTypes:  []string{},
		IdentityTypeCodes: []string{},
	}
}

// ListDocuments returns the case's files merged with the SAR's linked
// attachment metadata, format constraints and export invalidation status.
// It never performs cloud-storage RPCs on unselected files.
func (uc *Usecase) ListDocuments(ctx context.Context, declarationId uuid.UUID) (core.DocumentsState, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, declarationId)
	if err != nil {
		return core.DocumentsState{}, err
	}
	format, err := uc.formatOf(d)
	if err != nil {
		return core.DocumentsState{}, err
	}
	return uc.buildDocumentsState(ctx, exec, d, format)
}

// UpdateDocuments applies link/unlink and attachment metadata updates under an
// optimistic version lock. Outside Pending it refuses with sar_locked; invalid
// updates (limits, unknown case files, unavailable file metadata, missing
// conditional identity details) are refused with sar_documents_invalid. Changes
// bump the SAR version so stale exports cannot be filed.
//
// Cloud-storage metadata lookups for newly selected files run before acquiring
// the declaration row lock so network I/O never extends the transaction.
func (uc *Usecase) UpdateDocuments(ctx context.Context, declarationId uuid.UUID, version int,
	updates []core.DocumentUpdate,
) (core.DeclarationState, core.DocumentsState, error) {
	exec := uc.executorFactory.NewExecutor()
	loaded, err := uc.loadDeclaration(ctx, exec, declarationId)
	if err != nil {
		return core.DeclarationState{}, core.DocumentsState{}, err
	}

	// Prefetch blob metadata outside the write transaction only for files being
	// selected that are not already linked with stored metadata.
	prefetched, err := uc.prefetchSelectedFileMeta(ctx, exec, loaded, updates)
	if err != nil {
		return core.DeclarationState{}, core.DocumentsState{}, err
	}

	var sarState core.DeclarationState
	var docsState core.DocumentsState
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, declarationId)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
			return err
		}
		if err := requirePending(d); err != nil {
			return err
		}
		if err := uc.requireNoActiveJob(ctx, tx, declarationId); err != nil {
			return err
		}
		if d.Version != version {
			return models.ErrSarVersionConflict
		}
		format, err := uc.formatOf(d)
		if err != nil {
			return err
		}
		constraints := documentConstraintsOf(format)

		caseFiles, err := uc.listCaseFiles(ctx, tx, d.CaseId)
		if err != nil {
			return err
		}
		filesById := make(map[uuid.UUID]models.CaseFile, len(caseFiles))
		for _, cf := range caseFiles {
			if id, parseErr := uuid.Parse(cf.Id); parseErr == nil {
				filesById[id] = cf
			}
		}

		existingRows, err := uc.repository.ListSarDeclarationDocuments(ctx, tx, d.Id)
		if err != nil {
			return err
		}
		existingById := make(map[uuid.UUID]models.SarDeclarationDocument, len(existingRows))
		for _, row := range existingRows {
			existingById[row.CaseFileId] = row
		}

		// Build the proposed final set of linked documents in memory before writing.
		proposed := make(map[uuid.UUID]models.SarDeclarationDocument, len(existingById))
		for k, v := range existingById {
			proposed[k] = v
		}

		now := uc.now().UTC().Truncate(time.Microsecond)
		var issues []core.Issue
		for _, u := range updates {
			cf, ok := filesById[u.CaseFileId]
			if !ok {
				issues = append(issues, core.Issue{
					Path:     core.Path("documents." + u.CaseFileId.String()),
					Code:     "unknown_case_file",
					Severity: core.SeverityBlocking,
					Message:  "case file does not belong to this case",
				})
				continue
			}
			if !u.Selected {
				delete(proposed, u.CaseFileId)
				continue
			}
			doc, hadExisting := proposed[u.CaseFileId]
			if !hadExisting {
				meta, ok := prefetched[u.CaseFileId]
				if !ok {
					if prev, hadPrev := existingById[u.CaseFileId]; hadPrev {
						meta = prefetchedFileMeta{mimeType: prev.MimeType, size: prev.Size}
					} else {
						meta = prefetchedFileMeta{mimeType: detectMimeFromFilename(cf.FileName)}
					}
				}
				doc = models.SarDeclarationDocument{
					DeclarationId: d.Id,
					CaseFileId:    u.CaseFileId,
					MimeType:      meta.mimeType,
					Size:          meta.size,
					Source:        models.SarDocumentSourceCaseFile,
					CreatedAt:     now,
				}
				if len(constraints.DeliveryModes) > 0 {
					def := constraints.DeliveryModes[0]
					doc.DeliveryMode = &def
				}
			} else if doc.Size == nil || doc.MimeType == "" {
				if meta, ok := prefetched[u.CaseFileId]; ok {
					if doc.Size == nil {
						doc.Size = meta.size
					}
					if doc.MimeType == "" {
						doc.MimeType = meta.mimeType
					}
				}
			}
			if u.DeliveryModeSet {
				doc.DeliveryMode = u.DeliveryMode
			}
			if u.AttachmentTypeSet {
				doc.AttachmentType = trimOptionalString(u.AttachmentType)
			}
			if u.LabelSet {
				doc.Label = trimOptionalString(u.Label)
			}
			if u.IdentityDetailsSet {
				doc.IdentityDetails = normalizeIdentityDetails(u.IdentityDetails)
			}
			doc.UpdatedAt = now
			proposed[u.CaseFileId] = doc
		}

		issues = append(issues, validateLinkedDocuments(proposed, constraints)...)
		if len(issues) > 0 {
			return NewIssuesError(models.SarCodeDocumentsInvalid, issues)
		}

		changed := false
		// Remove deselected rows.
		for id := range existingById {
			if _, stillSelected := proposed[id]; !stillSelected {
				if err := uc.repository.DeleteSarDeclarationDocument(ctx, tx, d.Id, id); err != nil {
					return err
				}
				changed = true
			}
		}
		// Upsert newly selected or modified rows.
		for id, doc := range proposed {
			prev, existed := existingById[id]
			if !existed || !sarDocumentEqual(prev, doc) {
				if err := uc.repository.UpsertSarDeclarationDocument(ctx, tx, doc); err != nil {
					return err
				}
				changed = true
			}
		}

		if changed {
			newVersion, err := uc.repository.BumpSarDeclarationVersion(ctx, tx, d.Id, version)
			if err != nil {
				return err
			}
			d.Version = newVersion
		}

		sarState, err = uc.buildState(ctx, tx, d)
		if err != nil {
			return err
		}
		docsState, err = uc.buildDocumentsState(ctx, tx, d, format)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, core.DocumentsState{}, err
	}
	return sarState, docsState, nil
}

func (uc *Usecase) prefetchSelectedFileMeta(
	ctx context.Context, exec repositories.Executor, d models.SarDeclaration, updates []core.DocumentUpdate,
) (map[uuid.UUID]prefetchedFileMeta, error) {
	need := map[uuid.UUID]bool{}
	for _, u := range updates {
		if u.Selected {
			need[u.CaseFileId] = true
		}
	}
	if len(need) == 0 {
		return nil, nil
	}
	existingRows, err := uc.repository.ListSarDeclarationDocuments(ctx, exec, d.Id)
	if err != nil {
		return nil, err
	}
	for _, row := range existingRows {
		if row.Size != nil && row.MimeType != "" {
			delete(need, row.CaseFileId)
		}
	}
	if len(need) == 0 {
		return nil, nil
	}
	caseFiles, err := uc.listCaseFiles(ctx, exec, d.CaseId)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]prefetchedFileMeta, len(need))
	for _, cf := range caseFiles {
		id, parseErr := uuid.Parse(cf.Id)
		if parseErr != nil || !need[id] {
			continue
		}
		mimeType, size := uc.resolveCaseFileMeta(ctx, cf)
		out[id] = prefetchedFileMeta{mimeType: mimeType, size: size}
	}
	return out, nil
}

func (uc *Usecase) buildDocumentsState(
	ctx context.Context, exec repositories.Executor, d models.SarDeclaration, format core.Format,
) (core.DocumentsState, error) {
	constraints := documentConstraintsOf(format)
	caseFiles, err := uc.listCaseFiles(ctx, exec, d.CaseId)
	if err != nil {
		return core.DocumentsState{}, err
	}
	linkedRows, err := uc.repository.ListSarDeclarationDocuments(ctx, exec, d.Id)
	if err != nil {
		return core.DocumentsState{}, err
	}
	linkedById := make(map[uuid.UUID]models.SarDeclarationDocument, len(linkedRows))
	for _, row := range linkedRows {
		linkedById[row.CaseFileId] = row
	}

	docs := make([]core.DeclarationDocumentView, 0, len(caseFiles))
	for _, cf := range caseFiles {
		fileId, parseErr := uuid.Parse(cf.Id)
		if parseErr != nil {
			continue
		}
		if linked, ok := linkedById[fileId]; ok {
			mimeType := linked.MimeType
			if mimeType == "" {
				mimeType = detectMimeFromFilename(cf.FileName)
			}
			source := linked.Source
			if source == "" {
				source = models.SarDocumentSourceCaseFile
			}
			docs = append(docs, core.DeclarationDocumentView{
				CaseFileId:      fileId,
				FileName:        cf.FileName,
				MimeType:        mimeType,
				Size:            linked.Size,
				Source:          source,
				SourceLabel:     linked.SourceLabel,
				CreatedAt:       cf.CreatedAt,
				Selected:        true,
				DeliveryMode:    linked.DeliveryMode,
				AttachmentType:  linked.AttachmentType,
				Label:           linked.Label,
				IdentityDetails: linked.IdentityDetails,
			})
			continue
		}
		docs = append(docs, core.DeclarationDocumentView{
			CaseFileId: fileId,
			FileName:   cf.FileName,
			MimeType:   detectMimeFromFilename(cf.FileName),
			Size:       nil,
			Source:     models.SarDocumentSourceCaseFile,
			CreatedAt:  cf.CreatedAt,
			Selected:   false,
		})
	}

	exportInvalidated, err := uc.isExportInvalidatedByDocuments(ctx, exec, d, linkedRows)
	if err != nil {
		return core.DocumentsState{}, err
	}

	return core.DocumentsState{
		Version:           d.Version,
		Frozen:            d.Status != models.SarStatusPending,
		DeliveryModes:     constraints.DeliveryModes,
		Constraints:       constraints,
		Documents:         docs,
		ExportInvalidated: exportInvalidated,
	}, nil
}

func (uc *Usecase) listCaseFiles(ctx context.Context, exec repositories.Executor, caseId uuid.UUID) ([]models.CaseFile, error) {
	if uc.caseFiles == nil {
		return []models.CaseFile{}, nil
	}
	return uc.caseFiles.GetCasesFileByCaseId(ctx, exec, caseId.String())
}

func detectMimeFromFilename(fileName string) string {
	if ext := filepath.Ext(fileName); ext != "" {
		if detected := mime.TypeByExtension(ext); detected != "" {
			if base := strings.TrimSpace(strings.Split(detected, ";")[0]); base != "" {
				return base
			}
		}
	}
	return "application/octet-stream"
}

func (uc *Usecase) resolveCaseFileMeta(ctx context.Context, cf models.CaseFile) (string, *int64) {
	var mimeType string
	var size *int64
	if ar, ok := uc.blobRepository.(blobAttributeReader); ok && cf.FileReference != "" {
		bucket := cf.BucketName
		if bucket == "" {
			bucket = uc.bucketUrl
		}
		if bucket != "" {
			if attrs, err := ar.GetBlobAttributes(ctx, bucket, cf.FileReference); err == nil {
				if attrs.Size >= 0 {
					s := attrs.Size
					size = &s
				}
				if attrs.ContentType != "" {
					mimeType = strings.TrimSpace(strings.Split(attrs.ContentType, ";")[0])
				}
			}
		}
	}
	if mimeType == "" {
		mimeType = detectMimeFromFilename(cf.FileName)
	}
	return mimeType, size
}

func (uc *Usecase) isExportInvalidatedByDocuments(
	ctx context.Context, exec repositories.Executor, d models.SarDeclaration, linked []models.SarDeclarationDocument,
) (bool, error) {
	latest, err := uc.repository.GetLatestSarDeclarationExportMeta(ctx, exec, d.Id)
	if err != nil {
		return false, err
	}
	if latest == nil {
		return false, nil
	}
	if latest.DeclarationVersion != d.Version {
		return true, nil
	}
	if len(latest.Documents) != len(linked) {
		return true, nil
	}
	byId := make(map[uuid.UUID]models.SarExportDocument, len(latest.Documents))
	for _, doc := range latest.Documents {
		byId[doc.CaseFileId] = doc
	}
	for _, doc := range linked {
		expDoc, ok := byId[doc.CaseFileId]
		if !ok ||
			!ptrStringEqual(expDoc.AttachmentType, doc.AttachmentType) ||
			!ptrStringEqual(expDoc.Label, doc.Label) ||
			!ptrDeliveryModeEqual(expDoc.DeliveryMode, doc.DeliveryMode) {
			return true, nil
		}
	}
	return false, nil
}

func (uc *Usecase) snapshotExportDocuments(
	ctx context.Context, exec repositories.Executor, d models.SarDeclaration,
) ([]models.SarExportDocument, error) {
	linked, err := uc.repository.ListSarDeclarationDocuments(ctx, exec, d.Id)
	if err != nil {
		return nil, err
	}
	if len(linked) == 0 {
		return []models.SarExportDocument{}, nil
	}
	caseFiles, err := uc.listCaseFiles(ctx, exec, d.CaseId)
	if err != nil {
		return nil, err
	}
	fileNames := make(map[uuid.UUID]string, len(caseFiles))
	for _, cf := range caseFiles {
		if id, parseErr := uuid.Parse(cf.Id); parseErr == nil {
			fileNames[id] = cf.FileName
		}
	}
	out := make([]models.SarExportDocument, 0, len(linked))
	for _, doc := range linked {
		mimeType := doc.MimeType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		out = append(out, models.SarExportDocument{
			CaseFileId:     doc.CaseFileId,
			FileName:       fileNames[doc.CaseFileId],
			MimeType:       mimeType,
			Size:           doc.Size,
			AttachmentType: doc.AttachmentType,
			Label:          doc.Label,
			DeliveryMode:   doc.DeliveryMode,
		})
	}
	return out, nil
}

func validateLinkedDocuments(
	linked map[uuid.UUID]models.SarDeclarationDocument, c core.DocumentConstraints,
) []core.Issue {
	var issues []core.Issue
	if c.MaxCount != nil && len(linked) > *c.MaxCount {
		issues = append(issues, core.Issue{
			Path:     "documents",
			Code:     "max_count",
			Severity: core.SeverityBlocking,
			Message:  "too many documents linked to this SAR",
		})
	}

	validTypeCodes := map[string]bool{}
	if c.TypeCodeList != nil {
		for _, code := range c.TypeCodeList.Codes {
			validTypeCodes[code.Code] = true
		}
	}

	var totalSize int64
	// Sort ids for deterministic issue order.
	ids := make([]uuid.UUID, 0, len(linked))
	for id := range linked {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })

	requiresSize := c.MaxFileSizeBytes != nil || c.MaxTotalSizeBytes != nil
	for _, id := range ids {
		doc := linked[id]
		docPath := core.Path("documents." + id.String())
		if doc.Size == nil {
			if requiresSize {
				issues = append(issues, core.Issue{
					Path:     docPath,
					Code:     "file_size_unavailable",
					Severity: core.SeverityBlocking,
					Message:  "document size could not be verified",
				})
			}
		} else {
			totalSize += *doc.Size
			if c.MaxFileSizeBytes != nil && *doc.Size > *c.MaxFileSizeBytes {
				issues = append(issues, core.Issue{
					Path:     docPath,
					Code:     "file_too_large",
					Severity: core.SeverityBlocking,
					Message:  "document exceeds the maximum file size",
				})
			}
		}
		if len(c.AllowedMimeTypes) > 0 && !slices.Contains(c.AllowedMimeTypes, doc.MimeType) {
			issues = append(issues, core.Issue{
				Path:     docPath,
				Code:     "unsupported_mime_type",
				Severity: core.SeverityBlocking,
				Message:  "document MIME type is not accepted by this format",
			})
		}
		if doc.DeliveryMode != nil && len(c.DeliveryModes) > 0 && !slices.Contains(c.DeliveryModes, *doc.DeliveryMode) {
			issues = append(issues, core.Issue{
				Path:     docPath,
				Code:     "invalid_delivery_mode",
				Severity: core.SeverityBlocking,
				Message:  "delivery mode is not supported by this format",
			})
		}
		if doc.AttachmentType != nil && *doc.AttachmentType != "" && len(validTypeCodes) > 0 && !validTypeCodes[*doc.AttachmentType] {
			issues = append(issues, core.Issue{
				Path:     docPath,
				Code:     "invalid_attachment_type",
				Severity: core.SeverityBlocking,
				Message:  "unknown attachment type code",
			})
		}
		if doc.Label != nil && c.LabelMaxLength != nil && utf8.RuneCountInString(*doc.Label) > *c.LabelMaxLength {
			issues = append(issues, core.Issue{
				Path:     docPath,
				Code:     "label_too_long",
				Severity: core.SeverityBlocking,
				Message:  "document label exceeds the format limit",
			})
		}
		if doc.AttachmentType != nil && slices.Contains(c.IdentityTypeCodes, *doc.AttachmentType) {
			if doc.IdentityDetails == nil || doc.IdentityDetails.DocumentNumber == nil || strings.TrimSpace(*doc.IdentityDetails.DocumentNumber) == "" {
				issues = append(issues, core.Issue{
					Path:     docPath,
					Code:     "missing_identity_details",
					Severity: core.SeverityBlocking,
					Message:  "identity document number is required for this attachment type",
				})
			}
		}
		if doc.IdentityDetails != nil {
			for _, datePtr := range []*string{doc.IdentityDetails.IssueDate, doc.IdentityDetails.ExpiryDate} {
				if datePtr != nil && *datePtr != "" {
					if _, err := time.Parse("2006-01-02", *datePtr); err != nil {
						issues = append(issues, core.Issue{
							Path:     docPath,
							Code:     "invalid_identity_date",
							Severity: core.SeverityBlocking,
							Message:  "identity date must use YYYY-MM-DD format",
						})
					}
				}
			}
		}
	}

	if c.MaxTotalSizeBytes != nil && totalSize > *c.MaxTotalSizeBytes {
		issues = append(issues, core.Issue{
			Path:     "documents",
			Code:     "max_total_size",
			Severity: core.SeverityBlocking,
			Message:  "total size of linked documents exceeds the format limit",
		})
	}
	return issues
}

func trimOptionalString(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func normalizeIdentityDetails(d *models.SarDocumentIdentityDetails) *models.SarDocumentIdentityDetails {
	if d == nil {
		return nil
	}
	out := &models.SarDocumentIdentityDetails{
		DocumentNumber:   trimOptionalString(d.DocumentNumber),
		IssuingAuthority: trimOptionalString(d.IssuingAuthority),
		IssuingCountry:   trimOptionalString(d.IssuingCountry),
		IssueDate:        trimOptionalString(d.IssueDate),
		ExpiryDate:       trimOptionalString(d.ExpiryDate),
	}
	if out.DocumentNumber == nil && out.IssuingAuthority == nil && out.IssuingCountry == nil &&
		out.IssueDate == nil && out.ExpiryDate == nil {
		return nil
	}
	return out
}

func ptrStringEqual(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func ptrDeliveryModeEqual(a, b *models.SarDocumentDeliveryMode) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func identityDetailsEqual(a, b *models.SarDocumentIdentityDetails) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return ptrStringEqual(a.DocumentNumber, b.DocumentNumber) &&
		ptrStringEqual(a.IssuingAuthority, b.IssuingAuthority) &&
		ptrStringEqual(a.IssuingCountry, b.IssuingCountry) &&
		ptrStringEqual(a.IssueDate, b.IssueDate) &&
		ptrStringEqual(a.ExpiryDate, b.ExpiryDate)
}

func ptrInt64Equal(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func sarDocumentEqual(a, b models.SarDeclarationDocument) bool {
	return a.MimeType == b.MimeType &&
		ptrInt64Equal(a.Size, b.Size) &&
		ptrDeliveryModeEqual(a.DeliveryMode, b.DeliveryMode) &&
		ptrStringEqual(a.AttachmentType, b.AttachmentType) &&
		ptrStringEqual(a.Label, b.Label) &&
		identityDetailsEqual(a.IdentityDetails, b.IdentityDetails)
}
