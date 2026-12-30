package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func TestRunJob_RateLimitCappedAfterTwoHours(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Err: RateLimited()})
	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)

	// First hit: the streak starts, the job snoozes.
	err := w.Work(ctx, workerJob(f, 1))
	var snooze *river.JobSnoozeError
	require.True(t, errors.As(err, &snooze), "got %v", err)
	require.NotNil(t, jobOf(t, f).RateLimitedSince)

	// Still within the window.
	f.Advance(RateLimitMaxDuration - time.Minute)
	err = w.Work(ctx, workerJob(f, 1))
	require.True(t, errors.As(err, &snooze), "got %v", err)
	require.Equal(t, models.SarJobStatusRunning, jobOf(t, f).Status)

	// Past 2 h: failed with the rate limit message, River job cancelled.
	f.Advance(2 * time.Minute)
	err = w.Work(ctx, workerJob(f, 1))
	var cancelErr *river.JobCancelError
	require.True(t, errors.As(err, &cancelErr), "got %v", err)
	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	require.Equal(t, "LLM provider rate limit exceeded for too long", j.Error)
}

func TestRunJob_RateLimitStreakResetsWhenATaskSucceeds(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Err: RateLimited()}, Step{})

	require.True(t, errors.Is(o.RunJob(ctx, f.JobId), models.LLMRateLimitedError))
	require.NotNil(t, jobOf(t, f).RateLimitedSince)

	f.Advance(RateLimitMaxDuration + time.Hour) // would exceed the cap, but the task now succeeds
	require.NoError(t, o.RunJob(ctx, f.JobId))
	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusDone, j.Status)
	require.Nil(t, j.RateLimitedSince)
}

func TestRunJob_ModelNotConfiguredFailsJobAndCancelsRiverJob(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Err: errors.Mark(errors.New("no model configured for generation (tier light)"), ErrLLMUnavailable)})
	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)

	err := w.Work(ctx, workerJob(f, 1))
	var cancelErr *river.JobCancelError
	require.True(t, errors.As(err, &cancelErr), "got %v", err)
	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	require.Equal(t, "generation impossible: the generation model is unavailable", j.Error)
}

func TestLlmberjackLLM_ConfigErrorsAreNonRetryable(t *testing.T) {
	_, err := NewLlmberjackLLM(nil, nil).Step(context.Background(), AgentRequest{RunID: "r", Tier: models.AiModelTierLight})
	require.True(t, errors.Is(err, ErrLLMUnavailable))
	require.Contains(t, err.Error(), "not configured")
}

func structuredAdding(ref core.ObjectRef) func(core.TaskKind, *core.Document, json.RawMessage) error {
	return func(_ core.TaskKind, doc *core.Document, _ json.RawMessage) error {
		doc.AddItem("personnes.pp", "pp", ref)
		return nil
	}
}

func TestRunJob_StructuredOutputOutsideSelectionIsRejectedWhole(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = structuredAdding(core.ObjectRef{Table: "persons", ObjectID: "stranger"})
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})
	f.Repo.selection = []models.SarSelectedObject{{TableName: "persons", ObjectId: "p1", Snapshot: map[string]any{}}}

	require.NoError(t, o.RunJob(ctx, f.JobId))
	require.Empty(t, f.Repo.Doc(t).ItemKeys("personnes.pp"), "nothing of the structured output is applied")
	out := string(f.Repo.Task(t, "place", "").Output)
	require.Contains(t, out, "object outside the selection: persons/stranger")
	require.Contains(t, out, core.CodeSourceOutOfScope)
}

func TestRunJob_StructuredOutputInsideSelectionIsApplied(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = structuredAdding(core.ObjectRef{Table: "persons", ObjectID: "p1"})
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})
	f.Repo.selection = []models.SarSelectedObject{{TableName: "persons", ObjectId: "p1", Snapshot: map[string]any{}}}

	require.NoError(t, o.RunJob(ctx, f.JobId))
	require.Len(t, f.Repo.Doc(t).ItemKeys("personnes.pp"), 1)
}

func TestRunJob_StructuredOutputChangingManualOrReviewedValuesIsRejectedWhole(t *testing.T) {
	const manual, reviewed = core.Path("personnes.pp[pp-1].nom"), core.Path("personnes.pp[pp-1].prenom")
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, func(d *core.Document) {
		withTwoPersons(d)
		d.Values[manual] = core.Value{Value: "Durand", Origin: core.OriginManual}
		d.Values[reviewed] = core.Value{Value: "Paul", Origin: core.OriginLLM, Reviewed: true}
	})
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = func(_ core.TaskKind, doc *core.Document, _ json.RawMessage) error {
		doc.AddItem("personnes.pp", "pp") // would be fine alone
		doc.Values[manual] = core.Value{Value: "Dupont", Origin: core.OriginLLM}
		delete(doc.Values, reviewed)
		return nil
	}
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})

	require.NoError(t, o.RunJob(ctx, f.JobId))
	doc := f.Repo.Doc(t)
	require.Len(t, doc.ItemKeys("personnes.pp"), 2, "nothing of the structured output is applied")
	require.Equal(t, "Durand", doc.Values[manual].Value)
	require.Equal(t, "Paul", doc.Values[reviewed].Value)
	out := string(f.Repo.Task(t, "place", "").Output)
	require.Contains(t, out, core.CodeOriginNotAllowed)
	require.Contains(t, out, "values written or reviewed by the analyst: "+string(manual)+", "+string(reviewed))
}

func TestRunJob_StructuredOutputOnlyAddingItemsKeepsManualValues(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, func(d *core.Document) {
		withTwoPersons(d)
		d.Values["personnes.pp[pp-1].nom"] = core.Value{Value: "Durand", Origin: core.OriginManual}
	})
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = func(_ core.TaskKind, doc *core.Document, _ json.RawMessage) error {
		doc.AddItem("personnes.pp", "pp")
		return nil
	}
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})

	require.NoError(t, o.RunJob(ctx, f.JobId))
	doc := f.Repo.Doc(t)
	require.Len(t, doc.ItemKeys("personnes.pp"), 3)
	require.Equal(t, "Durand", doc.Values["personnes.pp[pp-1].nom"].Value)
}

// A structured output that leaves the document byte-identical (the understanding
// note) completes the task and stores its output, but writes no document and
// bumps no version.
func TestRunJob_StructuredOutputThatChangesNothingBumpsNoVersion(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("note", "")}}
	f.Format.StructuredFn = func(core.TaskKind, *core.Document, json.RawMessage) error { return nil }
	f.Runner.On("note", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})
	versionBefore := f.Repo.decl.Version

	require.NoError(t, o.RunJob(ctx, f.JobId))

	task := f.Repo.Task(t, "note", "")
	require.Equal(t, models.SarJobStatusDone, task.Status)
	require.Equal(t, versionBefore, f.Repo.decl.Version, "no version bump")
	require.Equal(t, 0, f.Repo.UpdateCalls, "the document is not written")
	require.False(t, task.Wrote)
}
