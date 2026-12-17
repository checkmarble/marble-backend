package engine

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// Real TRACFIN 1.4.0 paths.
const (
	pathNomPP1       = "personnes.pp[pp-1].etatCivil.nomNaissance" // copied: needs a source
	pathNomPP2       = "personnes.pp[pp-2].etatCivil.nomNaissance"
	pathImplPP1      = "personnes.pp[pp-1].implication" // judgment: justification + confidence
	pathMontantTotal = "operations.montantTotal"        // computed
	implicationValue = "Personne soupçonnée / Personne impliquée"
	tgtPP1           = "personnes.pp[pp-1]"
	tgtPP2           = "personnes.pp[pp-2]"
)

// ---------- helpers (specific to this file) ----------

// seedDocument replaces the declaration document by the one built by change
// (nil = empty document).
func seedDocument(t *testing.T, f *fakes, change func(d *core.Document)) {
	t.Helper()
	d := core.NewDocument()
	if change != nil {
		change(d)
	}
	b, err := json.Marshal(d)
	require.NoError(t, err)
	f.Repo.decl.Document = b
}

// withTwoPersons seeds the existing items personnes.pp[pp-1] and personnes.pp[pp-2].
func withTwoPersons(d *core.Document) {
	d.AddItem("personnes.pp", "pp")
	d.AddItem("personnes.pp", "pp")
}

func outputWith(fills ...core.Fill) core.TaskOutput {
	return core.TaskOutput{Fills: fills}
}

func jobOf(t *testing.T, f *fakes) models.SarGenerationJob {
	t.Helper()
	j, err := f.Repo.GetSarGenerationJob(context.Background(), nil, f.JobId)
	require.NoError(t, err)
	return j
}

func questionsOf(t *testing.T, f *fakes, status models.SarQuestionStatus) []models.SarQuestion {
	t.Helper()
	qs, err := f.Repo.ListSarQuestions(context.Background(), nil, f.DeclId, status)
	require.NoError(t, err)
	return qs
}

func valueOf(t *testing.T, f *fakes, path string) (core.Value, bool) {
	t.Helper()
	v, ok := f.Repo.Doc(t).Values[core.Path(path)]
	return v, ok
}

// ---------- orchestrator ----------

func TestRunJob_RunsDependenciesInOrder(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	b := Spec("b", tgtPP2, "a")
	// b is listed first: it must still wait for a.
	f.Format.Waves = [][]core.TaskSpec{{b, a}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})
	f.Runner.On("b", tgtPP2, Step{Out: outputWith(Fill(pathNomPP2, "MARTIN"))})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, []string{key("a", tgtPP1), key("b", tgtPP2)}, f.Runner.Calls)
	require.Equal(t, models.SarJobStatusDone, jobOf(t, f).Status)
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "a", tgtPP1).Status)
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "b", tgtPP2).Status)
}

func TestResume_DoesNotReapplyDoneTask(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, nil)

	// A creates the first personne (provisional key), B completes it.
	a := Spec("a", "personnes.pp")
	b := Spec("b", tgtPP1, "a")
	f.Format.Waves = [][]core.TaskSpec{{a}, {b}}
	f.Runner.On("a", "personnes.pp", Step{Out: outputWith(Fill("personnes.pp[+a].etatCivil.nomNaissance", "DUPONT"))})
	f.Runner.On("b", tgtPP1,
		Step{Err: errProvider}, // technical error on the first pass
		Step{Out: outputWith(Fill(pathImplPP1, implicationValue))},
	)

	// First pass: A done, B fails, RunJob returns the technical error for River.
	err := o.RunJob(ctx, f.JobId)
	require.Error(t, err)
	require.True(t, errors.Is(err, errProvider))
	require.Equal(t, models.SarJobStatusRunning, jobOf(t, f).Status)
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "a", "personnes.pp").Status)
	require.Equal(t, models.SarJobStatusFailed, f.Repo.Task(t, "b", tgtPP1).Status)

	// Resume: A is not run again, B is.
	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, 1, f.Runner.Count("a", "personnes.pp"))
	require.Equal(t, 2, f.Runner.Count("b", tgtPP1))
	// A's personne exists exactly once: a re-application would have created pp-2.
	doc := f.Repo.Doc(t)
	require.Equal(t, []string{"pp-1"}, doc.ItemKeys("personnes.pp"))
	v, ok := valueOf(t, f, pathNomPP1)
	require.True(t, ok)
	require.Equal(t, "DUPONT", v.Value)
	require.Equal(t, models.SarJobStatusDone, jobOf(t, f).Status)
}

func TestResume_OrphanRunningTaskIsRetriedAtOnce(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1,
		Step{Err: errProvider},
		Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))},
	)
	require.Error(t, o.RunJob(ctx, f.JobId))

	// The worker died mid-task, just now: the task is still running. The next
	// run takes it back at once (a job has one run at a time).
	f.Repo.SetTask(t, "a", tgtPP1, func(x *models.SarGenerationTask) {
		x.Status = models.SarJobStatusRunning
		started := f.Now()
		x.StartedAt = &started
	})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, 2, f.Runner.Count("a", tgtPP1))
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "a", tgtPP1).Status)
	v, ok := valueOf(t, f, pathNomPP1)
	require.True(t, ok)
	require.Equal(t, "DUPONT", v.Value)
}

func TestRunJob_TaskCannotWriteOutsideTarget(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(
		Fill(pathNomPP1, "DUPONT"),
		Fill(pathNomPP2, "INTRUS"), // pp-2 is not the target of the task
	)})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	_, ok := valueOf(t, f, pathNomPP2)
	require.False(t, ok, "a fill outside the target must not be written")
	v, ok := valueOf(t, f, pathNomPP1)
	require.True(t, ok)
	require.Equal(t, "DUPONT", v.Value)
}

func TestApplyTaskOutput_ConcurrentManualEdit(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{
		Out: outputWith(Fill(pathNomPP1, "LLM")),
		// The analyst types a value while the task runs, before its output is applied.
		Before: func() { f.Repo.ManualEdit(t, core.Path(pathNomPP1), "MANUAL") },
	})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	v, ok := valueOf(t, f, pathNomPP1)
	require.True(t, ok)
	require.Equal(t, "MANUAL", v.Value, "the manual value must be kept")
	require.Equal(t, core.OriginManual, v.Origin)

	task := f.Repo.Task(t, "a", tgtPP1)
	require.Equal(t, models.SarJobStatusDone, task.Status)
	// The refused fill is kept as a conflict in the task output (decoded: the
	// "conflicts" key is always present, null when empty).
	var out taskResult
	require.NoError(t, json.Unmarshal(task.Output, &out))
	require.Len(t, out.Conflicts, 1)
	require.Equal(t, core.Path(pathNomPP1), out.Conflicts[0].Path)
	require.Equal(t, "MANUAL", out.Conflicts[0].Current.Value, "the kept manual value")
	require.Equal(t, "LLM", out.Conflicts[0].Value, "the proposed model value")
	require.NotContains(t, out.Applied, core.Path(pathNomPP1))
}

func TestRunJob_RateLimitSnoozes(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Err: RateLimited()})

	// RunJob keeps the rate limit detectable.
	err := o.RunJob(ctx, f.JobId)
	require.True(t, errors.Is(err, models.LLMRateLimitedError))
	require.Equal(t, models.SarJobStatusRunning, jobOf(t, f).Status)

	// The worker turns it into a snooze, without counting an attempt.
	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)
	for _, attempt := range []int{1, testMaxAttempts} {
		err := w.Work(ctx, workerJob(f, attempt))
		var snooze *river.JobSnoozeError
		require.True(t, errors.As(err, &snooze), "attempt %d: expected a snooze, got %v", attempt, err)
		require.Equal(t, RateLimitSnooze, snooze.Duration)
		require.NotEqual(t, models.SarJobStatusFailed, jobOf(t, f).Status,
			"a rate limit on the last attempt must not fail the job")
	}
}

func TestRunJob_TechnicalFailureReturnsErrorForRiverRetry(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	b := Spec("b", tgtPP1, "a")
	c := Spec("c", tgtPP2, "a")
	f.Format.Waves = [][]core.TaskSpec{{a}, {b, c}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})
	// B fails only once C has started: the test is about a task already in
	// flight, not about which goroutine the scheduler runs first (runWave
	// starts no task after a failure).
	cStarted := make(chan struct{})
	f.Runner.On("b", tgtPP1, Step{Err: errProvider, Before: func() {
		select {
		case <-cStarted:
		case <-time.After(5 * time.Second):
		}
	}})
	f.Runner.On("c", tgtPP2, Step{Out: outputWith(Fill(pathNomPP2, "MARTIN")), Before: func() { close(cStarted) }})

	err := o.RunJob(ctx, f.JobId)
	require.Error(t, err)
	require.True(t, errors.Is(err, errProvider))

	// The job stays running for River to retry; the worker marks it failed on the last attempt.
	require.Equal(t, models.SarJobStatusRunning, jobOf(t, f).Status)
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "a", tgtPP1).Status)
	require.Equal(t, models.SarJobStatusFailed, f.Repo.Task(t, "b", tgtPP1).Status)
	// The task in flight alongside the failing one still finishes.
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "c", tgtPP2).Status)
	_, ok := valueOf(t, f, pathNomPP2)
	require.True(t, ok)
}

func TestTaskQuestionsArePersistedWithoutDuplicates(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	question := core.QuestionDraft{
		Paths: []core.Path{pathImplPP1},
		Text:  "Quelle est l'implication de cette personne ?",
	}
	a := Spec("a", tgtPP1)
	b := Spec("b", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}, {b}}
	f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{question}}})
	f.Runner.On("b", tgtPP1, Step{
		Out: core.TaskOutput{Questions: []core.QuestionDraft{question}},
		// The question raised by A is closed before B asks it again.
		Before: func() {
			var ids []uuid.UUID
			for _, q := range questionsOf(t, f, "") {
				ids = append(ids, q.Id)
			}
			analyst := uuid.New()
			require.NoError(t, f.Repo.CloseSarQuestions(ctx, nil, ids, models.SarQuestionStatusResolved, &analyst))
		},
	})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	qs := questionsOf(t, f, "")
	require.Len(t, qs, 1, "same paths and text must not be persisted twice, closed ones included")
	require.Equal(t, models.SarQuestionStatusResolved, qs[0].Status)
	require.Equal(t, []string{pathImplPP1}, qs[0].Paths)
}

// A question the system closed (the selection changed after a failed job) was
// never seen by the analyst: the resumed job may ask it again.
func TestQuestionClosedBySystemIsAskedAgain(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	text := "Quelle est l'implication de cette personne ?"
	oldTask := uuid.New()
	require.NoError(t, f.Repo.CreateSarQuestions(ctx, nil, []models.SarQuestion{{
		Id: uuid.New(), DeclarationId: f.DeclId, TaskId: &oldTask, Kind: models.SarQuestionKindQuestion,
		Paths: []string{pathImplPP1}, Text: text, Status: models.SarQuestionStatusOpen,
	}}))
	ids := []uuid.UUID{questionsOf(t, f, "")[0].Id}
	require.NoError(t, f.Repo.CloseSarQuestions(ctx, nil, ids, models.SarQuestionStatusDismissed, nil))

	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{{
		Paths: []core.Path{pathImplPP1}, Text: text,
	}}}})
	require.NoError(t, o.RunJob(ctx, f.JobId))

	open := questionsOf(t, f, models.SarQuestionStatusOpen)
	require.Len(t, open, 1, "asked again")
	require.Equal(t, text, open[0].Text)
	require.Len(t, questionsOf(t, f, ""), 2, "the system-closed one is kept as history")
}

func TestReviewTaskNeverWritesDocument(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	// A finding raised by a previous review.
	require.NoError(t, f.Repo.CreateSarQuestions(ctx, nil, []models.SarQuestion{{
		Id: uuid.New(), DeclarationId: f.DeclId, Kind: models.SarQuestionKindReviewFinding,
		Severity: "minor", Paths: []string{pathNomPP1}, Text: "ancien constat",
		Status: models.SarQuestionStatusOpen, CreatedAt: f.Now(),
	}}))

	review := Spec(core.TaskKindReview, tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{review}}
	f.Runner.On(core.TaskKindReview, tgtPP1, Step{Out: core.TaskOutput{
		// A review never writes: this fill must be ignored.
		Fills: []core.Fill{Fill(pathNomPP1, "INTRUS")},
		Findings: []core.ReviewFinding{{
			Paths: []core.Path{pathNomPP1}, Severity: "major", Message: "Nom à vérifier",
		}},
	}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, 1, f.Repo.decl.Version, "the document version must not change")
	require.Equal(t, 0, f.Repo.UpdateCalls)
	_, ok := valueOf(t, f, pathNomPP1)
	require.False(t, ok)

	open := questionsOf(t, f, models.SarQuestionStatusOpen)
	require.Len(t, open, 1)
	require.Equal(t, models.SarQuestionKindReviewFinding, open[0].Kind)
	require.Equal(t, "Nom à vérifier", open[0].Text)
	require.Equal(t, models.SarQuestionSeverityMajor, open[0].Severity)

	for _, q := range questionsOf(t, f, "") {
		if q.Text == "ancien constat" {
			require.NotEqual(t, models.SarQuestionStatusOpen, q.Status, "the previous open finding must be replaced")
		}
	}
}

func TestRunJob_StampsOriginAndTaskIdOnFills(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	fill := Fill(pathNomPP1, "DUPONT")
	fill.Origin = core.OriginManual // the agent claims the manual origin, and gives no task id
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(fill)})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	v, ok := valueOf(t, f, pathNomPP1)
	require.True(t, ok)
	require.Equal(t, core.OriginLLM, v.Origin)
	require.NotNil(t, v.TaskID)
	require.Equal(t, f.Repo.Task(t, "a", tgtPP1).Id, *v.TaskID)
}

func TestRunJob_ComputeOnlyAfterAllFillTasks(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	}

	f.Format.ComputeFn = func(*core.Document) core.ComputeResult {
		record("compute")
		return core.ComputeResult{Fills: []core.Fill{{Path: pathMontantTotal, Value: "100"}}}
	}
	a := Spec("a", tgtPP1)
	b := Spec("b", tgtPP2)
	f.Format.Waves = [][]core.TaskSpec{{a}, {b}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT")), Before: func() { record("run:a") }})
	f.Runner.On("b", tgtPP2, Step{Out: outputWith(Fill(pathNomPP2, "MARTIN")), Before: func() { record("run:b") }})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, []string{"run:a", "run:b", "compute"}, events,
		"compute must run once, after every fill task is done")
	v, ok := valueOf(t, f, pathMontantTotal)
	require.True(t, ok)
	require.Equal(t, "100", v.Value)
	require.Equal(t, core.OriginComputed, v.Origin)
}

func TestRunJob_QuestionPathsRewrittenFromProvisionalKeys(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, nil)

	const provisional = "personnes.pp[+a].etatCivil.nomNaissance"
	a := Spec("a", "personnes.pp")
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", "personnes.pp", Step{Out: core.TaskOutput{
		Fills: []core.Fill{Fill(provisional, "DUPONT")},
		Questions: []core.QuestionDraft{{
			Paths: []core.Path{core.Path(provisional)},
			Text:  "Confirmer le nom de naissance ?",
		}},
	}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	items := f.Repo.Doc(t).ItemKeys("personnes.pp")
	require.Len(t, items, 1)
	real := "personnes.pp[" + items[0] + "].etatCivil.nomNaissance"
	_, ok := valueOf(t, f, real)
	require.True(t, ok)

	qs := questionsOf(t, f, "")
	require.Len(t, qs, 1)
	require.Equal(t, []string{real}, qs[0].Paths, "the question must cite the real item key, not [+a]")
}

func TestRunJob_SupersededAttemptOutputDiscarded(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{
		Out: outputWith(Fill(pathNomPP1, "DUPONT")),
		// A newer run took the task over and finished it while this one was in flight.
		Before: func() {
			f.Repo.SetTask(t, "a", tgtPP1, func(x *models.SarGenerationTask) {
				x.Status = models.SarJobStatusDone
				x.Attempts++
				x.Output = nil
			})
		},
	})

	// The superseded result is discarded, which is not a technical failure.
	require.NoError(t, o.RunJob(ctx, f.JobId))

	_, ok := valueOf(t, f, pathNomPP1)
	require.False(t, ok, "the output of a superseded attempt must not be applied")
	require.Equal(t, 1, f.Repo.decl.Version)
}

func TestRunJob_MissingPromptFailsJob(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})
	f.Prompts.Missing["prompts/a.md"] = true

	// The returned error is not part of the contract here: the job state is.
	_ = o.RunJob(ctx, f.JobId)

	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	require.Contains(t, j.Error, "missing prompt")
	require.Contains(t, j.Error, "prompts/a.md")
	require.Equal(t, 0, f.Runner.Count("a", tgtPP1), "no task may run when a prompt is missing")
}

// runawayPlan plans one new task after every wave, without end: a Format bug
// the task cap must stop.
func runawayPlan(st core.PlanState) []core.TaskSpec {
	s := Spec("correction", tgtPP1)
	s.Payload = map[string]any{"round": len(st.Done)}
	return []core.TaskSpec{s}
}

func TestRunJob_TaskCapFailsJob(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	f.Repo.selection = []models.SarSelectedObject{{Id: uuid.New()}, {Id: uuid.New()}}
	f.Format.PlanFn = runawayPlan

	err := o.RunJob(ctx, f.JobId)
	require.True(t, errors.Is(err, ErrTooManyTasks), "got %v", err)

	limit := maxTasks(2)
	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	require.Contains(t, j.Error, "too many generation tasks")
	tasks, err := f.Repo.ListSarGenerationTasks(ctx, nil, f.JobId)
	require.NoError(t, err)
	require.Len(t, tasks, limit, "no task is created past the cap")
	require.Equal(t, limit, f.Runner.Count("correction", tgtPP1))
}

// The task cap grows with the selection but never past maxTasksCeiling (each
// task is LLM calls): a large selection is capped at 300 tasks.
func TestRunJob_TaskCapCeiling(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	selected := 50
	require.Greater(t, maxTasksBase+maxTasksPerObject*selected, 300)
	f.Repo.selection = make([]models.SarSelectedObject, selected)
	for i := range f.Repo.selection {
		f.Repo.selection[i] = models.SarSelectedObject{Id: uuid.New()}
	}
	f.Format.PlanFn = runawayPlan

	err := o.RunJob(ctx, f.JobId)
	require.True(t, errors.Is(err, ErrTooManyTasks), "got %v", err)

	require.Equal(t, 300, maxTasks(selected))
	tasks, err := f.Repo.ListSarGenerationTasks(ctx, nil, f.JobId)
	require.NoError(t, err)
	require.Len(t, tasks, 300, "no task is created past the ceiling")
	require.Equal(t, 300, f.Runner.Count("correction", tgtPP1))
}

// A model output never arrives "reviewed": the value is stored to review and a
// later task can still correct it. Same for the fills of a question option.
func TestRunJob_ModelCannotMarkValuesReviewed(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	reviewed := Fill(pathNomPP1, "DUPONT")
	reviewed.Reviewed = true
	optFill := Fill(pathImplPP1, "v")
	optFill.Reviewed = true
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}, {Spec("b", tgtPP1, "a")}}
	f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{
		Fills: []core.Fill{reviewed},
		Questions: []core.QuestionDraft{{
			Paths: []core.Path{pathImplPP1}, Text: "Implication ?",
			Options: []core.QuestionOption{{Label: "x", Fills: []core.Fill{optFill}}},
		}},
	}})
	// Observed on the worker goroutine, asserted on the test goroutine.
	var reviewedBeforeB bool
	f.Runner.On("b", tgtPP1, Step{
		Before: func() {
			v, _ := valueOf(t, f, pathNomPP1)
			reviewedBeforeB = v.Reviewed
		},
		Out: outputWith(Fill(pathNomPP1, "DURAND")),
	})
	require.NoError(t, o.RunJob(ctx, f.JobId))
	require.False(t, reviewedBeforeB, "a model value is never stored as reviewed")

	v, _ := valueOf(t, f, pathNomPP1)
	require.Equal(t, "DURAND", v.Value, "the later correction applies")
	require.False(t, v.Reviewed)
	qs := questionsOf(t, f, "")
	require.Len(t, qs, 1)
	var opts []core.QuestionOption
	require.NoError(t, json.Unmarshal(qs[0].Options, &opts))
	require.False(t, opts[0].Fills[0].Reviewed)
}

func TestQuestionOptionFillsAreStampedWithLLMOrigin(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{{
		Paths: []core.Path{pathImplPP1}, Text: "Implication ?",
		Options: []core.QuestionOption{{Label: "x", Fills: []core.Fill{{Path: pathImplPP1, Value: "v", Origin: core.OriginOrgSetting}}}},
	}}}})
	require.NoError(t, o.RunJob(ctx, f.JobId))

	qs := questionsOf(t, f, "")
	require.Len(t, qs, 1)
	var opts []core.QuestionOption
	require.NoError(t, json.Unmarshal(qs[0].Options, &opts))
	require.Equal(t, core.OriginLLM, opts[0].Fills[0].Origin, "the model never picks the origin")
	require.NotNil(t, opts[0].Fills[0].TaskID)
}

// A task output records whether it changed the document: the selection stays
// editable after a failed job whose done tasks all wrote nothing.
func TestRunJob_TaskOutputRecordsWhetherTheDocumentChanged(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	writer := Spec("a", tgtPP1)
	silent := Spec("b", tgtPP2)
	f.Format.Waves = [][]core.TaskSpec{{writer, silent}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})
	f.Runner.On("b", tgtPP2, Step{Out: core.TaskOutput{}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.True(t, f.Repo.Task(t, "a", tgtPP1).Wrote)
	require.False(t, f.Repo.Task(t, "b", tgtPP2).Wrote)
}

// A failed task whose spec is no longer planned when the job resumes (the
// analysis changed in between) is deleted and never runs: only the task of the
// current plan runs, so its output is applied once.
func TestResume_StaleNotDoneTaskIsDeletedNotRun(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	old := Spec("a", tgtPP1)
	old.Payload = map[string]any{"analysis": "first text"}
	f.Format.Waves = [][]core.TaskSpec{{old}}
	f.Runner.On("a", tgtPP1, Step{Err: errProvider})
	require.Error(t, o.RunJob(ctx, f.JobId))
	require.Equal(t, 1, f.Runner.Count("a", tgtPP1))

	// The analyst edits the analysis: the plan now carries another payload.
	cur := Spec("a", tgtPP1)
	cur.Payload = map[string]any{"analysis": "edited text"}
	f.Format.Waves = [][]core.TaskSpec{{cur}}
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, 2, f.Runner.Count("a", tgtPP1), "one run for the failed task, one for the current plan, none for the stale task")
	tasks, err := f.Repo.ListSarGenerationTasks(ctx, nil, f.JobId)
	require.NoError(t, err)
	require.Len(t, tasks, 1, "the stale task is deleted")
	require.Equal(t, models.SarJobStatusDone, tasks[0].Status)
	require.Contains(t, string(tasks[0].Input), "edited text")
}

// A timeout cancels ctx: the task must still end up failed (claimable), not running.
func TestRunJob_CancelledContextLeavesTaskFailed(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	ctx, cancel := context.WithCancel(context.Background())

	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Err: context.DeadlineExceeded, Before: cancel})

	err := o.RunJob(ctx, f.JobId)
	require.Error(t, err)
	require.Equal(t, models.SarJobStatusFailed, f.Repo.Task(t, "a", tgtPP1).Status)

	// Next River attempt reclaims it.
	f.Runner.On("a", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})
	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	require.Equal(t, models.SarJobStatusDone, f.Repo.Task(t, "a", tgtPP1).Status)
}

func TestRunJob_RunnerPanicFailsTask(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Before: func() { panic("boom") }})

	err := o.RunJob(context.Background(), f.JobId)
	require.Error(t, err)
	require.Equal(t, models.SarJobStatusFailed, f.Repo.Task(t, "a", tgtPP1).Status)
}

// A job starts pending; RunJob makes it running (and bumps updated_at).
func TestRunJob_JobBecomesRunning(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	require.Equal(t, models.SarJobStatusPending, jobOf(t, f).Status)
	f.Advance(5 * 60e9)

	var during models.SarJobStatus
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Before: func() { during = jobOf(t, f).Status }})

	require.NoError(t, o.RunJob(context.Background(), f.JobId))

	require.Equal(t, models.SarJobStatusRunning, during, "the job is running while its tasks run")
	require.Equal(t, []models.SarJobStatus{models.SarJobStatusRunning, models.SarJobStatusDone}, f.Repo.StatusHistory)
}

// A finished job is left alone (guarded transition).
func TestRunJob_FinishedJobIsNotRestarted(t *testing.T) {
	o, f := newTestOrchestrator(t)
	f.Repo.jobs[f.JobId].Status = models.SarJobStatusFailed
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}

	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	require.Equal(t, models.SarJobStatusFailed, jobOf(t, f).Status)
	require.Empty(t, f.Runner.Calls)
}

// Question paths and option fills stay within the task's part.
func TestRunJob_QuestionOutsideTargetIsNotPersisted(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	const unresolved = "personnes.pp[+z].etatCivil.nomNaissance"
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{
		{
			// Mixed: one path inside, one in another person, one never created.
			Paths: []core.Path{pathImplPP1, pathNomPP2, unresolved},
			Text:  "Implication ?",
			Options: []core.QuestionOption{{Label: "x", Fills: []core.Fill{
				{Path: pathImplPP1, Value: "v"},
				{Path: pathNomPP2, Value: "INTRUS"}, // outside the kept paths: the whole option is dropped
			}}},
		},
		{
			// Every path outside: not asked at all (it could only be dismissed).
			Paths:   []core.Path{pathNomPP2},
			Text:    "Nom de l'autre personne ?",
			Options: []core.QuestionOption{{Label: "y", Fills: []core.Fill{{Path: pathNomPP2, Value: "Z"}}}},
		},
	}}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	byText := map[string]models.SarQuestion{}
	for _, q := range questionsOf(t, f, "") {
		byText[q.Text] = q
	}
	require.Len(t, byText, 1)

	mixed := byText["Implication ?"]
	require.Equal(t, []string{pathImplPP1}, mixed.Paths)
	require.Empty(t, mixed.Options, "an option with a refused value is not kept with the rest")

	require.NotContains(t, byText, "Nom de l'autre personne ?")

	var res taskResult
	require.NoError(t, json.Unmarshal(f.Repo.Task(t, "a", tgtPP1).Output, &res))
	var rejected []string
	for _, r := range res.Rejected {
		rejected = append(rejected, string(r.Path)+"|"+r.Code)
	}
	require.ElementsMatch(t, []string{
		pathNomPP2 + "|" + core.CodeOutOfScope, // question path (mixed)
		unresolved + "|" + core.CodeOutOfScope, // question path (mixed): known container, outside the part
		pathNomPP2 + "|" + core.CodeOutOfScope, // option fill (mixed)
		pathNomPP2 + "|" + core.CodeOutOfScope, // question path (other)
	}, rejected)
}

// A planned compute task runs without the runner, after its dependencies,
// and later tasks see the computed values; the end-of-job compute still runs (idempotent: it
// recomputes what later tasks changed).
func TestRunJob_ComputeTaskRunsWithoutRunner(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)

	computes := 0
	f.Format.ComputeFn = func(*core.Document) core.ComputeResult {
		computes++
		return core.ComputeResult{Fills: []core.Fill{{Path: pathMontantTotal, Value: "100"}}}
	}
	var planSawComputed []bool
	f.Format.OnPlan = func(st core.PlanState) {
		_, ok := st.Doc.Values[pathMontantTotal]
		planSawComputed = append(planSawComputed, ok)
	}
	compute := core.TaskSpec{Kind: core.TaskKindCompute, DependsOnKinds: []core.TaskKind{"fill"}}
	f.Format.Waves = [][]core.TaskSpec{
		{Spec("fill", tgtPP1)},
		{compute},
		{Spec("judgment", tgtPP2, core.TaskKindCompute)},
	}
	f.Runner.On("fill", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "DUPONT"))})
	var judgmentSaw string
	f.Runner.On("judgment", tgtPP2, Step{Before: func() {
		v, _ := valueOf(t, f, pathMontantTotal)
		judgmentSaw = v.Value
	}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Equal(t, []string{key("fill", tgtPP1), key("judgment", tgtPP2)}, f.Runner.Calls,
		"the compute task never goes through the runner")
	require.Equal(t, "100", judgmentSaw, "judgment runs after the computed values were written")
	require.Equal(t, 2, computes, "the compute task, then the end-of-job compute")
	v, ok := valueOf(t, f, pathMontantTotal)
	require.True(t, ok)
	require.Equal(t, core.OriginComputed, v.Origin)
	ct := f.Repo.Task(t, core.TaskKindCompute, "")
	require.Equal(t, models.SarJobStatusDone, ct.Status)
	var res taskResult
	require.NoError(t, json.Unmarshal(ct.Output, &res))
	require.Equal(t, []core.Path{pathMontantTotal}, res.Applied)
	require.Equal(t, models.SarJobStatusDone, jobOf(t, f).Status)
	require.Contains(t, planSawComputed, true, "Plan sees the computed values")
}

// A compute task already done is not run again on resume (only the end-of-job
// compute runs, once more).
func TestResume_ComputeTaskNotRerun(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	computes := 0
	f.Format.ComputeFn = func(*core.Document) core.ComputeResult {
		computes++
		return core.ComputeResult{Fills: []core.Fill{{Path: pathMontantTotal, Value: "100"}}}
	}
	f.Format.Waves = [][]core.TaskSpec{
		{Spec("fill", tgtPP1)},
		{{Kind: core.TaskKindCompute, DependsOnKinds: []core.TaskKind{"fill"}}},
		{Spec("judgment", tgtPP2, core.TaskKindCompute)},
	}
	f.Runner.On("judgment", tgtPP2, Step{Err: errProvider}, Step{})
	require.Error(t, o.RunJob(ctx, f.JobId))
	require.NoError(t, o.RunJob(ctx, f.JobId))
	require.Equal(t, 2, computes, "the compute task once, the end-of-job compute once")
}

// A review job refuses non-review specs.
func TestRunJob_ReviewJobRefusesNonReviewSpecs(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	f.Repo.jobs[f.JobId].Kind = models.SarJobKindReview
	f.Format.ComputeFn = func(*core.Document) core.ComputeResult {
		return core.ComputeResult{Fills: []core.Fill{{Path: pathMontantTotal, Value: "100"}}}
	}
	f.Format.Waves = [][]core.TaskSpec{{Spec("fill", tgtPP1), Spec(core.TaskKindReview, tgtPP1)}}
	f.Runner.On("fill", tgtPP1, Step{Out: outputWith(Fill(pathNomPP1, "INTRUS"))})

	require.NoError(t, o.RunJob(context.Background(), f.JobId))

	require.Equal(t, []string{key(core.TaskKindReview, tgtPP1)}, f.Runner.Calls)
	require.Equal(t, 0, f.Repo.UpdateCalls)
	require.Equal(t, models.SarJobStatusDone, jobOf(t, f).Status)
}

// A panic after a successful claim still reports the task as claimed.
func TestRunTask_PanicAfterClaimReportsClaimed(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	spec := Spec("a", tgtPP1)
	task := taskFromSpec(f.JobId, spec, nil)
	require.NoError(t, f.Repo.CreateSarGenerationTasks(context.Background(), nil, []models.SarGenerationTask{task}))
	f.Runner.On("a", tgtPP1, Step{Before: func() { panic("boom") }})
	run := &jobRun{o: o, job: *f.Repo.jobs[f.JobId], declId: f.DeclId, orgId: f.OrgId, format: f.Format}

	claimed, err := run.runTask(context.Background(), readyTask{task: task, spec: spec})
	require.Error(t, err)
	require.True(t, claimed)
}

// finish() runs the inline compute under the declaration lock; a job
// failed meanwhile (stale) gets no compute write and no version bump.
func TestRunJob_FinishWritesNothingWhenJobNotRunning(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	f.Format.ComputeFn = func(*core.Document) core.ComputeResult {
		return core.ComputeResult{Fills: []core.Fill{{Path: pathMontantTotal, Value: "100"}}}
	}
	f.Format.Waves = [][]core.TaskSpec{{Spec("fill", tgtPP1)}}
	f.Runner.On("fill", tgtPP1, Step{})
	// The job is failed (stale) between the last task and the end of the job:
	// at the second plan, when nothing is left to launch.
	plans := 0
	f.Format.OnPlan = func(core.PlanState) {
		plans++
		if plans == 2 {
			ok, err := f.Repo.SetSarGenerationJobStatus(ctx, nil, f.JobId, models.SarJobStatusFailed, "stale")
			require.NoError(t, err)
			require.True(t, ok)
		}
	}
	versionBefore := f.Repo.decl.Version

	_ = o.RunJob(ctx, f.JobId)

	_, ok := valueOf(t, f, pathMontantTotal)
	require.False(t, ok, "no computed value written for a job that is not running")
	require.Equal(t, versionBefore, f.Repo.decl.Version, "no version bump")
	require.Equal(t, models.SarJobStatusFailed, jobOf(t, f).Status)
}

type fakeMappings struct{ mappings []models.SarTableMapping }

func (f fakeMappings) ListSarTableMappings(context.Context, repositories.Executor, uuid.UUID) ([]models.SarTableMapping, error) {
	return f.mappings, nil
}

func TestRunJob_PlacementIsFollowedByTheMappedValues(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	o.mappings = fakeMappings{}
	f.Repo.dataModel = models.DataModel{Tables: map[string]models.Table{"persons": {
		Name: "persons", SemanticType: models.SemanticTypePerson,
		Fields: map[string]models.Field{
			"first": {Name: "first", DataType: models.String, SemanticType: models.FieldSemanticTypeFirstName},
			"email": {Name: "email", DataType: models.String, SemanticType: models.FieldSemanticTypeEmail},
		},
	}}}
	f.Format.Waves = [][]core.TaskSpec{{Spec("place", "")}}
	f.Format.StructuredFn = structuredAdding(core.ObjectRef{Table: "persons", ObjectID: "p1"})
	f.Runner.On("place", "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"x":1}`)}})
	f.Repo.selection = []models.SarSelectedObject{{TableName: "persons", ObjectId: "p1", Snapshot: map[string]any{"first": "Jeanne"}}}

	require.NoError(t, o.RunJob(ctx, f.JobId))

	doc := f.Repo.Doc(t)
	pp := doc.ItemKeys("personnes.pp")
	require.Len(t, pp, 1)
	item := "personnes.pp[" + pp[0] + "]"

	assert.NotContains(t, doc.Values, core.Path(item+".coordonnees.courriel"), "the object holds no email")

	keys := doc.ItemKeys(core.Path(item + ".etatCivil.prenom"))
	require.Len(t, keys, 1)
	first := doc.Values[core.Path(item+".etatCivil.prenom["+keys[0]+"]")]
	assert.Equal(t, "Jeanne", first.Value)
	assert.Equal(t, core.OriginMapping, first.Origin)
	assert.False(t, first.Reviewed, "a mapped value still has to be reviewed")
	require.Len(t, first.Sources, 1)
	assert.Equal(t, "first", first.Sources[0].Field)
}

func TestRunJob_NarrativeDraft(t *testing.T) {
	ctx := context.Background()
	writeAnalyse := func(_ core.TaskKind, d *core.Document, raw json.RawMessage) error {
		n, _ := core.NarrativeOf(raw)
		d.Values[core.Path("analyse")] = core.Value{Value: n, Origin: core.OriginLLM}
		return nil
	}
	t.Run("stored on declaration", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = func(core.TaskKind, *core.Document, json.RawMessage) error { return nil }
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"  Un récit.  "}`)}})

		require.NoError(t, o.RunJob(ctx, f.JobId))

		assert.Equal(t, "Un récit.", f.Repo.decl.NarrativeDraft)
		require.NotNil(t, f.Repo.decl.NarrativeDraftedAt)
		assert.Equal(t, "Un récit.", f.Repo.decl.AnalystText())
		assert.Empty(t, f.Repo.decl.Analysis)
	})
	t.Run("refused narrative not stored", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = func(core.TaskKind, *core.Document, json.RawMessage) error { return errors.New("too long") }
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Un récit."}`)}})

		require.Error(t, o.RunJob(ctx, f.JobId))

		assert.Empty(t, f.Repo.decl.NarrativeDraft)
		assert.Nil(t, f.Repo.decl.NarrativeDraftedAt)
	})
	t.Run("preserves existing structured actions", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Repo.decl.StructuredContext = &models.SarStructuredContext{
			Analysis: models.SarStructuredContextSection{Origin: string(core.OriginManual)},
			Actions:  models.SarStructuredContextSection{Text: "Account frozen.", Origin: string(core.OriginManual), Reviewed: true},
		}
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Drafted analysis."}`)}})

		require.NoError(t, o.RunJob(ctx, f.JobId))

		v, ok := valueOf(t, f, "analyse")
		require.True(t, ok)
		assert.Equal(t, "Drafted analysis.\n\nAccount frozen.", v.Value)
		assert.Equal(t, "Drafted analysis.", f.Repo.decl.NarrativeDraft)
	})
	t.Run("rejects narrative whose composition with actions exceeds format limit", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Repo.decl.StructuredContext = &models.SarStructuredContext{
			Analysis: models.SarStructuredContextSection{Origin: string(core.OriginManual)},
			Actions:  models.SarStructuredContextSection{Text: strings.Repeat("b", 4000), Origin: string(core.OriginManual), Reviewed: true},
		}
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"` + strings.Repeat("a", 19500) + `"}`)}})

		require.Error(t, o.RunJob(ctx, f.JobId))
		assert.Empty(t, f.Repo.decl.NarrativeDraft)
	})
	t.Run("fills analyst leaf after prior manual clear", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		// Simulate analyst saving text then clearing it before generation (manual tombstone).
		seedDocument(t, f, func(d *core.Document) {
			d.Values[core.Path("analyse")] = core.Value{Value: "", Origin: core.OriginManual}
		})
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Drafted after clear."}`)}})

		require.NoError(t, o.RunJob(ctx, f.JobId))
		assert.Equal(t, "Drafted after clear.", f.Repo.decl.NarrativeDraft)
	})
	t.Run("stored as the Analysis section, to review", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Repo.decl.StructuredContext = &models.SarStructuredContext{
			Analysis: models.SarStructuredContextSection{Text: "Old draft.", Origin: string(core.OriginLLM), Reviewed: true},
			Actions:  models.SarStructuredContextSection{Text: "Account frozen.", Origin: string(core.OriginManual), Reviewed: true},
		}
		// The analyst leaf holds the composed text, manual because of Actions.
		seedDocument(t, f, func(d *core.Document) {
			d.Values[core.Path("analyse")] = core.Value{Value: "Old draft.\n\nAccount frozen.", Origin: core.OriginManual, Reviewed: true}
		})
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"New draft."}`)}})

		require.NoError(t, o.RunJob(ctx, f.JobId))

		sc := f.Repo.decl.StructuredContext
		require.NotNil(t, sc)
		assert.Equal(t, "New draft.", sc.Analysis.Text)
		require.NotNil(t, sc.Analysis.DraftText)
		assert.Equal(t, "New draft.", *sc.Analysis.DraftText)
		assert.Equal(t, string(core.OriginLLM), sc.Analysis.Origin)
		assert.False(t, sc.Analysis.Reviewed, "a drafted analysis is to review")
		assert.Equal(t, f.Repo.decl.NarrativeDraftedAt, sc.Analysis.UpdatedAt)
		assert.Equal(t, "Account frozen.", sc.Actions.Text)
		v, ok := valueOf(t, f, "analyse")
		require.True(t, ok)
		assert.Equal(t, "New draft.\n\nAccount frozen.", v.Value)
		assert.Equal(t, "New draft.\n\nAccount frozen.", f.Repo.decl.AnalystText())
	})
	t.Run("a human analysis in the structured context is never replaced", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Repo.decl.StructuredContext = &models.SarStructuredContext{
			Analysis: models.SarStructuredContextSection{Text: "Analyst text", Origin: string(core.OriginManual), Reviewed: true},
		}
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Overwrite attempt."}`)}})

		require.ErrorIs(t, o.RunJob(ctx, f.JobId), ErrAnalysisHumanWritten)
		assert.Equal(t, "Analyst text", f.Repo.decl.StructuredContext.Analysis.Text)
		assert.Empty(t, f.Repo.decl.NarrativeDraft)
	})
	t.Run("an analysis job asks no backend question", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		f.Repo.jobs[f.JobId].Kind = models.SarJobKindAnalysis
		seedDocument(t, f, nil)
		f.Format.DocQuestionsFn = lpsDraft
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Un récit."}`)}})

		require.NoError(t, o.RunJob(ctx, f.JobId))

		assert.Equal(t, models.SarJobStatusDone, f.Repo.jobs[f.JobId].Status)
		assert.Empty(t, questionsOf(t, f, ""))
		assert.Equal(t, "Un récit.", f.Repo.decl.StructuredContext.Analysis.Text)
	})
	t.Run("nonempty manual analysis rejects narrative without completing task", func(t *testing.T) {
		o, f := newTestOrchestrator(t)
		seedDocument(t, f, func(d *core.Document) {
			d.Values[core.Path("analyse")] = core.Value{Value: "Analyst text", Origin: core.OriginManual}
		})
		f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindNarrative, "")}}
		f.Format.StructuredFn = writeAnalyse
		f.Runner.On(core.TaskKindNarrative, "", Step{Out: core.TaskOutput{Structured: json.RawMessage(`{"narrative":"Overwrite attempt."}`)}})

		require.Error(t, o.RunJob(ctx, f.JobId))
		assert.Empty(t, f.Repo.decl.NarrativeDraft)
		for _, task := range f.Repo.tasks {
			assert.NotEqual(t, models.SarJobStatusDone, task.Status)
		}
	})
}
