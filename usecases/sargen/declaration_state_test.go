package sargen

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// The generation state of a declaration, as the API exposes it (read through
// JSON).

// stateJSON returns the top-level JSON object of a declaration state.
func stateJSON(t *testing.T, st core.DeclarationState) map[string]any {
	t.Helper()
	raw, err := json.Marshal(st)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// jsonKey returns the value of the top-level key name (case-insensitive) and
// whether the key is present at all.
func jsonKey(m map[string]any, name string) (any, bool) {
	for k, v := range m {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return nil, false
}

// A declaration never generated exposes generation: null.
func TestDeclarationState_GenerationNullWhenNeverGenerated(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	got, err := uc.GetDeclaration(f.Ctx, st.Declaration.Id)
	require.NoError(t, err)
	m := stateJSON(t, got)

	gen, ok := jsonKey(m, "generation")
	require.True(t, ok, "the state must expose a generation key")
	assert.Nil(t, gen, "no generate job yet: generation must be null")
}

// The generation of a declaration is the last generate job: status, job id and
// the public error of the job.
func TestDeclarationState_GenerationReportsLastGenerateJob(t *testing.T) {
	cases := []struct {
		name   string
		status models.SarJobStatus
		errMsg string
	}{
		{name: "pending", status: models.SarJobStatusPending},
		{name: "running", status: models.SarJobStatusRunning},
		{name: "failed with public error", status: models.SarJobStatusFailed, errMsg: "fournisseur indisponible"},
		{name: "done", status: models.SarJobStatusDone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc, f, declId := genReady(t, false)
			job := f.SeedJob(t, declId, models.SarJobKindGenerate, models.SarJobStatusPending)
			genMarkJob(t, f, job.Id, tc.status, tc.errMsg)

			got, err := uc.GetDeclaration(f.Ctx, declId)
			require.NoError(t, err)
			m := stateJSON(t, got)

			raw, ok := jsonKey(m, "generation")
			require.True(t, ok, "the state must expose a generation key")
			gen, ok := raw.(map[string]any)
			require.True(t, ok, "generation must be an object, got %T", raw)
			assert.Equal(t, string(tc.status), gen["status"])
			assert.Equal(t, job.Id.String(), gen["job_id"])
			if tc.errMsg != "" {
				assert.Equal(t, tc.errMsg, gen["error"], "the public error of the job is exposed")
			}
		})
	}
}

// A review job is not a generation: it does not feed generation.
func TestDeclarationState_GenerationIgnoresReviewJobs(t *testing.T) {
	uc, f, declId := genReady(t, false)
	f.SeedJob(t, declId, models.SarJobKindReview, models.SarJobStatusRunning)

	got, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	gen, ok := jsonKey(stateJSON(t, got), "generation")
	require.True(t, ok, "the state must expose a generation key")
	assert.Nil(t, gen, "a review job alone means never generated")
}

// A stale active job reads failed and is not the active job.
func TestDeclarationState_StaleJobIsNotActive(t *testing.T) {
	uc, f, declId := genReady(t, false)
	job := f.SeedJob(t, declId, models.SarJobKindGenerate, models.SarJobStatusRunning)
	f.Clock.Advance(uc.staleAfter() + time.Minute)

	got, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	require.NotNil(t, got.Generation)
	assert.Equal(t, models.SarJobStatusFailed, got.Generation.Status)
	assert.Equal(t, job.Id, got.Generation.JobId)
	assert.Nil(t, got.ActiveJobId, "a stale job is not active")
}

// A review job newer than a done generate job does not hide the generation.
func TestDeclarationState_ReviewNewerThanDoneGenerate(t *testing.T) {
	uc, f, declId := genReady(t, false)
	gen := f.SeedJob(t, declId, models.SarJobKindGenerate, models.SarJobStatusDone)
	f.SeedJob(t, declId, models.SarJobKindReview, models.SarJobStatusRunning)

	got, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	require.NotNil(t, got.Generation)
	assert.Equal(t, gen.Id, got.Generation.JobId)
	assert.Equal(t, models.SarJobStatusDone, got.Generation.Status)
}
