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
		models.SarActionSendForReview, models.SarActionFile, models.SarActionCancel,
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

	_, err = uc.Transition(f.Ctx, first.Declaration.Id, first.Declaration.Version, models.SarActionCancel, "duplicate")
	require.NoError(t, err)

	again, err := uc.CreateDeclaration(f.Ctx, f.CaseId, tracfinFormatKey)
	require.NoError(t, err, "a new SAR can be created once the current one is cancelled")
	require.NotEqual(t, first.Declaration.Id, again.Declaration.Id)

	list, err := uc.ListDeclarations(f.Ctx, f.CaseId)
	require.NoError(t, err)
	require.Len(t, list, 2, "the cancelled SAR stays in the case's history")
}

func TestLifecycle_SendForReviewKeepsTheVersion(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	st, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "  please check  ")
	require.NoError(t, err)

	require.Equal(t, models.SarStatusInReview, st.Declaration.Status)
	require.Equal(t, d.Version, st.Declaration.Version, "a state change never bumps the version")
	require.NotNil(t, st.Declaration.SubmittedAt)
	require.Equal(t, []models.SarDeclarationAction{
		models.SarActionRecall, models.SarActionSendBack, models.SarActionFile, models.SarActionCancel,
	}, st.AllowedActions)

	ts, err := uc.ListTransitions(f.Ctx, d.Id)
	require.NoError(t, err)
	require.Len(t, ts, 1)
	require.Equal(t, models.SarActionSendForReview, ts[0].Action)
	require.Equal(t, models.SarStatusPending, ts[0].FromStatus)
	require.Equal(t, models.SarStatusInReview, ts[0].ToStatus)
	require.Equal(t, "please check", ts[0].Note)

	ev := lastCaseEvent(t, f)
	require.Equal(t, models.SarDeclarationSentForReview, ev.EventType)
	require.Equal(t, "please check", *ev.NewValue)
}

func TestLifecycle_InReviewIsReadOnlyButExportable(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "")
	require.NoError(t, err)

	_, err = uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
	require.ErrorIs(t, err, models.ConflictError)
	requireSarCode(t, err, models.SarCodeLocked)

	_, err = uc.UpdateAnalysis(f.Ctx, d.Id, d.Version, "new analysis", "")
	requireSarCode(t, err, models.SarCodeLocked)

	_, err = uc.StartGeneration(f.Ctx, d.Id)
	requireSarCode(t, err, models.SarCodeLocked)

	exp, err := uc.Export(f.Ctx, d.Id, d.Version)
	require.NoError(t, err, "the validator exports the SAR in review")
	require.Equal(t, d.Version, exp.DeclarationVersion, "the export made in review is not outdated")
}

func TestLifecycle_SendBackNeedsACommentAndReopensEdits(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "")
	require.NoError(t, err)

	_, err = uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendBack, "   ")
	require.ErrorIs(t, err, models.BadParameterError)

	st, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendBack, "Add the IBAN")
	require.NoError(t, err)
	require.Equal(t, models.SarStatusPending, st.Declaration.Status)
	require.Equal(t, models.SarDeclarationSentBack, lastCaseEvent(t, f).EventType)

	st, err = uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
	require.NoError(t, err, "a SAR sent back can be edited again")
	require.Greater(t, st.Declaration.Version, d.Version, "edits still bump the version")
}

func TestLifecycle_RecallReturnsToPending(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "")
	require.NoError(t, err)

	st, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionRecall, "")
	require.NoError(t, err)
	require.Equal(t, models.SarStatusPending, st.Declaration.Status)
	require.Equal(t, models.SarDeclarationRecalled, lastCaseEvent(t, f).EventType)
	require.Nil(t, lastCaseEvent(t, f).NewValue)
}

func TestLifecycle_CancelledIsFinal(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)

	_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionCancel, "")
	require.ErrorIs(t, err, models.BadParameterError, "a cancel needs a reason")

	st, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionCancel, "Opened by mistake")
	require.NoError(t, err)
	require.Equal(t, models.SarStatusCancelled, st.Declaration.Status)
	require.Equal(t, "Opened by mistake", *st.Declaration.CancelReason)
	require.NotNil(t, st.Declaration.CancelledAt)
	require.Empty(t, st.AllowedActions)
	require.Equal(t, models.SarDeclarationCancelled, lastCaseEvent(t, f).EventType)

	_, err = uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionSendForReview, "")
	require.ErrorIs(t, err, models.ConflictError)
	requireSarCode(t, err, models.SarCodeTransitionNotAllowed)

	_, err = uc.Export(f.Ctx, d.Id, d.Version)
	requireSarCode(t, err, models.SarCodeLocked)

	_, err = uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: "declarant.coordonnees.prenom", Value: "Paul"}})
	requireSarCode(t, err, models.SarCodeLocked)
}

func TestLifecycle_TransitionChecks(t *testing.T) {
	t.Run("stale version", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		_, err := uc.Transition(f.Ctx, d.Id, d.Version+1, models.SarActionSendForReview, "")
		require.ErrorIs(t, err, models.ErrSarVersionConflict)
		require.Empty(t, f.Repo.Transitions)
	})
	t.Run("not allowed from pending", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionRecall, "")
		requireSarCode(t, err, models.SarCodeTransitionNotAllowed)
	})
	t.Run("filing needs its details", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionFile, "")
		require.ErrorIs(t, err, models.BadParameterError)
	})
	t.Run("forbidden case", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		f.Security.Forbid()
		_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionCancel, "no")
		require.ErrorIs(t, err, models.ForbiddenError)
		_, err = uc.ListTransitions(f.Ctx, d.Id)
		require.ErrorIs(t, err, models.ForbiddenError)
	})
	t.Run("active job", func(t *testing.T) {
		uc, f := newTestUsecase(t)
		d := seedValidDeclaration(t, uc, f)
		f.SeedJob(t, d.Id, models.SarJobKindGenerate, models.SarJobStatusRunning)
		_, err := uc.Transition(f.Ctx, d.Id, d.Version, models.SarActionCancel, "no")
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
