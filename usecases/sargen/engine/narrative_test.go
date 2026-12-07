package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// The narrative drafted by the Case Agent is stored on the declaration, so the
// analyst finds it again after any number of round trips.
func TestRunJob_NarrativeIsStoredOnTheDeclaration(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
	f.Format.StructuredFn = func(string, *core.Document, json.RawMessage) error { return nil }
	f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"  Un récit.  "}`)}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	assert.Equal(t, "Un récit.", f.Repo.decl.NarrativeDraft)
	require.NotNil(t, f.Repo.decl.NarrativeDraftedAt)
	assert.Equal(t, "Un récit.", f.Repo.decl.AnalystText())
	assert.Empty(t, f.Repo.decl.Analysis, "the analyst's own text is never written")
}

// A narrative the format refuses is not stored.
func TestRunJob_RefusedNarrativeIsNotStored(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
	f.Format.StructuredFn = func(string, *core.Document, json.RawMessage) error { return errors.New("too long") }
	f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Un récit."}`)}})

	require.Error(t, o.RunJob(ctx, f.JobId), "the narrative step failing stops the job")

	assert.Empty(t, f.Repo.decl.NarrativeDraft)
	assert.Nil(t, f.Repo.decl.NarrativeDraftedAt)
}

// The analyst's own text wins over a previous draft.
func TestSarDeclaration_AnalystText(t *testing.T) {
	d := models.SarDeclaration{Analysis: " Mon analyse. ", NarrativeDraft: "Brouillon."}
	assert.Equal(t, "Mon analyse.", d.AnalystText())
	d.Analysis = "  "
	assert.Equal(t, "Brouillon.", d.AnalystText())
	d.NarrativeDraft = ""
	assert.Empty(t, d.AnalystText())
}
