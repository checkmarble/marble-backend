package sargen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// CodeQuestionOpen is the issue code of a blocking question still open at export.
const CodeQuestionOpen = "question_open"

// Export refuses (BadParameterError) when a blocking issue remains or the
// format version is retired; a deprecated version still exports. A Pending or
// In review SAR exports; a filed or cancelled one does not (sar_locked). The
// declaration row is locked (FOR UPDATE) so that the exported document is
// exactly the version the caller saw. The XML is written to the case-manager
// bucket and one export row (sha256, document copy, declaration version, file
// reference) is recorded; if the row cannot be written, the blob is deleted
// (best effort, even when the request was cancelled).
//
// The export id and the file key are drawn once, before the transaction: when
// the transaction is retried (deadlock, serialization failure), the retry
// rewrites the same file instead of leaving the first one without a row.
func (uc *Usecase) Export(ctx context.Context, id uuid.UUID, version int) (models.SarDeclarationExport, error) {
	exec := uc.executorFactory.NewExecutor()
	loaded, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return models.SarDeclarationExport{}, err
	}
	exportId := pure_utils.NewId()
	key := fmt.Sprintf("%s/%s/sar-declarations/%s/%s.xml", loaded.OrganizationId, loaded.CaseId, loaded.Id, exportId)
	var out models.SarDeclarationExport
	written := false
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
			return err
		}
		if err := requireExportable(d); err != nil {
			return err
		}
		if err := uc.requireNoActiveJob(ctx, tx, id); err != nil {
			return err
		}
		if d.Version != version {
			return models.ErrSarVersionConflict
		}
		format, err := uc.formatOf(d)
		if err != nil {
			return err
		}
		if format.Status() == core.VersionRetired {
			return models.NewSarError(models.BadParameterError, models.SarCodeFormatRetired,
				"this format version is no longer accepted: export is impossible")
		}
		if d.ComplementOf != nil {
			ce, ok := format.(core.ComplementExporter)
			if !ok || !ce.SupportsComplementExport() {
				return NewIssuesErrorWithMessage(models.SarCodeExportBlocked,
					"export is impossible: this format version does not yet support complementary declarations",
					[]core.Issue{{
						Path:     "context.general",
						Code:     "complement_not_supported",
						Severity: core.SeverityBlocking,
						Message:  "this format version does not yet support complementary declarations",
					}})
			}
		}
		doc, err := decodeDocument(d.Document)
		if err != nil {
			return err
		}
		issues := format.Validate(doc)
		var blocking []core.Issue
		for _, i := range issues {
			if i.Blocks() {
				blocking = append(blocking, i)
			}
		}
		// A question the format marked blocking keeps the export closed until it is
		// answered: it is reported like a blocking issue, on its first path.
		open, err := uc.generation.ListSarQuestions(ctx, tx, id, models.SarQuestionStatusOpen)
		if err != nil {
			return err
		}
		for _, q := range open {
			if q.Severity == models.SarQuestionSeverityBlocking { // a finding that replaced a blocking question stays blocking
				path := core.Path("")
				if len(q.Paths) > 0 {
					path = core.Path(q.Paths[0])
				}
				blocking = append(blocking, core.Issue{Path: path, Code: CodeQuestionOpen, Severity: core.SeverityBlocking, Message: q.Text})
			}
		}
		if len(blocking) > 0 {
			return NewIssuesErrorWithMessage(models.SarCodeExportBlocked, "export is impossible: blocking issues remain", blocking)
		}

		exportDocs, err := uc.snapshotExportDocuments(ctx, tx, d)
		if err != nil {
			return err
		}

		var buf bytes.Buffer
		if err := format.WriteXML(doc, &buf); err != nil {
			// Validation passed, so a refusal of the writer is a gap between the
			// validator and the writer: log its detail for the investigation.
			if exportErr := (*core.ExportError)(nil); errors.As(err, &exportErr) {
				utils.LoggerFromContext(ctx).WarnContext(ctx, "SAR XML export refused by the writer",
					"declaration_id", d.Id, "code", exportErr.Code, "path", exportErr.Path, "params", exportErr.Params)
			}
			return errors.Wrap(err, "cannot render declaration XML")
		}
		sum := sha256.Sum256(buf.Bytes())

		w, err := uc.blobRepository.OpenStream(ctx, uc.bucketUrl, key, exportId.String()+".xml")
		if err != nil {
			return errors.Wrap(err, "cannot open export blob")
		}
		written = true
		if _, err := w.Write(buf.Bytes()); err != nil {
			_ = w.Close()
			return errors.Wrap(err, "cannot write export blob")
		}
		if err := w.Close(); err != nil {
			return errors.Wrap(err, "cannot close export blob")
		}
		xmlSize := int64(buf.Len())
		xmlDownloadPath := fmt.Sprintf("/sar-declarations/%s/exports/%s/download", d.Id, exportId)
		out = models.SarDeclarationExport{
			Id:                 exportId,
			DeclarationId:      d.Id,
			DeclarationVersion: d.Version,
			Document:           d.Document,
			FileReference:      key,
			Sha256:             hex.EncodeToString(sum[:]),
			CreatedBy:          actorId(ctx),
			// Postgres keeps microseconds: the returned date equals the stored one.
			CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
			Documents: exportDocs,
			Artifacts: []models.SarExportArtifact{{
				Kind:         models.SarExportArtifactXML,
				FileName:     fmt.Sprintf("%s-%s.xml", d.Id, exportId),
				Size:         &xmlSize,
				DownloadPath: &xmlDownloadPath,
			}},
		}
		if err := uc.repository.CreateSarDeclarationExport(ctx, tx, out); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if written {
			uc.deleteOrphanExportBlob(ctx, exportId, key)
		}
		return models.SarDeclarationExport{}, err
	}
	return out, nil
}

// deleteOrphanExportBlob deletes the file of a failed export, unless its row
// exists: an error on COMMIT does not tell whether the commit happened, and the
// file of a recorded export must stay. When the row cannot be read, the file is
// kept (an orphan file is better than a recorded export without its file). The
// request may have been cancelled: the cleanup runs anyway.
func (uc *Usecase) deleteOrphanExportBlob(ctx context.Context, exportId uuid.UUID, key string) {
	ctx = context.WithoutCancel(ctx)
	logger := utils.LoggerFromContext(ctx)
	_, err := uc.repository.GetSarDeclarationExport(ctx, uc.executorFactory.NewExecutor(), exportId)
	switch {
	case err == nil:
		return // committed after all
	case !errors.Is(err, models.NotFoundError):
		logger.WarnContext(ctx, "sar export: cannot check the export row, the blob is kept",
			"key", key, "error", err.Error())
		return
	}
	if delErr := uc.blobRepository.DeleteFile(ctx, uc.bucketUrl, key); delErr != nil {
		logger.WarnContext(ctx, "sar export: cannot delete orphan blob", "key", key, "error", delErr.Error())
	}
}

// DownloadExport checks the export belongs to declarationId. The file is read
// from the configured case-manager bucket, like the case files.
func (uc *Usecase) DownloadExport(ctx context.Context, declarationId, exportId uuid.UUID) (models.Blob, error) {
	_, e, err := uc.loadExport(ctx, declarationId, exportId)
	if err != nil {
		return models.Blob{}, err
	}
	return uc.blobRepository.GetBlob(ctx, uc.bucketUrl, e.FileReference)
}

// loadExport loads and authorizes the declaration, then its export: an export
// of another declaration is not found.
func (uc *Usecase) loadExport(ctx context.Context, declarationId, exportId uuid.UUID,
) (models.SarDeclaration, models.SarDeclarationExport, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, declarationId)
	if err != nil {
		return models.SarDeclaration{}, models.SarDeclarationExport{}, err
	}
	e, err := uc.repository.GetSarDeclarationExport(ctx, exec, exportId)
	if err != nil {
		return models.SarDeclaration{}, models.SarDeclarationExport{}, err
	}
	if e.DeclarationId != declarationId {
		return models.SarDeclaration{}, models.SarDeclarationExport{},
			models.NewSarError(models.NotFoundError, models.SarCodeNotFound, "export not found for this declaration")
	}
	return d, e, nil
}

// ExportSnapshot is the document saved with an export: what the regulator's
// file holds, whatever the declaration became since.
type ExportSnapshot struct {
	Export    models.SarDeclarationExport
	FormatKey string
	Doc       *core.Document
}

// GetExportSnapshot checks the export belongs to declarationId and decodes the
// document copy saved with it.
func (uc *Usecase) GetExportSnapshot(ctx context.Context, declarationId, exportId uuid.UUID) (ExportSnapshot, error) {
	d, e, err := uc.loadExport(ctx, declarationId, exportId)
	if err != nil {
		return ExportSnapshot{}, err
	}
	doc, err := decodeDocument(e.Document)
	if err != nil {
		return ExportSnapshot{}, err
	}
	return ExportSnapshot{Export: e, FormatKey: d.FormatKey, Doc: doc}, nil
}
