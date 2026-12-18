package sargen

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// Marking a SAR as filed records that an analyst downloaded its XML and filed
// it on the regulator's platform: Marble does not send anything. The analyst
// first uploads the acknowledgment of receipt (UploadAcknowledgment), then
// files the SAR with it (File).

// maxAcknowledgmentFileNameLength bounds the stored file name, in characters.
const maxAcknowledgmentFileNameLength = 255

// AcknowledgmentUpload is an uploaded acknowledgment of receipt.
type AcknowledgmentUpload struct {
	FileName    string
	ContentType string
	Size        int64
	Content     io.Reader
}

// UploadAcknowledgment stores the regulator's acknowledgment of receipt of a
// current (Pending or In review) SAR, so that File can refer to it. Uploading
// does not file the SAR. The file is written to the case manager bucket before
// its row; when the row cannot be written, the file is deleted (best effort).
func (uc *Usecase) UploadAcknowledgment(ctx context.Context, declarationId uuid.UUID,
	in AcknowledgmentUpload,
) (models.SarAcknowledgment, error) {
	if in.Size <= 0 {
		return models.SarAcknowledgment{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"the acknowledgment file is empty")
	}
	if in.Size > models.SarAcknowledgmentMaxBytes {
		return models.SarAcknowledgment{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
			"the acknowledgment file must be under %d MB", models.SarAcknowledgmentMaxBytes/(1024*1024))
	}
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, declarationId)
	if err != nil {
		return models.SarAcknowledgment{}, err
	}
	if !d.Status.IsCurrent() {
		return models.SarAcknowledgment{}, models.NewSarErrorf(models.ConflictError, models.SarCodeLocked,
			"this SAR is %s: it can no longer be filed", statusLabel(d.Status))
	}

	id := pure_utils.NewId()
	fileName := acknowledgmentFileName(in.FileName, id)
	key := fmt.Sprintf("%s/%s/sar-declarations/%s/acknowledgments/%s", d.OrganizationId, d.CaseId, d.Id, id)
	w, err := uc.blobRepository.OpenStream(ctx, uc.bucketUrl, key, fileName)
	if err != nil {
		return models.SarAcknowledgment{}, errors.Wrap(err, "cannot open acknowledgment blob")
	}
	// One byte over the declared size tells a body longer than announced.
	written, err := io.Copy(w, io.LimitReader(in.Content, in.Size+1))
	if err == nil && written != in.Size {
		err = errors.Newf("acknowledgment size mismatch: %d bytes declared, %d read", in.Size, written)
	}
	if closeErr := w.Close(); err == nil && closeErr != nil {
		err = errors.Wrap(closeErr, "cannot close acknowledgment blob")
	}
	if err != nil {
		uc.deleteBlob(ctx, key, "acknowledgment")
		return models.SarAcknowledgment{}, errors.Wrap(err, "cannot write acknowledgment blob")
	}

	a := models.SarAcknowledgment{
		Id:            id,
		DeclarationId: d.Id,
		FileName:      fileName,
		ContentType:   strings.TrimSpace(in.ContentType),
		Size:          in.Size,
		FileReference: key,
		CreatedBy:     actorId(ctx),
		CreatedAt:     uc.now().UTC().Truncate(time.Microsecond),
	}
	// The SAR may have been filed or cancelled during the upload: its status is
	// checked again under lock with the insert.
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, d.Id)
		if err != nil {
			return err
		}
		if !locked.Status.IsCurrent() {
			return models.NewSarErrorf(models.ConflictError, models.SarCodeLocked,
				"this SAR is %s: it can no longer be filed", statusLabel(locked.Status))
		}
		return uc.repository.CreateSarAcknowledgment(ctx, tx, a)
	})
	if err != nil {
		uc.deleteBlob(ctx, key, "acknowledgment")
		return models.SarAcknowledgment{}, err
	}
	return a, nil
}

// acknowledgmentFileName keeps the base name of the uploaded file, bounded,
// or names it after its id when there is none.
func acknowledgmentFileName(name string, id uuid.UUID) string {
	name = strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, `\`, "/")))
	if name == "" || name == "." || name == "/" {
		return "acknowledgment-" + id.String()
	}
	if utf8.RuneCountInString(name) > maxAcknowledgmentFileNameLength {
		name = string([]rune(name)[:maxAcknowledgmentFileNameLength])
	}
	return name
}

// deleteBlob deletes a file the request wrote and no row refers to. The
// request may have been cancelled: the cleanup runs anyway.
func (uc *Usecase) deleteBlob(ctx context.Context, key, what string) {
	ctx = context.WithoutCancel(ctx)
	if err := uc.blobRepository.DeleteFile(ctx, uc.bucketUrl, key); err != nil {
		utils.LoggerFromContext(ctx).WarnContext(ctx, "sar "+what+": cannot delete orphan blob",
			"key", key, "error", err.Error())
	}
}

// DownloadAcknowledgment returns an acknowledgment of the SAR and its file: an
// acknowledgment of another SAR is not found.
func (uc *Usecase) DownloadAcknowledgment(ctx context.Context, declarationId, acknowledgmentId uuid.UUID,
) (models.SarAcknowledgment, models.Blob, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, declarationId); err != nil {
		return models.SarAcknowledgment{}, models.Blob{}, err
	}
	a, err := uc.acknowledgmentOf(ctx, exec, declarationId, acknowledgmentId)
	if err != nil {
		return models.SarAcknowledgment{}, models.Blob{}, err
	}
	b, err := uc.blobRepository.GetBlob(ctx, uc.bucketUrl, a.FileReference)
	if err != nil {
		return models.SarAcknowledgment{}, models.Blob{}, err
	}
	return a, b, nil
}

func (uc *Usecase) acknowledgmentOf(ctx context.Context, exec repositories.Executor,
	declarationId, acknowledgmentId uuid.UUID,
) (models.SarAcknowledgment, error) {
	a, err := uc.repository.GetSarAcknowledgment(ctx, exec, acknowledgmentId)
	if errors.Is(err, models.NotFoundError) || (err == nil && a.DeclarationId != declarationId) {
		return models.SarAcknowledgment{}, models.NewSarError(models.NotFoundError, models.SarCodeNotFound,
			"acknowledgment not found for this declaration")
	}
	return a, err
}

// FileInput is what the analyst records when marking a SAR as filed: the
// export filed, the regulator's receipt reference, the date the regulator
// received it (YYYY-MM-DD) and the acknowledgment uploaded beforehand.
type FileInput struct {
	Version          int
	ExportId         uuid.UUID
	ReceiptReference string
	FiledAt          string
	AcknowledgmentId uuid.UUID
}

// File marks a Pending or In review SAR as filed, with the checks of every
// transition (see transition) and these: the export is the latest one of the
// current version (sar_export_outdated); the acknowledgment belongs to the SAR; the receipt
// reference is set and the filing date is neither in the future nor before the
// export. When confidence ratings are required, the side filing (analyst on a
// Pending SAR, validator on an In review one) rated every section. The SAR is
// then Filed for good, and the case event carries the receipt reference.
func (uc *Usecase) File(ctx context.Context, id uuid.UUID, in FileInput) (core.DeclarationState, error) {
	receipt := strings.TrimSpace(in.ReceiptReference)
	if receipt == "" {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"the receipt reference is required")
	}
	if utf8.RuneCountInString(receipt) > models.SarReceiptReferenceMaxLength {
		return core.DeclarationState{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
			"the receipt reference is longer than %d characters", models.SarReceiptReferenceMaxLength)
	}
	filedAt, err := time.Parse(time.DateOnly, in.FiledAt)
	if err != nil {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"the filing date must be a date (YYYY-MM-DD)")
	}
	// A day of slack either way: the analyst's today may be ahead of or behind UTC.
	if filedAt.After(uc.now().UTC().AddDate(0, 0, 1)) {
		return core.DeclarationState{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
			"the filing date cannot be in the future")
	}

	return uc.transition(ctx, id, in.Version, models.SarActionFile,
		func(tx repositories.Transaction, d *models.SarDeclaration) (recordedTransition, error) {
			if uc.requireConfidenceRatings {
				role := models.SarRatingRoleAnalyst
				if d.Status == models.SarStatusInReview {
					role = models.SarRatingRoleValidator
				}
				if err := uc.checkRatingsFor(ctx, tx, *d, role); err != nil {
					return recordedTransition{}, err
				}
			}
			e, err := uc.fileableExport(ctx, tx, *d, in.ExportId)
			if err != nil {
				return recordedTransition{}, err
			}
			// The day before the export's UTC day, for the same slack.
			if filedAt.Before(e.CreatedAt.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1)) {
				return recordedTransition{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest,
					"the filing date is before this XML was generated")
			}
			a, err := uc.acknowledgmentOf(ctx, tx, d.Id, in.AcknowledgmentId)
			if err != nil {
				return recordedTransition{}, err
			}
			now := uc.now().UTC().Truncate(time.Microsecond)
			d.Filing = &models.SarFiling{
				ExportId:         e.Id,
				ReceiptReference: receipt,
				FiledAt:          filedAt,
				FiledBy:          actorId(ctx),
				RecordedAt:       now,
				AcknowledgmentId: a.Id,
			}
			return recordedTransition{exportId: &e.Id, eventValue: receipt, at: now}, nil
		})
}

// fileableExport returns the export of d to file: it must be the latest export
// of d, made from its current version (a change of the attached documents
// bumps the version too).
func (uc *Usecase) fileableExport(ctx context.Context, exec repositories.Executor,
	d models.SarDeclaration, exportId uuid.UUID,
) (models.SarDeclarationExport, error) {
	e, err := uc.repository.GetSarDeclarationExport(ctx, exec, exportId)
	if errors.Is(err, models.NotFoundError) || (err == nil && e.DeclarationId != d.Id) {
		return models.SarDeclarationExport{}, models.NewSarError(models.NotFoundError, models.SarCodeNotFound,
			"export not found for this declaration")
	}
	if err != nil {
		return models.SarDeclarationExport{}, err
	}
	if e.DeclarationVersion != d.Version {
		return models.SarDeclarationExport{}, models.NewSarError(models.ConflictError, models.SarCodeExportOutdated,
			"the SAR changed after this export: generate a new XML before filing")
	}
	latest, err := uc.repository.GetLatestSarDeclarationExportMeta(ctx, exec, d.Id)
	if err != nil {
		return models.SarDeclarationExport{}, err
	}
	if latest == nil || latest.Id != e.Id {
		return models.SarDeclarationExport{}, models.NewSarError(models.ConflictError, models.SarCodeExportOutdated,
			"only the latest export can be filed")
	}
	return e, nil
}
