package sargen

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func lastCaseEvent(t *testing.T, f *fakes) models.CreateCaseEventAttributes {
	t.Helper()
	require.NotEmpty(t, f.Repo.CaseEvents)
	return f.Repo.CaseEvents[len(f.Repo.CaseEvents)-1]
}

func TestLifecycle_CreatedSarIsPending(t *testing.T) {
	uc, f := newTestUsecase(t)

	st := createFresh(t, uc, f)

	require.Equal(t, models.SarStatusPending, st.Declaration.Status)
	require.Equal(t, []models.SarDeclarationAction{
		models.SarActionFile, models.SarActionCancel,
	}, st.AllowedActions)
	ev := lastCaseEvent(t, f)
	require.Equal(t, models.SarDeclarationCreated, ev.EventType)
	require.Equal(t, models.SarDeclarationResourceType, *ev.ResourceType)
	require.Equal(t, st.Declaration.Id.String(), *ev.ResourceId)
	require.Equal(t, tracfinFormatKey, *ev.NewValue)
}

func TestLifecycle_OneCurrentSarPerCase(t *testing.T) {
	uc, f := newTestUsecase(t)
	first := createFresh(t, uc, f)

	_, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.ErrorIs(t, err, models.ConflictError)
	requireSarCode(t, err, models.SarCodeCurrentExists)

	_, err = uc.Cancel(f.Ctx, first.Declaration.Id, first.Declaration.Version, "duplicate")
	require.NoError(t, err)

	again, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.NoError(t, err, "a new SAR can be created once the current one is cancelled")
	require.NotEqual(t, first.Declaration.Id, again.Declaration.Id)

	list, err := uc.ListDeclarations(f.Ctx, f.CaseId)
	require.NoError(t, err)
	require.Len(t, list, 2, "the cancelled SAR stays in the case's history")
}

func TestLifecycle_CancelledIsFinal(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, err := uc.Cancel(f.Ctx, d.Id, d.Version, "")
	require.ErrorIs(t, err, models.BadParameterError, "a cancel needs a reason")

	st, err := uc.Cancel(f.Ctx, d.Id, d.Version, "Opened by mistake")
	require.NoError(t, err)
	require.Equal(t, models.SarStatusCancelled, st.Declaration.Status)
	require.Equal(t, "Opened by mistake", *st.Declaration.CancelReason)
	require.NotNil(t, st.Declaration.CancelledAt)
	require.Equal(t, d.Version, st.Declaration.Version, "a state change never bumps the version")
	require.Empty(t, st.AllowedActions)
	require.Equal(t, models.SarDeclarationCancelled, lastCaseEvent(t, f).EventType)

	ts, err := uc.ListTransitions(f.Ctx, d.Id)
	require.NoError(t, err)
	require.Len(t, ts, 1)
	require.Equal(t, models.SarActionCancel, ts[0].Action)
	require.Equal(t, models.SarStatusPending, ts[0].FromStatus)
	require.Equal(t, models.SarStatusCancelled, ts[0].ToStatus)
	require.Equal(t, "Opened by mistake", ts[0].Note)

	_, err = uc.Cancel(f.Ctx, d.Id, d.Version, "again")
	require.ErrorIs(t, err, models.ConflictError)
	requireSarCode(t, err, models.SarCodeTransitionNotAllowed)

	_, err = writeAnalysis(f.Ctx, uc, d.Id, d.Version, "new analysis")
	requireSarCode(t, err, models.SarCodeLocked)

	_, err = uc.StartGeneration(f.Ctx, d.Id)
	requireSarCode(t, err, models.SarCodeLocked)

	_, err = uc.Export(f.Ctx, d.Id, d.Version)
	requireSarCode(t, err, models.SarCodeLocked)

	_, err = uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
	requireSarCode(t, err, models.SarCodeLocked)
}

func TestLifecycle_TransitionChecks(t *testing.T) {
	t.Run("stale version", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		_, err := uc.Cancel(f.Ctx, d.Id, d.Version+1, "no")
		require.ErrorIs(t, err, models.ErrSarVersionConflict)
		require.Empty(t, f.Repo.Transitions)
	})
	t.Run("forbidden case", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		f.Security.Forbid()
		_, err := uc.Cancel(f.Ctx, d.Id, d.Version, "no")
		require.ErrorIs(t, err, models.ForbiddenError)
		_, err = uc.ListTransitions(f.Ctx, d.Id)
		require.ErrorIs(t, err, models.ForbiddenError)
	})
	t.Run("active job", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		f.SeedJob(t, d.Id, models.SarJobKindGenerate, models.SarJobStatusRunning)
		_, err := uc.Cancel(f.Ctx, d.Id, d.Version, "no")
		require.ErrorIs(t, err, ErrGenerationInProgress)
	})
}

func TestExportSnapshot_KeepsTheExportedDocument(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)

	_, err = uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
	require.NoError(t, err)

	snap, err := uc.GetExportSnapshot(f.Ctx, d.Id, exp.Id)
	require.NoError(t, err)
	require.Equal(t, exp.Id, snap.Export.Id)
	require.Equal(t, d.Version, snap.Export.DeclarationVersion)
	require.Equal(t, tracfinFormatKey, snap.FormatKey)
	require.NotEqual(t, "Paul", snap.Doc.Values[core.Path("declarant.coordonnees.prenom")].Value,
		"later edits never change the snapshot")
}

func TestExportSnapshot_ExportOfAnotherDeclaration(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err)

	other, err := uc.CreateDeclaration(f.Ctx, f.SiblingCaseId, tracfinFormatKey)
	require.NoError(t, err)

	_, err = uc.GetExportSnapshot(f.Ctx, other.Declaration.Id, exp.Id)
	require.ErrorIs(t, err, models.NotFoundError)
}
