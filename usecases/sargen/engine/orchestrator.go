// Package engine runs persisted SAR generation jobs: it plans tasks with the
// format, runs them through a TaskRunner and applies their output to the
// declaration, resumably.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

const (
	DefaultParallelism = 3
	// DefaultTimeout is the default SAR_GENERATION_TIMEOUT.
	DefaultTimeout = 30 * time.Minute
	// RateLimitSnooze is how long the worker snoozes on models.LLMRateLimitedError.
	RateLimitSnooze = 30 * time.Second
)

// The task cap of a job is maxTasksBase + maxTasksPerObject per selected
// object, never above maxTasksCeiling: a safety net against a Format that
// keeps planning, so the job fails instead of calling the LLM without end. The
// ceiling is absolute because each task is LLM calls, however large the
// selection. A normal plan stays far below it (TRACFIN: about 3 tasks per
// selected object, a few fixed steps, a review).
const (
	maxTasksBase      = 100
	maxTasksPerObject = 10
	maxTasksCeiling   = 300
)

func maxTasks(selected int) int {
	return min(maxTasksBase+maxTasksPerObject*selected, maxTasksCeiling)
}

// finalWriteTimeout bounds the writes made after the job context is done
// (task failure, final job status): they must survive a cancelled context.
const finalWriteTimeout = 10 * time.Second

var (
	// ErrPromptMissing: a prompt file is missing; the job is marked failed and
	// retrying is pointless (the worker cancels the River job).
	ErrPromptMissing = errors.New("missing prompt")
	// ErrTooManyTasks: the plan went past the task cap of the job (a Format
	// that keeps planning); the job is marked failed and retrying is pointless
	// (the worker cancels the River job).
	ErrTooManyTasks = errors.New("too many generation tasks")
	// ErrJobGone: the job or its declaration no longer exists; retrying is
	// pointless (the worker cancels the River job).
	ErrJobGone = errors.New("generation or declaration not found")
	// ErrJobNotRunning: the job was failed or finished while a task was
	// running; its output was discarded, the task released and this run must
	// stop (the worker cancels the River job; a resume starts a new run).
	ErrJobNotRunning = errors.New("generation stopped")
)

// detached returns a context that survives the cancellation of ctx.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), finalWriteTimeout)
}

// TaskRunner runs one task (the LLM agent loop; a fake in tests). The
// returned error is technical (provider down, timeout, network): the task is
// marked failed and River retries the job. It must wrap
// models.LLMRateLimitedError on a rate limit.
type TaskRunner interface {
	Run(ctx context.Context, tc core.ToolContext, task models.SarGenerationTask, spec core.TaskSpec) (core.TaskOutput, error)
}

// PromptSource tells whether a prompt file exists in the prompts FS.
type PromptSource interface {
	Exists(path string) bool
}

// DeclarationRepository is the subset of the declaration repository used here.
type DeclarationRepository interface {
	GetSarDeclaration(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarDeclaration, error)
	// GetSarDeclarationForUpdate locks the row (FOR UPDATE) until commit.
	GetSarDeclarationForUpdate(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarDeclaration, error)
	// UpdateSarDeclarationDocument returns the new version, or models.ErrSarVersionConflict.
	UpdateSarDeclarationDocument(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		expectedVersion int, document []byte, analysis, extraInfo string) (int, error)
}

type SelectionRepository interface {
	ListSarSelection(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) ([]models.SarSelectedObject, error)
}

// GenerationRepository is the subset of the jobs/tasks/questions repository.
// Claim returns the attempt number the caller owns; Complete and Fail only
// succeed (true) for a task still running with that attempt, otherwise the
// caller was superseded and must discard its result without applying it.
type GenerationRepository interface {
	GetSarGenerationJob(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarGenerationJob, error)
	// SetSarGenerationJobStatus is a guarded transition (pending|running ->
	// running|done|failed); false means the job was already finished.
	SetSarGenerationJobStatus(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		status models.SarJobStatus, errMsg string) (bool, error)
	TouchSarGenerationJob(ctx context.Context, exec repositories.Executor, id uuid.UUID) error
	CreateSarGenerationTasks(ctx context.Context, exec repositories.Executor, tasks []models.SarGenerationTask) error
	ListSarGenerationTasks(ctx context.Context, exec repositories.Executor, jobId uuid.UUID) ([]models.SarGenerationTask, error)
	// DeleteSarGenerationUnfinishedTasks deletes the given not-done tasks of the job
	// (one atomic statement, scoped to the job; done tasks are never deleted).
	DeleteSarGenerationUnfinishedTasks(ctx context.Context, exec repositories.Executor, jobId uuid.UUID, taskIds []uuid.UUID) error
	ClaimSarGenerationTask(ctx context.Context, exec repositories.Executor, id uuid.UUID) (attempt int, ok bool, err error)
	CompleteSarGenerationTask(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		attempt int, wrote bool, output []byte, traceFile string) (bool, error)
	FailSarGenerationTask(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		attempt int, errMsg string, traceFile string) (bool, error)
	CreateSarQuestions(ctx context.Context, exec repositories.Executor, qs []models.SarQuestion) error
	ListSarQuestions(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID, status models.SarQuestionStatus) ([]models.SarQuestion, error)
	CloseSarQuestions(ctx context.Context, exec repositories.Executor, ids []uuid.UUID, status models.SarQuestionStatus, closedBy *uuid.UUID) error
}

type DataModelReader interface {
	GetDataModel(ctx context.Context, organizationID uuid.UUID, options models.DataModelReadOptions,
		useCache bool) (models.DataModel, error)
}

// Deps groups the collaborators of an Orchestrator.
type Deps struct {
	ExecutorFactory    executor_factory.ExecutorFactory
	TransactionFactory executor_factory.TransactionFactory
	Declarations       DeclarationRepository
	Selection          SelectionRepository
	Generation         GenerationRepository
	DataModels         DataModelReader
	Runner             TaskRunner
	Prompts            PromptSource
	// Traces stores the trace of each task run; nil when
	// SAR_GENERATION_TRACE_BUCKET_URL is not set: no trace is kept.
	Traces TraceStore
	// FormatGetter resolves a format key; defaults to formats.Get in the
	// constructor wiring (usecases_with_creds.go), injected in tests.
	FormatGetter func(core.FormatKey) (core.Format, bool)
	// Parallelism is SAR_GENERATION_PARALLELISM (<=0 -> DefaultParallelism).
	Parallelism int
}

// Orchestrator runs generation jobs. All reads use the declaration's
// organization: the worker context carries no user credentials.
type Orchestrator struct {
	executorFactory    executor_factory.ExecutorFactory
	transactionFactory executor_factory.TransactionFactory
	declarations       DeclarationRepository
	selection          SelectionRepository
	generation         GenerationRepository
	dataModels         DataModelReader
	runner             TaskRunner
	prompts            PromptSource
	traces             TraceStore
	formatGetter       func(core.FormatKey) (core.Format, bool)
	parallelism        int
}

func NewOrchestrator(d Deps) *Orchestrator {
	o := &Orchestrator{
		executorFactory:    d.ExecutorFactory,
		transactionFactory: d.TransactionFactory,
		declarations:       d.Declarations,
		selection:          d.Selection,
		generation:         d.Generation,
		dataModels:         d.DataModels,
		runner:             d.Runner,
		prompts:            d.Prompts,
		traces:             d.Traces,
		formatGetter:       d.FormatGetter,
		parallelism:        d.Parallelism,
	}
	if o.parallelism <= 0 {
		o.parallelism = DefaultParallelism
	}
	return o
}

// RunJob runs a job to the end, or resumes it where it stopped. The River
// worker calls it when the job is enqueued, on a retry and on a resume; the
// done tasks are kept, so a resumed job only runs what is left.
//
// The job is set running, then each round of the loop:
//  1. asks the format what to run now (Format.Plan, from the document and the
//     done tasks). A planned task already in the job (same input_hash) is not
//     created again; a not-done task that is no longer planned is deleted.
//  2. runs the tasks whose dependencies are done, at most Parallelism at a
//     time. Each one is claimed, run (the LLM, or Compute for a compute task)
//     and applied in one transaction (applyOutput, applyCompute), then the job
//     is touched (the heartbeat that tells a live job from a stale one).
//  3. when nothing is left to run, sets the job done. A generation job whose
//     plan had no compute task runs Compute once first.
//
// What a task may write: LLM values only within its part of the document,
// never over a manual value, never marked reviewed; its questions without
// duplicates. A review task writes nothing: it replaces the open review
// findings. A review job only runs review tasks.
//
// When it stops early:
//   - a task error (LLM, network, database) fails that task; the other running
//     tasks finish, then RunJob returns the error and River retries the job (a
//     rate limit stays detectable with errors.Is);
//   - a missing prompt ("missing prompt: <path>") or a plan past maxTasks fails
//     the job: retrying would not fix it;
//   - an attempt superseded meanwhile (Complete or Fail report false) applies
//     nothing.
func (o *Orchestrator) RunJob(ctx context.Context, jobId uuid.UUID) error {
	exec := o.executorFactory.NewExecutor()
	job, err := o.generation.GetSarGenerationJob(ctx, exec, jobId)
	if err != nil {
		return markGone(errors.Wrap(err, "cannot read generation job"))
	}
	if job.Status == models.SarJobStatusDone || job.Status == models.SarJobStatusFailed {
		return nil
	}
	ok, err := o.generation.SetSarGenerationJobStatus(ctx, exec, jobId, models.SarJobStatusRunning, "")
	if err != nil {
		return errors.Wrap(err, "cannot mark job running")
	}
	if !ok {
		return nil // finished in the meantime
	}
	decl, err := o.declarations.GetSarDeclaration(ctx, exec, job.DeclarationId)
	if err != nil {
		return markGone(errors.Wrap(err, "cannot read declaration"))
	}
	key, err := core.ParseFormatKey(decl.FormatKey)
	if err != nil {
		return err
	}
	format, ok := o.formatGetter(key)
	if !ok {
		return errors.Newf("format %s not found", decl.FormatKey)
	}
	selection, err := o.selection.ListSarSelection(ctx, exec, decl.Id)
	if err != nil {
		return errors.Wrap(err, "cannot read selection")
	}
	// The declaration's organization, never one from user credentials.
	dataModel, err := o.dataModels.GetDataModel(ctx, decl.OrganizationId, models.DataModelReadOptions{}, true)
	if err != nil {
		return errors.Wrap(err, "cannot read data model")
	}
	run := &jobRun{
		o: o, job: job, declId: decl.Id, orgId: decl.OrganizationId, format: format,
		selection: selection, dataModel: dataModel,
	}
	return run.loop(ctx)
}

func markGone(err error) error {
	if errors.Is(err, models.NotFoundError) {
		return errors.Mark(err, ErrJobGone)
	}
	return err
}

// jobRun is the state of one RunJob call.
type jobRun struct {
	o         *Orchestrator
	job       models.SarGenerationJob
	declId    uuid.UUID
	orgId     uuid.UUID
	format    core.Format
	selection []models.SarSelectedObject
	dataModel models.DataModel
	// applyMu serializes the document writes of the parallel tasks of this
	// run; the FOR UPDATE lock serializes them with the other writers.
	applyMu sync.Mutex
}

func (r *jobRun) loop(ctx context.Context) error {
	o := r.o
	exec := o.executorFactory.NewExecutor()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		tasks, err := o.generation.ListSarGenerationTasks(ctx, exec, r.job.Id)
		if err != nil {
			return errors.Wrap(err, "cannot list tasks")
		}
		decl, err := o.declarations.GetSarDeclaration(ctx, exec, r.declId)
		if err != nil {
			return errors.Wrap(err, "cannot read declaration")
		}
		doc, err := decodeDocument(decl.Document)
		if err != nil {
			return err
		}
		var done []models.SarGenerationTask
		for _, t := range tasks {
			if t.Status == models.SarJobStatusDone {
				done = append(done, t)
			}
		}
		specs := r.format.Plan(core.PlanState{
			JobKind: r.job.Kind, Declaration: decl, Doc: doc,
			Selection: r.selection, Done: done, Issues: r.format.Validate(doc),
		})

		if r.job.Kind == models.SarJobKindReview {
			specs = r.reviewSpecsOnly(ctx, specs)
		}

		// A not-done task whose spec is no longer planned (its input changed since,
		// e.g. the analysis was edited between a failure and the resume) must never
		// run: it would apply a stale output next to the current one.
		planned := make(map[string]bool, len(specs))
		built := make([]models.SarGenerationTask, len(specs)) // one task per spec, hashed once
		for i, s := range specs {
			built[i] = taskFromSpec(r.job.Id, s, r.selection)
			planned[built[i].InputHash] = true
		}
		var stale []uuid.UUID
		kept := tasks[:0:0]
		for _, t := range tasks {
			if t.Status != models.SarJobStatusDone && !planned[t.InputHash] {
				stale = append(stale, t.Id)
				continue
			}
			kept = append(kept, t)
		}
		if len(stale) > 0 {
			if err := o.generation.DeleteSarGenerationUnfinishedTasks(ctx, exec, r.job.Id, stale); err != nil {
				return errors.Wrap(err, "cannot delete stale tasks")
			}
			utils.LoggerFromContext(ctx).InfoContext(ctx, "sar generation: stale tasks deleted",
				"job_id", r.job.Id, "count", len(stale))
			tasks = kept
		}

		// Create the planned tasks that do not exist yet (by input_hash).
		known := map[string]bool{}
		for _, t := range tasks {
			known[t.InputHash] = true
		}
		var fresh []models.SarGenerationTask
		for i, s := range specs {
			t := built[i]
			if known[t.InputHash] {
				continue
			}
			if err := r.checkPrompt(ctx, s); err != nil {
				return err
			}
			known[t.InputHash] = true
			fresh = append(fresh, t)
		}
		if limit := maxTasks(len(r.selection)); len(tasks)+len(fresh) > limit {
			return r.failJob(ctx, fmt.Sprintf("too many generation tasks (%d > %d)", len(tasks)+len(fresh), limit),
				ErrTooManyTasks)
		}
		if len(fresh) > 0 {
			if err := o.generation.CreateSarGenerationTasks(ctx, exec, fresh); err != nil {
				return errors.Wrap(err, "cannot create tasks")
			}
			// Work on the stored rows.
			if tasks, err = o.generation.ListSarGenerationTasks(ctx, exec, r.job.Id); err != nil {
				return errors.Wrap(err, "cannot list tasks")
			}
		}

		ready, pending, err := r.readyTasks(tasks)
		if err != nil {
			return err
		}
		// Resumed tasks too: a prompt may have disappeared since the plan.
		for _, rt := range ready {
			if err := r.checkPrompt(ctx, rt.spec); err != nil {
				return err
			}
		}
		if len(ready) == 0 {
			if pending > 0 {
				return errors.New("tasks cannot start (dependencies not finished)")
			}
			// Nothing left to launch.
			if len(fresh) > 0 {
				continue
			}
			return r.finish(ctx, slices.ContainsFunc(tasks, func(t models.SarGenerationTask) bool {
				return core.TaskKind(t.Kind) == core.TaskKindCompute
			}))
		}

		progress, err := r.runWave(ctx, ready)
		if err != nil {
			return err
		}
		if !progress {
			// Unreachable with one run per job: ready tasks are not done.
			return errors.New("no generation task could be claimed")
		}
	}
}

// reviewSpecsOnly drops, with a warning, the non-review specs planned for a
// review job: a review never writes the document.
func (r *jobRun) reviewSpecsOnly(ctx context.Context, specs []core.TaskSpec) []core.TaskSpec {
	kept := specs[:0:0]
	for _, s := range specs {
		if s.Kind != core.TaskKindReview {
			utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: non-review task refused in a review job",
				"job_id", r.job.Id, "kind", s.Kind, "target", string(s.TargetPath))
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

// checkPrompt fails the job when the prompt of a spec does not exist.
func (r *jobRun) checkPrompt(ctx context.Context, s core.TaskSpec) error {
	if s.PromptPath == "" || r.o.prompts.Exists(s.PromptPath) {
		return nil
	}
	return r.failJob(ctx, "missing prompt: "+s.PromptPath, ErrPromptMissing)
}

// failJob marks the job failed with msg and returns msg marked with marker:
// a failure retrying cannot fix.
func (r *jobRun) failJob(ctx context.Context, msg string, marker error) error {
	dctx, cancel := detached(ctx)
	defer cancel()
	if _, err := r.o.generation.SetSarGenerationJobStatus(dctx, r.o.executorFactory.NewExecutor(),
		r.job.Id, models.SarJobStatusFailed, msg); err != nil {
		return errors.Wrap(err, "cannot fail job")
	}
	return errors.Mark(errors.New(msg), marker)
}

// readyTasks returns the not-done tasks whose dependencies (their spec's
// DependsOnKinds, among the tasks of the job) are done, and how many not-done
// tasks are blocked.
func (r *jobRun) readyTasks(tasks []models.SarGenerationTask) (ready []readyTask, blocked int, err error) {
	notDone := map[core.TaskKind]bool{}
	for _, t := range tasks {
		if t.Status != models.SarJobStatusDone {
			notDone[core.TaskKind(t.Kind)] = true
		}
	}
	for _, t := range tasks {
		if t.Status == models.SarJobStatusDone {
			continue
		}
		var in taskInput
		if err := json.Unmarshal(t.Input, &in); err != nil {
			return nil, 0, errors.Wrapf(err, "invalid input of task %s", t.Id)
		}
		wait := false
		for _, k := range in.Spec.DependsOnKinds {
			if notDone[k] {
				wait = true
				break
			}
		}
		if wait {
			blocked++
			continue
		}
		ready = append(ready, readyTask{task: t, spec: in.Spec})
	}
	return ready, blocked, nil
}

type readyTask struct {
	task models.SarGenerationTask
	spec core.TaskSpec
}

// runWave runs the ready tasks (bounded parallelism). It returns whether any
// task was claimed; the first technical error (rate limit preferred) is
// returned once every in-flight task has finished.
func (r *jobRun) runWave(ctx context.Context, ready []readyTask) (bool, error) {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		claimed  bool
		firstErr error
		rateErr  error
		sem      = make(chan struct{}, r.o.parallelism)
		failed   bool
	)
	for _, rt := range ready {
		mu.Lock()
		stop := failed
		mu.Unlock()
		if stop {
			break // do not start new tasks after a failure
		}
		sem <- struct{}{}
		mu.Lock()
		stop = failed
		mu.Unlock()
		if stop { // a task failed while waiting for a slot
			<-sem
			break
		}
		wg.Add(1)
		go func(rt readyTask) {
			defer wg.Done()
			defer func() { <-sem }()
			ok, err := r.runTask(ctx, rt)
			mu.Lock()
			defer mu.Unlock()
			claimed = claimed || ok
			if err != nil {
				failed = true
				if errors.Is(err, models.LLMRateLimitedError) && rateErr == nil {
					rateErr = err
				}
				if firstErr == nil {
					firstErr = err
				}
			}
		}(rt)
	}
	wg.Wait()
	if rateErr != nil {
		return claimed, rateErr
	}
	return claimed, firstErr
}

// runTask claims, runs and applies one task. claimed is false when the task
// is already done. A non-nil error is the technical error of the task, already
// recorded with FailSarGenerationTask.
func (r *jobRun) runTask(ctx context.Context, rt readyTask) (claimed bool, err error) {
	o := r.o
	exec := o.executorFactory.NewExecutor()
	attempt, ok, err := o.generation.ClaimSarGenerationTask(ctx, exec, rt.task.Id)
	if err != nil {
		return false, errors.Wrap(err, "cannot claim task")
	}
	if !ok {
		return false, nil
	}
	claimed = true
	fail := func(cause error, traceFile string) error {
		// Detached: on a timeout or shutdown ctx is done, and the task must
		// still end up failed (claimable) rather than stuck running.
		dctx, cancel := detached(ctx)
		defer cancel()
		if _, ferr := o.generation.FailSarGenerationTask(dctx, exec, rt.task.Id, attempt, cause.Error(), traceFile); ferr != nil {
			return errors.Wrap(cause, "cannot record task failure: "+ferr.Error())
		}
		return errors.Wrapf(cause, "task %s %s", rt.task.Kind, rt.task.TargetPath)
	}

	defer func() {
		if rec := recover(); rec != nil {
			err = fail(errors.Newf("panic in task: %v", rec), "")
		}
	}()

	var (
		out        core.TaskOutput
		traceFile  string
		superseded bool
	)
	apply := func(tx repositories.Transaction) error {
		var err error
		if rt.spec.Kind == core.TaskKindCompute {
			superseded, err = r.applyCompute(ctx, tx, rt, attempt)
		} else {
			superseded, err = r.applyOutput(ctx, tx, rt, attempt, out, traceFile)
		}
		return err
	}
	if rt.spec.Kind != core.TaskKindCompute {
		decl, err := o.declarations.GetSarDeclaration(ctx, exec, r.declId)
		if err != nil {
			return true, fail(err, "")
		}
		doc, err := decodeDocument(decl.Document)
		if err != nil {
			return true, fail(err, "")
		}
		tc := core.ToolContext{
			OrgId: r.orgId, DeclarationId: r.declId, TaskId: rt.task.Id, Format: r.format,
			Doc: doc.Clone(), Selection: r.selection, DataModel: r.dataModel,
		}
		task := rt.task
		task.Attempts = attempt
		var runErr error
		out, runErr = o.runner.Run(ctx, tc, task, rt.spec)
		traceFile = r.storeTrace(ctx, rt.task, attempt, out.Trace)
		if runErr != nil {
			return true, fail(runErr, traceFile)
		}
	}

	applyErr := func() error {
		r.applyMu.Lock()
		defer r.applyMu.Unlock()
		return o.transactionFactory.Transaction(ctx, apply)
	}()
	if applyErr != nil {
		return true, fail(applyErr, traceFile)
	}
	if superseded {
		return true, nil
	}
	// Heartbeat: a live job is told apart from a dead one by updated_at.
	// The output is applied: a failed heartbeat must not fail the task.
	if err := o.generation.TouchSarGenerationJob(ctx, exec, r.job.Id); err != nil {
		utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: heartbeat failed",
			"job_id", r.job.Id, "error", err.Error())
	}
	return true, nil
}

// stillRunning reads the job status inside the transaction, after the
// declaration row lock: nothing may be written for a job that is not running
// any more (failed by a writer for staleness, or finished).
func (r *jobRun) stillRunning(ctx context.Context, tx repositories.Transaction) (bool, error) {
	job, err := r.o.generation.GetSarGenerationJob(ctx, tx, r.job.Id)
	if err != nil {
		return false, errors.Wrap(err, "cannot read job")
	}
	return job.Status == models.SarJobStatusRunning, nil
}

// taskResult is the persisted output of a task.
type taskResult struct {
	Applied   []core.Path    `json:"applied"`
	Rejected  []rejectedView `json:"rejected"`
	Conflicts []conflictView `json:"conflicts"`
	Questions int            `json:"questions"`
	Findings  int            `json:"findings"`
}

// CodeUnresolvedPath marks a question path still holding a provisional key.
const CodeUnresolvedPath = "unresolved_path"

type rejectedView struct {
	Path    core.Path `json:"path"`
	Code    string    `json:"code"`
	Message string    `json:"message"`
}

// conflictView keeps a refused fill: Value is what the task proposed, Current
// what stayed in the document.
type conflictView struct {
	Path    core.Path  `json:"path"`
	Current core.Value `json:"current"`
	Value   string     `json:"value"`
	Fill    core.Fill  `json:"fill"`
}

// applyOutput applies a task output and completes the task, in tx, with the
// declaration read FOR UPDATE. Everything is computed in memory first and
// Complete is called before anything is persisted: when it reports false
// (superseded attempt) nothing is written and superseded is true. traceFile is
// the key of the run's trace in the trace store ("" when none was stored).
func (r *jobRun) applyOutput(ctx context.Context, tx repositories.Transaction, rt readyTask, attempt int,
	out core.TaskOutput, traceFile string,
) (superseded bool, err error) {
	o := r.o
	decl, err := o.declarations.GetSarDeclarationForUpdate(ctx, tx, r.declId)
	if err != nil {
		return false, errors.Wrap(err, "cannot lock declaration")
	}
	if running, err := r.stillRunning(ctx, tx); err != nil {
		return false, err
	} else if !running {
		// Job failed or finished meanwhile: nothing written (the transaction
		// rolls back); runTask releases the task and stops the run.
		return false, ErrJobNotRunning
	}
	doc, err := decodeDocument(decl.Document)
	if err != nil {
		return false, err
	}
	taskId := rt.task.Id
	isReview := rt.spec.Kind == core.TaskKindReview
	var (
		res     core.ApplyResult
		changed bool
		result  taskResult
		qs      []models.SarQuestion
		closeQs []uuid.UUID
	)

	if !isReview {
		if len(out.Structured) > 0 {
			if err := r.format.ApplyStructured(rt.spec.Kind, doc, out.Structured); err != nil {
				return false, errors.Wrap(err, "invalid structured output")
			}
			changed = true
		}
		fills := make([]core.Fill, len(out.Fills))
		for i, f := range out.Fills {
			// Only the analyst reviews: a model value is never stored as reviewed.
			f.Origin, f.TaskID, f.Reviewed = core.OriginLLM, &taskId, false
			fills[i] = f
		}
		allowed := rt.spec.AllowedPaths
		if len(allowed) == 0 {
			allowed = []core.Path{rt.spec.TargetPath}
		}
		res = core.ApplyFills(r.format.Spec(), doc, fills, core.ApplyOptions{
			AllowedPrefixes: allowed, Overwrite: core.OverwriteNonManual,
		})
		changed = changed || len(res.Applied) > 0
		result = resultFromApply(res)

		existing, err := o.generation.ListSarQuestions(ctx, tx, r.declId, "")
		if err != nil {
			return false, errors.Wrap(err, "cannot list questions")
		}
		// A question already asked is not asked again, open or closed, except
		// one the system dismissed (closed_by nil: the selection changed after a
		// failed job): the analyst never saw it.
		seen := map[string]bool{}
		for _, q := range existing {
			systemDismissed := q.Status == models.SarQuestionStatusDismissed && q.ClosedBy == nil
			if q.Kind == models.SarQuestionKindQuestion && !systemDismissed {
				seen[questionKey(q.Paths, q.Text)] = true
			}
		}
		for _, d := range out.Questions {
			// The model's paths are not trusted either: resolved, within the
			// task's part and fully created, else dropped from the question; a
			// question left with none of its paths is not asked.
			paths := []string{}
			kept := make([]core.Path, 0, len(d.Paths))
			for _, p := range d.Paths {
				rp := res.Rewrite(p)
				switch {
				case rp.HasProvisionalKey():
					result.Rejected = append(result.Rejected, rejectedView{
						Path: rp, Code: CodeUnresolvedPath, Message: "question: path to an element that was not created"})
				case !core.PathAllowed(rp, allowed):
					result.Rejected = append(result.Rejected, rejectedView{
						Path: rp, Code: core.CodeOutOfScope, Message: "question: path outside the part assigned to this task"})
				default:
					kept = append(kept, rp)
					paths = append(paths, string(rp))
				}
			}
			if len(d.Paths) > 0 && len(kept) == 0 {
				// Every field it asks about was refused (recorded above): a
				// question about nothing could only be dismissed.
				continue
			}
			k := questionKey(paths, d.Text)
			if seen[k] {
				continue
			}
			seen[k] = true
			opts := make([]core.QuestionOption, len(d.Options))
			for i, op := range d.Options {
				op.Fills = nil
				for _, f := range d.Options[i].Fills {
					f.Path = res.Rewrite(f.Path)
					if f.Path.HasProvisionalKey() || !core.PathAllowed(f.Path, kept) {
						result.Rejected = append(result.Rejected, rejectedView{
							Path: f.Path, Code: core.CodeOutOfScope,
							Message: "question option: value outside the fields of the question"})
						continue
					}
					// Like the task's own fills: the model never picks the
					// origin nor marks a value reviewed.
					f.Origin, f.TaskID, f.Reviewed = core.OriginLLM, &taskId, false
					op.Fills = append(op.Fills, f)
				}
				opts[i] = op
			}
			var rawOpts []byte
			if len(opts) > 0 {
				if rawOpts, err = json.Marshal(opts); err != nil {
					return false, errors.Wrap(err, "cannot encode question options")
				}
			}
			qs = append(qs, models.SarQuestion{
				Id: pure_utils.NewId(), DeclarationId: r.declId, TaskId: &taskId,
				Kind: models.SarQuestionKindQuestion, Paths: paths, Text: d.Text,
				Options: rawOpts, Status: models.SarQuestionStatusOpen,
			})
		}
		result.Questions = len(qs)
	} else {
		open, err := o.generation.ListSarQuestions(ctx, tx, r.declId, models.SarQuestionStatusOpen)
		if err != nil {
			return false, errors.Wrap(err, "cannot list questions")
		}
		for _, q := range open {
			if q.Kind == models.SarQuestionKindReviewFinding {
				closeQs = append(closeQs, q.Id)
			}
		}
		for _, fd := range out.Findings {
			paths := make([]string, len(fd.Paths))
			for i, p := range fd.Paths {
				paths[i] = string(p)
			}
			qs = append(qs, models.SarQuestion{
				Id: pure_utils.NewId(), DeclarationId: r.declId, TaskId: &taskId,
				Kind: models.SarQuestionKindReviewFinding, Severity: fd.Severity,
				Paths: paths, Text: fd.Message, Status: models.SarQuestionStatusOpen,
			})
		}
		result.Findings = len(qs)
	}

	rawOut, err := json.Marshal(result)
	if err != nil {
		return false, errors.Wrap(err, "cannot encode task output")
	}
	ok, err := o.generation.CompleteSarGenerationTask(ctx, tx, taskId, attempt, changed, rawOut, traceFile)
	if err != nil {
		return false, errors.Wrap(err, "cannot complete task")
	}
	if !ok {
		return true, nil // superseded: nothing persisted
	}
	if changed {
		if err := r.saveDocument(ctx, tx, decl, doc); err != nil {
			return false, err
		}
	}
	if err := o.generation.CloseSarQuestions(ctx, tx, closeQs, models.SarQuestionStatusDismissed, nil); err != nil {
		return false, errors.Wrap(err, "cannot close findings")
	}
	if err := o.generation.CreateSarQuestions(ctx, tx, qs); err != nil {
		return false, errors.Wrap(err, "cannot create questions")
	}
	return false, nil
}

func resultFromApply(res core.ApplyResult) taskResult {
	result := taskResult{Applied: res.Applied}
	for _, rj := range res.Rejected {
		result.Rejected = append(result.Rejected, rejectedView{
			Path: rj.Fill.Path, Code: rj.Issue.Code, Message: rj.Issue.Message,
		})
	}
	for _, c := range res.Conflicts {
		result.Conflicts = append(result.Conflicts, conflictView{
			Path: c.Path, Current: c.Before, Value: c.After.Value, Fill: c.After,
		})
	}
	return result
}

func (r *jobRun) saveDocument(ctx context.Context, exec repositories.Executor, decl models.SarDeclaration, doc *core.Document) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return errors.Wrap(err, "cannot encode document")
	}
	if _, err := r.o.declarations.UpdateSarDeclarationDocument(ctx, exec, decl.Id, decl.Version, raw,
		decl.Analysis, decl.ExtraInfo); err != nil {
		return errors.Wrap(err, "cannot save document")
	}
	return nil
}

// computeInto derives the computed fields into doc (RemoveItems first, then
// the fills as OriginComputed, OverwriteNonManual, SkipMaxItems). changed
// tells whether the document was modified.
func (r *jobRun) computeInto(doc *core.Document) (res core.ApplyResult, changed bool) {
	c := r.format.Compute(doc)
	for _, p := range c.RemoveItems {
		doc.RemoveItem(p)
	}
	fills := make([]core.Fill, len(c.Fills))
	for i, f := range c.Fills {
		f.Origin, f.TaskID = core.OriginComputed, nil
		fills[i] = f
	}
	res = core.ApplyFills(r.format.Spec(), doc, fills, core.ApplyOptions{
		Overwrite: core.OverwriteNonManual, SkipMaxItems: true,
	})
	return res, len(c.RemoveItems) > 0 || len(res.Applied) > 0
}

// applyCompute runs a compute task in tx (no runner): the declaration is read
// FOR UPDATE, computed in memory, the task completed with the attempt guard,
// then the document saved. superseded as in applyOutput.
func (r *jobRun) applyCompute(ctx context.Context, tx repositories.Transaction, rt readyTask, attempt int,
) (superseded bool, err error) {
	o := r.o
	decl, err := o.declarations.GetSarDeclarationForUpdate(ctx, tx, r.declId)
	if err != nil {
		return false, errors.Wrap(err, "cannot lock declaration")
	}
	if running, err := r.stillRunning(ctx, tx); err != nil {
		return false, err
	} else if !running {
		// Job failed or finished meanwhile: nothing written (the transaction
		// rolls back); runTask releases the task and stops the run.
		return false, ErrJobNotRunning
	}
	doc, err := decodeDocument(decl.Document)
	if err != nil {
		return false, err
	}
	res, changed := r.computeInto(doc)
	result := resultFromApply(res)
	rawOut, err := json.Marshal(result)
	if err != nil {
		return false, errors.Wrap(err, "cannot encode task output")
	}
	ok, err := o.generation.CompleteSarGenerationTask(ctx, tx, rt.task.Id, attempt, changed, rawOut, "")
	if err != nil {
		return false, errors.Wrap(err, "cannot complete task")
	}
	if !ok {
		return true, nil
	}
	if changed {
		return false, r.saveDocument(ctx, tx, decl, doc)
	}
	return false, nil
}

// finish runs Compute once (generation jobs whose plan contained no compute
// task; every fill task is done) and marks the job done.
func (r *jobRun) finish(ctx context.Context, computePlanned bool) error {
	o := r.o
	if r.job.Kind != models.SarJobKindReview && !computePlanned {
		err := func() error {
			r.applyMu.Lock()
			defer r.applyMu.Unlock()
			return o.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
				decl, err := o.declarations.GetSarDeclarationForUpdate(ctx, tx, r.declId)
				if err != nil {
					return errors.Wrap(err, "cannot lock declaration")
				}
				if running, err := r.stillRunning(ctx, tx); err != nil {
					return err
				} else if !running {
					return nil // job failed meanwhile: nothing written
				}
				doc, err := decodeDocument(decl.Document)
				if err != nil {
					return err
				}
				res, changed := r.computeInto(doc)
				if len(res.Rejected) > 0 || len(res.Conflicts) > 0 {
					utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: computed fills not applied",
						"job_id", r.job.Id, "rejected", len(res.Rejected), "conflicts", len(res.Conflicts),
						"first_rejected", firstRejected(res))
				}
				if !changed {
					return nil
				}
				return r.saveDocument(ctx, tx, decl, doc)
			})
		}()
		if err != nil {
			return errors.Wrap(err, "compute failed")
		}
	}
	exec := o.executorFactory.NewExecutor()
	dctx, cancel := detached(ctx)
	defer cancel()
	// false: the job was finished meanwhile (nothing left to do).
	if _, err := o.generation.SetSarGenerationJobStatus(dctx, exec, r.job.Id, models.SarJobStatusDone, ""); err != nil {
		return errors.Wrap(err, "cannot complete job")
	}
	return nil
}

func decodeDocument(raw []byte) (*core.Document, error) {
	doc := core.NewDocument()
	if len(raw) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(raw, doc); err != nil {
		return nil, errors.Wrap(err, "invalid declaration document")
	}
	return doc, nil
}

func firstRejected(res core.ApplyResult) string {
	if len(res.Rejected) > 0 {
		return string(res.Rejected[0].Fill.Path) + ": " + res.Rejected[0].Issue.Message
	}
	return ""
}

// questionKey identifies a question by its (order-independent) paths and text.
func questionKey(paths []string, text string) string {
	sorted := append([]string(nil), paths...)
	slices.Sort(sorted)
	return strings.Join(sorted, "\x00") + "\x01" + text
}

// taskInput is the persisted Input of a task: enough to rebuild its TaskSpec
// on resume, plus the frozen copies of its input objects.
type taskInput struct {
	Spec      core.TaskSpec    `json:"spec"`
	Snapshots []map[string]any `json:"snapshots"`
}

// hashedInput is what input_hash covers.
type hashedInput struct {
	Kind         core.TaskKind    `json:"kind"`
	TargetPath   core.Path        `json:"target_path"`
	AllowedPaths []core.Path      `json:"allowed_paths"`
	Inputs       []core.ObjectRef `json:"inputs"`
	Payload      map[string]any   `json:"payload"`
	Snapshots    []map[string]any `json:"snapshots"`
}

// taskFromSpec builds the pending task for a spec: input_hash is the sha256 of
// the sorted JSON (Go sorts map keys) of the kind, target, allowed paths,
// inputs, payload and the frozen snapshots of the inputs found in sel.
// Dependencies (DependsOnKinds) are resolved at run time from the spec.
func taskFromSpec(jobId uuid.UUID, s core.TaskSpec, sel []models.SarSelectedObject) models.SarGenerationTask {
	snaps := make([]map[string]any, len(s.Inputs))
	for i, ref := range s.Inputs {
		for _, o := range sel {
			if o.TableName == ref.Table && o.ObjectId == ref.ObjectID {
				snaps[i] = o.Snapshot
				break
			}
		}
	}
	hb, _ := json.Marshal(hashedInput{
		Kind: s.Kind, TargetPath: s.TargetPath, AllowedPaths: s.AllowedPaths,
		Inputs: s.Inputs, Payload: s.Payload, Snapshots: snaps,
	})
	sum := sha256.Sum256(hb)
	in, _ := json.Marshal(taskInput{Spec: s, Snapshots: snaps})
	return models.SarGenerationTask{
		Id:         pure_utils.NewId(),
		JobId:      jobId,
		Kind:       string(s.Kind),
		TargetPath: string(s.TargetPath),
		Input:      in,
		InputHash:  hex.EncodeToString(sum[:]),
		Status:     models.SarJobStatusPending,
	}
}

// FSPrompts is a PromptSource backed by the prompts filesystem.
type FSPrompts struct{ FS fs.FS }

func (p FSPrompts) Exists(path string) bool {
	if p.FS == nil {
		return false
	}
	_, err := fs.Stat(p.FS, path)
	return err == nil
}

// UnavailableRunner is the TaskRunner wired until the LLM agent exists: every
// task fails with a technical error.
type UnavailableRunner struct{}

func (UnavailableRunner) Run(context.Context, core.ToolContext, models.SarGenerationTask, core.TaskSpec) (core.TaskOutput, error) {
	return core.TaskOutput{}, errors.New("generation agent not available")
}
