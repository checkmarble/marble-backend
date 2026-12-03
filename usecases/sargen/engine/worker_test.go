package engine

import (
	"context"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// workerJob builds the River job pointing to the fixture job at a given attempt.
func workerJob(f *fakes, attempt int) *river.Job[models.SarGenerationArgs] {
	return &river.Job[models.SarGenerationArgs]{
		JobRow: &rivertype.JobRow{Attempt: attempt, MaxAttempts: models.SarGenerationMaxAttempts},
		Args:   models.SarGenerationArgs{JobId: f.JobId, DeclarationId: f.DeclId},
	}
}

// workerRunnerStub is a JobRunner returning a fixed error.
type workerRunnerStub struct{ err error }

func (s workerRunnerStub) RunJob(context.Context, uuid.UUID) error { return s.err }

func TestWorker_LastAttemptMarksJobFailed(t *testing.T) {
	ctx := context.Background()
	_, f := newTestOrchestrator(t)
	w := NewWorker(workerRunnerStub{err: errProvider}, f.Repo, fakeExecFactory{}, time.Minute)

	// Not the last attempt: River retries, the job is left as it was.
	require.Error(t, w.Work(ctx, workerJob(f, 1)))
	require.Equal(t, models.SarJobStatusPending, jobOf(t, f).Status)

	// Last attempt: the job is failed before the error is returned.
	require.Error(t, w.Work(ctx, workerJob(f, models.SarGenerationMaxAttempts)))
	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	require.NotEmpty(t, j.Error)
}

// Tasks running elsewhere: no failure, the worker snoozes.
func TestWorker_TasksRunningElsewhereSnoozes(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Runner.On("a", tgtPP1, Step{Err: errProvider})
	require.Error(t, o.RunJob(context.Background(), f.JobId))
	f.Repo.SetTask(t, "a", tgtPP1, func(x *models.SarGenerationTask) {
		x.Status = models.SarJobStatusRunning
		started := f.Now()
		x.StartedAt = &started
	})

	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)
	err := w.Work(context.Background(), workerJob(f, models.SarGenerationMaxAttempts))
	var snooze *river.JobSnoozeError
	require.True(t, errors.As(err, &snooze), "got %v", err)
	require.Equal(t, RunningElsewhereSnooze, snooze.Duration)
	require.Equal(t, models.SarJobStatusRunning, jobOf(t, f).Status)
}

func TestWorker_MissingPromptCancelsRiverJob(t *testing.T) {
	o, f := newTestOrchestrator(t)
	a := Spec("a", tgtPP1)
	f.Format.Waves = [][]core.TaskSpec{{a}}
	f.Prompts.Missing["prompts/a.md"] = true

	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)
	err := w.Work(context.Background(), workerJob(f, 1))
	var cancel *river.JobCancelError
	require.True(t, errors.As(err, &cancel), "got %v", err)
	require.Equal(t, models.SarJobStatusFailed, jobOf(t, f).Status)
}

// The worker stores the River attempt on the job.
func TestWorker_StoresRiverAttempt(t *testing.T) {
	_, f := newTestOrchestrator(t)
	w := NewWorker(workerRunnerStub{}, f.Repo, fakeExecFactory{}, 0)
	require.NoError(t, w.Work(context.Background(), workerJob(f, 3)))
	require.Equal(t, 3, jobOf(t, f).Attempt)
}

// Shutdown snoozes without consuming an attempt; a vanished job cancels.
func TestWorker_ShutdownSnoozesAndGoneJobCancels(t *testing.T) {
	o, f := newTestOrchestrator(t)
	w := NewWorker(workerRunnerStub{err: errProvider}, f.Repo, fakeExecFactory{}, 0)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := w.Work(ctx, workerJob(f, models.SarGenerationMaxAttempts))
	var snooze *river.JobSnoozeError
	require.True(t, errors.As(err, &snooze), "got %v", err)
	require.Zero(t, snooze.Duration)
	require.NotEqual(t, models.SarJobStatusFailed, jobOf(t, f).Status, "no attempt consumed, job not failed")

	// A timeout (deadline) is a failure, not a shutdown.
	dctx, dcancel := context.WithTimeout(context.Background(), 0)
	defer dcancel()
	err = w.Work(dctx, workerJob(f, 1))
	require.False(t, errors.As(err, &snooze))
	require.Error(t, err)

	real := NewWorker(o, f.Repo, fakeExecFactory{}, 0)
	job := workerJob(f, 1)
	job.Args.JobId = uuid.New()
	err = real.Work(context.Background(), job)
	var cancelErr *river.JobCancelError
	require.True(t, errors.As(err, &cancelErr), "got %v", err)
}
