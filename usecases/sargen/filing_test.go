package sargen

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// exportForFiling exports d and moves the clock to the export's time: Export
// dates exports with the wall clock, the checks of File with the usecase's.
func exportForFiling(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration) models.SarDeclarationExport {
	t.Helper()
	e, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)
	f.Clock.Advance(e.CreatedAt.Sub(f.Clock.Now()))
	return e
}

func uploadAck(t *testing.T, uc *Usecase, f *fakes, id uuid.UUID) models.SarAcknowledgment {
	t.Helper()
	body := []byte("%PDF-1.7 accusé de réception")
	a, err := uc.UploadAcknowledgment(f.Ctx, id, AcknowledgmentUpload{
		FileName: "AR TRACFIN.pdf", ContentType: "application/pdf", Size: int64(len(body)), Content: bytes.NewReader(body),
	})
	require.NoError(t, err)
	return a
}

func fileInput(f *fakes, d models.SarDeclaration, e models.SarDeclarationExport, a models.SarAcknowledgment) FileInput {
	return FileInput{
		Version:          d.Version,
		ExportId:         e.Id,
		ReceiptReference: "  ERMES-2026-0042 ",
		FiledAt:          f.Clock.Now().UTC().Format(time.DateOnly),
		AcknowledgmentId: &a.Id,
	}
}

func TestFiling_MarksThePendingSarAsFiled(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	e := exportForFiling(t, uc, f, d)
	a := uploadAck(t, uc, f, d.Id)

	content, ok := f.Blobs.Content(a.FileReference)
	require.True(t, ok, "the acknowledgment is stored in the bucket")
	require.Equal(t, "%PDF-1.7 accusé de réception", string(content))
	require.Equal(t, "AR TRACFIN.pdf", a.FileName)

	in := fileInput(f, d, e, a)
	st, err := uc.File(f.Ctx, d.Id, in)
	require.NoError(t, err)

	require.Equal(t, models.SarStatusFiled, st.Declaration.Status)
	require.Equal(t, d.Version, st.Declaration.Version, "filing never bumps the version")
	require.NotNil(t, st.Declaration.Filing)
	require.Equal(t, e.Id, st.Declaration.Filing.ExportId)
	require.Equal(t, "ERMES-2026-0042", st.Declaration.Filing.ReceiptReference)
	require.Equal(t, in.FiledAt, st.Declaration.Filing.FiledAt.Format(time.DateOnly))
	require.Equal(t, &a.Id, st.Declaration.Filing.AcknowledgmentId)
	require.NotNil(t, st.Acknowledgment)
	require.Equal(t, a.Id, st.Acknowledgment.Id)
	require.Equal(t, []models.SarDeclarationAction{models.SarActionDraftComplement}, st.AllowedActions,
		"a Filed SAR only offers a complement")

	ts, err := uc.ListTransitions(f.Ctx, d.Id)
	require.NoError(t, err)
	require.Len(t, ts, 1)
	require.Equal(t, models.SarActionFile, ts[0].Action)
	require.Equal(t, models.SarStatusPending, ts[0].FromStatus)
	require.Equal(t, &e.Id, ts[0].ExportId)

	ev := lastCaseEvent(t, f)
	require.Equal(t, models.SarDeclarationFiled, ev.EventType)
	require.Equal(t, "ERMES-2026-0042", *ev.NewValue)

	_, err = uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
	requireSarCode(t, err, models.SarCodeLocked)
	_, err = uc.UploadAcknowledgment(f.Ctx, d.Id, AcknowledgmentUpload{FileName: "x.pdf", Size: 1, Content: strings.NewReader("x")})
	requireSarCode(t, err, models.SarCodeLocked)
	_, err = uc.File(f.Ctx, d.Id, in)
	requireSarCode(t, err, models.SarCodeTransitionNotAllowed)

	// A complement snapshots the receipt reference of the filing.
	complement, err := uc.CreateDeclarationWithComplement(f.Ctx, f.CaseId, tracfinFormatKey, &d.Id)
	require.NoError(t, err)
	require.Equal(t, "ERMES-2026-0042", *complement.Declaration.ComplementOfReceiptReference)
}

func TestFiling_WithoutAcknowledgment(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	e := exportForFiling(t, uc, f, d)

	in := FileInput{
		Version:          d.Version,
		ExportId:         e.Id,
		ReceiptReference: "ERMES-2026-0043",
		FiledAt:          f.Clock.Now().UTC().Format(time.DateOnly),
	}
	st, err := uc.File(f.Ctx, d.Id, in)
	require.NoError(t, err)
	require.Equal(t, models.SarStatusFiled, st.Declaration.Status)
	require.NotNil(t, st.Declaration.Filing)
	require.Nil(t, st.Declaration.Filing.AcknowledgmentId)
	require.Nil(t, st.Acknowledgment)

	st, err = uc.GetDeclaration(f.Ctx, d.Id)
	require.NoError(t, err)
	require.Equal(t, "ERMES-2026-0043", st.Declaration.Filing.ReceiptReference)
	require.Nil(t, st.Acknowledgment)
}

func TestFiling_FilesAnInReviewSar(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	e := exportForFiling(t, uc, f, d)
	_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "")
	require.NoError(t, err)
	a := uploadAck(t, uc, f, d.Id)

	st, err := uc.File(f.Ctx, d.Id, fileInput(f, d, e, a))
	require.NoError(t, err)
	require.Equal(t, models.SarStatusFiled, st.Declaration.Status)
	require.Equal(t, models.SarStatusInReview, f.Repo.Transitions[len(f.Repo.Transitions)-1].FromStatus)
}

func TestFiling_Refusals(t *testing.T) {
	setup := func(t *testing.T) (*Usecase, *fakes, models.SarDeclaration, FileInput) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		e := exportForFiling(t, uc, f, d)
		a := uploadAck(t, uc, f, d.Id)
		return uc, f, d, fileInput(f, d, e, a)
	}
	requireNotFiled := func(t *testing.T, f *fakes, d models.SarDeclaration) {
		t.Helper()
		require.Equal(t, models.SarStatusPending, f.Repo.Declarations[d.Id].Status)
		require.Nil(t, f.Repo.Declarations[d.Id].Filing)
		require.Empty(t, f.Repo.Transitions)
	}

	t.Run("missing receipt reference", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.ReceiptReference = "   "
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.BadParameterError)
		requireNotFiled(t, f, d)
	})
	t.Run("receipt reference too long", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.ReceiptReference = strings.Repeat("R", models.SarReceiptReferenceMaxLength+1)
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.BadParameterError)
	})
	t.Run("invalid date", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.FiledAt = "17/12/2026"
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.BadParameterError)
	})
	t.Run("date in the future", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.FiledAt = f.Clock.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.BadParameterError)
		requireNotFiled(t, f, d)
	})
	t.Run("date before the export", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.FiledAt = f.Clock.Now().UTC().AddDate(0, 0, -3).Format(time.DateOnly)
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.BadParameterError)
		requireNotFiled(t, f, d)
	})
	t.Run("a day of slack around today", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.FiledAt = f.Clock.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
		_, err := uc.File(f.Ctx, d.Id, in)
		require.NoError(t, err)
	})
	t.Run("stale version", func(t *testing.T) {
		uc, f, d, in := setup(t)
		in.Version++
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.ErrSarVersionConflict)
		requireNotFiled(t, f, d)
	})
	t.Run("not the latest export", func(t *testing.T) {
		uc, f, d, in := setup(t)
		exportForFiling(t, uc, f, d)
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.ConflictError)
		requireSarCode(t, err, models.SarCodeExportOutdated)
		requireNotFiled(t, f, d)
	})
	t.Run("export of an older version", func(t *testing.T) {
		uc, f, d, in := setup(t)
		st, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
		require.NoError(t, err)
		in.Version = st.Declaration.Version
		_, err = uc.File(f.Ctx, d.Id, in)
		requireSarCode(t, err, models.SarCodeExportOutdated)
	})
	t.Run("documents changed after the export", func(t *testing.T) {
		uc, f, d, in := setup(t)
		fileId := seedCaseFile(t, f, f.CaseId, "evidence.pdf", "application/pdf", []byte("pdf"))
		st, _, err := uc.UpdateDocuments(f.Ctx, d.Id, d.Version, []core.DocumentUpdate{{CaseFileId: fileId, Selected: true}})
		require.NoError(t, err)
		in.Version = st.Declaration.Version
		_, err = uc.File(f.Ctx, d.Id, in)
		requireSarCode(t, err, models.SarCodeExportOutdated)
	})
	t.Run("export of another SAR", func(t *testing.T) {
		uc, f, d, in := setup(t)
		other := models.SarDeclarationExport{Id: uuid.New(), DeclarationId: uuid.New(), CreatedAt: f.Clock.Now()}
		f.Repo.Exports[other.Id] = other
		in.ExportId = other.Id
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.NotFoundError)
		requireNotFiled(t, f, d)
	})
	t.Run("acknowledgment of another SAR", func(t *testing.T) {
		uc, f, d, in := setup(t)
		other := models.SarAcknowledgment{Id: uuid.New(), DeclarationId: uuid.New()}
		f.Repo.Acknowledgments[other.Id] = other
		in.AcknowledgmentId = &other.Id
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.NotFoundError)
		unknown := uuid.New()
		in.AcknowledgmentId = &unknown
		_, err = uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.NotFoundError)
		requireNotFiled(t, f, d)
	})
	t.Run("cancelled SAR", func(t *testing.T) {
		uc, f, d, in := setup(t)
		_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionCancel, "duplicate")
		require.NoError(t, err)
		_, err = uc.File(f.Ctx, d.Id, in)
		requireSarCode(t, err, models.SarCodeTransitionNotAllowed)
	})
	t.Run("active job", func(t *testing.T) {
		uc, f, d, in := setup(t)
		f.SeedJob(t, d.Id, models.SarJobKindGenerate, models.SarJobStatusRunning)
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, ErrGenerationInProgress)
	})
	t.Run("forbidden case", func(t *testing.T) {
		uc, f, d, in := setup(t)
		f.Security.Forbid()
		_, err := uc.File(f.Ctx, d.Id, in)
		require.ErrorIs(t, err, models.ForbiddenError)
	})
}

func TestAcknowledgment_UploadAndDownload(t *testing.T) {
	t.Run("download", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		a := uploadAck(t, uc, f, d.Id)

		got, b, err := uc.DownloadAcknowledgment(f.Ctx, d.Id, a.Id)
		require.NoError(t, err)
		defer b.ReadCloser.Close()
		content, err := io.ReadAll(b.ReadCloser)
		require.NoError(t, err)
		require.Equal(t, a.Id, got.Id)
		require.Equal(t, "%PDF-1.7 accusé de réception", string(content))

		_, _, err = uc.DownloadAcknowledgment(f.Ctx, uuid.New(), a.Id)
		require.ErrorIs(t, err, models.NotFoundError)
		other := seedValidDeclarationOnCase(t, uc, f, f.SiblingCaseId)
		_, _, err = uc.DownloadAcknowledgment(f.Ctx, other.Id, a.Id)
		require.ErrorIs(t, err, models.NotFoundError, "an acknowledgment of another SAR is not found")

		f.Security.Forbid()
		_, _, err = uc.DownloadAcknowledgment(f.Ctx, d.Id, a.Id)
		require.ErrorIs(t, err, models.ForbiddenError)
	})
	t.Run("size", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		_, err := uc.UploadAcknowledgment(f.Ctx, d.Id, AcknowledgmentUpload{FileName: "a.pdf", Size: 0, Content: strings.NewReader("")})
		require.ErrorIs(t, err, models.BadParameterError)
		_, err = uc.UploadAcknowledgment(f.Ctx, d.Id, AcknowledgmentUpload{
			FileName: "a.pdf", Size: models.SarAcknowledgmentMaxBytes + 1, Content: strings.NewReader("x"),
		})
		require.ErrorIs(t, err, models.BadParameterError)
		_, err = uc.UploadAcknowledgment(f.Ctx, d.Id, AcknowledgmentUpload{FileName: "a.pdf", Size: 5, Content: strings.NewReader("abc")})
		require.Error(t, err, "a body shorter than announced is refused")
		require.Empty(t, f.Repo.Acknowledgments)
		require.Equal(t, keysWithPrefix(f, "acknowledgments"), []string{}, "no file is left behind")
	})
	t.Run("the file is deleted when its row cannot be written", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		f.Repo.FailAcknowledgmentCreate = errors.New("db down")
		_, err := uc.UploadAcknowledgment(f.Ctx, d.Id, AcknowledgmentUpload{FileName: "a.pdf", Size: 1, Content: strings.NewReader("x")})
		require.Error(t, err)
		require.Equal(t, keysWithPrefix(f, "acknowledgments"), []string{})
	})
	t.Run("file name", func(t *testing.T) {
		id := uuid.New()
		require.Equal(t, "ar.pdf", acknowledgmentFileName(`C:\Users\me\ar.pdf`, id))
		require.Equal(t, "ar.pdf", acknowledgmentFileName("../../ar.pdf", id))
		require.Equal(t, "acknowledgment-"+id.String(), acknowledgmentFileName("  ", id))
		require.Len(t, []rune(acknowledgmentFileName(strings.Repeat("é", 300), id)), maxAcknowledgmentFileNameLength)
	})
}

// seedValidDeclarationOnCase is seedValidDeclaration on another case of the organization.
func seedValidDeclarationOnCase(t *testing.T, uc *Usecase, f *fakes, caseId uuid.UUID) models.SarDeclaration {
	t.Helper()
	st, err := uc.CreateDeclaration(f.Ctx, caseId, tracfinFormatKey)
	require.NoError(t, err)
	return st.Declaration
}

func keysWithPrefix(f *fakes, part string) []string {
	out := []string{}
	for _, k := range f.Blobs.Keys() {
		if strings.Contains(k, "/"+part+"/") {
			out = append(out, k)
		}
	}
	return out
}
