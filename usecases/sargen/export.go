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
// format version is retired; a deprecated version still exports. The
// declaration row is locked (FOR UPDATE) so that the exported document is
// exactly the version the caller saw. The XML is written to the case-manager
// bucket and one export row (sha256, document copy, declaration version, file
// reference) is recorded; if the row cannot be written, the blob is deleted
// (best effort, even when the request was cancelled).
func (uc *Usecase) Export(ctx context.Context, id uuid.UUID, version int) (models.SarDeclarationExport, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, id); err != nil {
		return models.SarDeclarationExport{}, err
	}
	var out models.SarDeclarationExport
	var writtenKey string
	err := uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		d, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, d); err != nil {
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

		exportId := pure_utils.NewId()
		key := fmt.Sprintf("%s/%s/sar-declarations/%s/%s.xml", d.OrganizationId, d.CaseId, d.Id, exportId)
		w, err := uc.blobRepository.OpenStream(ctx, uc.bucketUrl, key, exportId.String()+".xml")
		if err != nil {
			return errors.Wrap(err, "cannot open export blob")
		}
		writtenKey = key
		if _, err := w.Write(buf.Bytes()); err != nil {
			_ = w.Close()
			return errors.Wrap(err, "cannot write export blob")
		}
		if err := w.Close(); err != nil {
			return errors.Wrap(err, "cannot close export blob")
		}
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
		}
		if err := uc.repository.CreateSarDeclarationExport(ctx, tx, out); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if writtenKey != "" {
			// The request may have been cancelled: the cleanup must still run.
			if delErr := uc.blobRepository.DeleteFile(context.WithoutCancel(ctx), uc.bucketUrl, writtenKey); delErr != nil {
				utils.LoggerFromContext(ctx).WarnContext(ctx, "sar export: cannot delete orphan blob",
					"key", writtenKey, "error", delErr.Error())
			}
		}
		return models.SarDeclarationExport{}, err
	}
	return out, nil
}

// DownloadExport checks the export belongs to declarationId. The file is read
// from the configured case-manager bucket, like the case files.
func (uc *Usecase) DownloadExport(ctx context.Context, declarationId, exportId uuid.UUID) (models.Blob, error) {
	exec := uc.executorFactory.NewExecutor()
	if _, err := uc.loadDeclaration(ctx, exec, declarationId); err != nil {
		return models.Blob{}, err
	}
	e, err := uc.repository.GetSarDeclarationExport(ctx, exec, exportId)
	if err != nil {
		return models.Blob{}, err
	}
	if e.DeclarationId != declarationId {
		return models.Blob{}, models.NewSarError(models.NotFoundError, models.SarCodeNotFound, "export not found for this declaration")
	}
	return uc.blobRepository.GetBlob(ctx, uc.bucketUrl, e.FileReference)
}
