package sargen

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

// analysisReady returns a declaration with a selection and no analysis: the
// Inputs step before the analysis is drafted. No organization settings are
// needed to draft the analysis.
func analysisReady(t *testing.T) (*Usecase, *fakes, uuid.UUID) {
	t.Helper()
	uc, f := newTestUsecase(t)
	declId := createFresh(t, uc, f).Declaration.Id
	genSelect(t, uc, f, declId, "t1")
	return uc, f, declId
}

func TestStartAnalysis_StartsAnAnalysisJob(t *testing.T) {
	uc, f, declId := analysisReady(t)
	version := f.Repo.Declarations[declId].Version

	job, err := uc.StartAnalysis(f.Ctx, declId, false)
	require.NoError(t, err)
	assert.Equal(t, models.SarJobKindAnalysis, job.Kind)
	assert.Equal(t, models.SarJobStatusPending, job.Status)
	assert.Len(t, f.Enqueuer.Calls, 1)
	assert.Equal(t, version, f.Repo.Declarations[declId].Version, "nothing is written before the job runs")

	st, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	require.NotNil(t, st.AnalysisGeneration)
	assert.Equal(t, job.Id, st.AnalysisGeneration.JobId)
	assert.Nil(t, st.Generation, "an analysis job is not the generation")
	require.NotNil(t, st.ActiveJobId)
	assert.False(t, st.SelectionFrozen)

	// The job locks the declaration like any job.
	_, err = uc.StartAnalysis(f.Ctx, declId, true)
	require.ErrorIs(t, err, models.ErrSarJobAlreadyActive)
	_, err = uc.UpdateStructuredContext(f.Ctx, declId, version, models.SarContextSectionAnalysis, utils.Ptr("x"), nil)
	require.ErrorIs(t, err, ErrGenerationInProgress)
}

func TestStartAnalysis_RefusedWithoutSelection(t *testing.T) {
	uc, f := newTestUsecase(t)
	declId := createFresh(t, uc, f).Declaration.Id

	_, err := uc.StartAnalysis(f.Ctx, declId, false)
	requireSarCode(t, err, models.SarCodeGenerationPrecondition)
	assert.Contains(t, errorAndIssuePaths(err), string(PreconditionSelectionPath))
	assert.Zero(t, f.Gen.JobCreates)
}

func TestStartAnalysis_RefusedWithoutAiAccess(t *testing.T) {
	uc, f, declId := analysisReady(t)
	f.AI.Deny()

	_, err := uc.StartAnalysis(f.Ctx, declId, false)
	require.ErrorIs(t, err, models.ForbiddenError)
	assert.Zero(t, f.Gen.JobCreates)
}

func TestStartAnalysis_RefusedOnceTheDraftIsGenerated(t *testing.T) {
	uc, f, declId := analysisReady(t)
	f.SeedDoneGeneration(t, declId)

	_, err := uc.StartAnalysis(f.Ctx, declId, true)
	require.ErrorIs(t, err, ErrSelectionFrozen)
	assert.Zero(t, f.Gen.JobCreates)
}

// A drafted analysis is replaced only with confirmation, accepted or not.
func TestStartAnalysis_DraftedAnalysisNeedsConfirmation(t *testing.T) {
	uc, f, declId := analysisReady(t)
	storeAgentAnalysis(t, uc, f, declId, "Drafted by agent.")

	_, err := uc.StartAnalysis(f.Ctx, declId, false)
	require.ErrorIs(t, err, ErrAnalysisOverwriteUnconfirmed)

	st, err := uc.UpdateStructuredContext(f.Ctx, declId, f.Repo.Declarations[declId].Version,
		models.SarContextSectionAnalysis, nil, utils.Ptr(true))
	require.NoError(t, err)
	require.True(t, st.StructuredContext.Analysis.Reviewed)
	_, err = uc.StartAnalysis(f.Ctx, declId, false)
	require.ErrorIs(t, err, ErrAnalysisOverwriteUnconfirmed)
	assert.Zero(t, f.Gen.JobCreates)

	job, err := uc.StartAnalysis(f.Ctx, declId, true)
	require.NoError(t, err)
	assert.Equal(t, models.SarJobKindAnalysis, job.Kind)
}

// An analysis the analyst wrote is never replaced; once emptied, it may be
// drafted again.
func TestStartAnalysis_HumanAnalysisIsNeverReplaced(t *testing.T) {
	uc, f, declId := analysisReady(t)
	st, err := uc.UpdateStructuredContext(f.Ctx, declId, f.Repo.Declarations[declId].Version,
		models.SarContextSectionAnalysis, utils.Ptr("Written by the analyst."), nil)
	require.NoError(t, err)

	_, err = uc.StartAnalysis(f.Ctx, declId, true)
	require.ErrorIs(t, err, ErrAnalysisHumanWritten)
	assert.Zero(t, f.Gen.JobCreates)

	_, err = uc.UpdateStructuredContext(f.Ctx, declId, st.Declaration.Version,
		models.SarContextSectionAnalysis, utils.Ptr(""), nil)
	require.NoError(t, err)
	_, err = uc.StartAnalysis(f.Ctx, declId, false)
	require.NoError(t, err)
}

// A legacy analysis (written through PUT /analysis) is the analyst's too.
func TestStartAnalysis_LegacyAnalysisIsHuman(t *testing.T) {
	uc, f, declId := analysisReady(t)
	genAnalyse(t, uc, f, declId)

	_, err := uc.StartAnalysis(f.Ctx, declId, true)
	require.ErrorIs(t, err, ErrAnalysisHumanWritten)
}

// A failed analysis job is resumed with the start refusals, except the
// confirmation, given when it started.
func TestResumeJob_AnalysisAppliesStartRefusals(t *testing.T) {
	uc, f, declId := analysisReady(t)
	storeAgentAnalysis(t, uc, f, declId, "Drafted by agent.")
	failed := f.SeedJob(t, declId, models.SarJobKindAnalysis, models.SarJobStatusFailed)

	job, err := uc.ResumeJob(f.Ctx, failed.Id)
	require.NoError(t, err)
	assert.Equal(t, failed.Id, job.Id)

	uc, f, declId = analysisReady(t)
	_, err = uc.UpdateStructuredContext(f.Ctx, declId, f.Repo.Declarations[declId].Version,
		models.SarContextSectionAnalysis, utils.Ptr("Written by the analyst."), nil)
	require.NoError(t, err)
	failed = f.SeedJob(t, declId, models.SarJobKindAnalysis, models.SarJobStatusFailed)
	_, err = uc.ResumeJob(f.Ctx, failed.Id)
	require.ErrorIs(t, err, ErrAnalysisHumanWritten)
}
