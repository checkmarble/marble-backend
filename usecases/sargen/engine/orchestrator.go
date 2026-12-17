// Package engine runs persisted SAR generation jobs: it plans tasks with the
// format, runs them through a TaskRunner and applies their output to the
// declaration, resumably.
package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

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
	// RateLimitMaxDuration is how long a job may keep hitting the provider's
	// rate limit before it fails.
	RateLimitMaxDuration = 2 * time.Hour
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

// The failure message of a task that hit a limit: the reason comes before the
// advice (a relaunch without a change meets the same limit: the budget only
// depends on the size of the selection).
const (
	limitMessagePrefix = "an essential generation step did not complete ("
	limitMessageAdvice = ". Reduce the selection or restart the generation."
	// emptyAnswerMessage: an essential step whose model answered nothing usable
	// (no limit hit). A restart may get a real answer: no advice on the
	// selection.
	emptyAnswerMessage = limitMessagePrefix + "the model's answer was empty). Restart the generation."
)

// limitReachedMessage is the analyst-facing message of ErrTaskLimitReached for
// a limit reason (may be empty).
func limitReachedMessage(reason string) string {
	if reason == "" {
		return ErrTaskLimitReached.Error()
	}
	return limitMessagePrefix + "limit reached: " + reason + ")" + limitMessageAdvice
}

var (
	// ErrPromptMissing: a prompt file is missing; the job is marked failed and
	// retrying is pointless (the worker cancels the River job).
	ErrPromptMissing = errors.New("missing prompt")
	// ErrTooManyTasks: the plan went past the task cap of the job (a Format
	// that keeps planning); the job is marked failed and retrying is pointless
	// (the worker cancels the River job).
	ErrTooManyTasks = errors.New("too many generation tasks")

	// ErrTaskLimitReached: a task flagged FailJobOnLimit ended on a limit with
	// no usable output, or answered nothing at all; the job is marked failed
	// (resumable) and the River job cancelled, as a retry would meet the same
	// limit.
	ErrTaskLimitReached = errors.New(limitMessagePrefix + "limit reached)" + limitMessageAdvice)
	// ErrJobGone: the job or its declaration no longer exists; retrying is
	// pointless (the worker cancels the River job).
	ErrJobGone = errors.New("generation or declaration not found")
	// ErrJobNotRunning: the job was failed or finished while a task was
	// running; its output was discarded, the task released and this run must
	// stop (the worker cancels the River job; a resume starts a new run).
	ErrJobNotRunning = errors.New("generation stopped")
	// ErrRateLimitedTooLong: the provider rate-limited the job for more than
	// RateLimitMaxDuration; the job is marked failed and the River job cancelled.
	ErrRateLimitedTooLong = errors.New("LLM provider rate limit exceeded for too long")
	// ErrAnalysisHumanWritten: a narrative task finished over an analysis the
	// analyst wrote; nothing is written. The usecase refuses to start such a
	// job and the edits wait for the job, so only a stale job meets it.
	ErrAnalysisHumanWritten = errors.New("the analysis was written by the analyst: it is not replaced")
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
	// UpdateSarDeclarationNarrative stores the narrative a narrative task drafted
	// and the structured context that holds it as its Analysis section, at the
	// given time.
	UpdateSarDeclarationNarrative(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		narrative string, sc models.SarStructuredContext, at time.Time) error
}

type SelectionRepository interface {
	ListSarSelection(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) ([]models.SarSelectedObject, error)
}

// MappingsRepository reads the organization's data-model mappings.
type MappingsRepository interface {
	ListSarTableMappings(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID) ([]models.SarTableMapping, error)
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
	// MarkSarGenerationJobRateLimited records a provider rate limit and returns
	// how long the current streak lasts (the first one starts it).
	MarkSarGenerationJobRateLimited(ctx context.Context, exec repositories.Executor, id uuid.UUID) (time.Duration, error)
	// ClearSarGenerationJobRateLimited ends the streak (a task succeeded).
	ClearSarGenerationJobRateLimited(ctx context.Context, exec repositories.Executor, id uuid.UUID) error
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
	// Mappings is optional: without it the mapped values are not written to the
	// document.
	Mappings   MappingsRepository
	Generation GenerationRepository
	DataModels DataModelReader
	// CaseContext is optional: without it no task receives a case context.
	CaseContext CaseContextReader
	Runner      TaskRunner
	Prompts     PromptSource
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
	mappings           MappingsRepository
	generation         GenerationRepository
	dataModels         DataModelReader
	caseContext        CaseContextReader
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
		mappings:           d.Mappings,
		generation:         d.Generation,
		dataModels:         d.DataModels,
		caseContext:        d.CaseContext,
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
//  3. when nothing is left to run, a generation job runs Compute once more
//     (idempotent: it recomputes what later tasks changed), then the job is
//     set done.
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
	// No enum values nor navigation options: the agent reads the values of the
	// selected objects, and a column means what its description says.
	dataModel, err := o.dataModels.GetDataModel(ctx, decl.OrganizationId, models.DataModelReadOptions{}, true)
	if err != nil {
		return errors.Wrap(err, "cannot read data model")
	}
	run := &jobRun{
		o: o, job: job, declId: decl.Id, caseId: decl.CaseId, orgId: decl.OrganizationId, format: format,
		selection: selection, dataModel: dataModel,
	}
	if o.mappings != nil {
		stored, err := o.mappings.ListSarTableMappings(ctx, exec, decl.OrganizationId)
		if err != nil {
			return errors.Wrap(err, "cannot read data-model mappings")
		}
		run.mappings = core.MappingsOf(core.EffectiveTableMappings(dataModel, stored))
	}
	run.rateLimited.Store(job.RateLimitedSince != nil)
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
	caseId    uuid.UUID
	// mappings are the organization's data-model mappings, read once per job.
	mappings core.Mappings
	// caseCtx is the case context, built once per job on first need.
	caseCtxMu   sync.Mutex
	caseCtx     string
	caseCtxDone bool
	// applyMu serializes the document writes of the parallel tasks of this
	// run; the FOR UPDATE lock serializes them with the other writers.
	applyMu sync.Mutex
	// rateLimited tells that the job row holds a rate-limit streak to clear
	// when a task succeeds.
	rateLimited atomic.Bool
	// askedBackend: the backend questions were asked in this run.
	askedBackend bool
	// plannedLimits are the budgets of the current plan by input hash: a task
	// created before they changed resumes with them (the limits are not part of
	// the hash).
	plannedLimits map[string]core.TaskLimits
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
		r.plannedLimits = make(map[string]core.TaskLimits, len(specs))
		built := make([]models.SarGenerationTask, len(specs)) // one task per spec, hashed once
		for i, s := range specs {
			built[i] = taskFromSpec(r.job.Id, s, r.selection)
			h := built[i].InputHash
			planned[h] = true
			r.plannedLimits[h] = s.Limits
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
			msg := fmt.Sprintf("too many generation tasks (%d > %d)", len(tasks)+len(fresh), limit)
			if err := r.failJob(ctx, msg); err != nil {
				return err
			}
			return errors.Mark(errors.New(msg), ErrTooManyTasks)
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
			return r.finish(ctx)
		}

		// The backend questions must exist before the final review reads them.
		if !r.askedBackend && slices.ContainsFunc(ready, func(rt readyTask) bool { return rt.spec.Kind == core.TaskKindReview }) {
			if err := r.askBackendQuestions(ctx); err != nil {
				return errors.Wrap(err, "backend questions failed")
			}
			r.askedBackend = true
		}

		progress, err := r.runWave(ctx, ready)
		if err != nil {
			return r.handleWaveError(ctx, err)
		}
		if !progress {
			// Unreachable with one run per job: ready tasks are not done.
			return errors.New("no generation task could be claimed")
		}
	}
}

// handleWaveError turns the error of a wave into the job's outcome. Errors a
// retry cannot fix (model not configured) and a rate limit lasting longer than
// RateLimitMaxDuration mark the job failed, with an English message, and are returned marked
// so that the worker cancels the River job; any other error is returned
// unchanged (River retries, a rate limit snoozes).
func (r *jobRun) handleWaveError(ctx context.Context, err error) error {
	exec := r.o.executorFactory.NewExecutor()
	dctx, cancel := detached(ctx)
	defer cancel()
	fail := func(msg string, marked error) error {
		if _, serr := r.o.generation.SetSarGenerationJobStatus(dctx, exec, r.job.Id, models.SarJobStatusFailed, msg); serr != nil {
			// The row is still running: the cause is kept as text only, never as
			// a marker, so that the worker retries instead of cancelling.
			return errors.Newf("cannot fail job: %v (cause: %v)", serr, err)
		}
		return marked
	}
	switch {
	case errors.Is(err, ErrLLMUnavailable):
		utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: model unavailable", "job_id", r.job.Id, "error", err.Error())
		return fail(PublicError(err), err)
	case errors.Is(err, ErrTaskLimitReached):
		// The agent error carries the limit reason (limitReachedMessage).
		return fail(PublicError(err), err)
	case errors.Is(err, models.LLMRateLimitedError):
		r.rateLimited.Store(true)
		elapsed, merr := r.o.generation.MarkSarGenerationJobRateLimited(dctx, exec, r.job.Id)
		if merr != nil {
			utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: cannot record rate limit",
				"job_id", r.job.Id, "error", merr.Error())
			return err
		}
		if elapsed > RateLimitMaxDuration {
			return fail(ErrRateLimitedTooLong.Error(), errors.Mark(errors.Wrap(err, ErrRateLimitedTooLong.Error()), ErrRateLimitedTooLong))
		}
	}
	return err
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

// checkPrompt fails the job when the prompt of a spec, the instructions of the
// format or a generic template (system instruction, task layout) does not exist.
func (r *jobRun) checkPrompt(ctx context.Context, s core.TaskSpec) error {
	missing := ""
	// The format's own instructions are written before every step prompt.
	for _, p := range append([]string{s.PromptPath, r.format.InstructionsPromptPath()}, genericPromptPaths...) {
		if p != "" && !r.o.prompts.Exists(p) {
			missing = p
			break
		}
	}
	if missing == "" {
		return nil
	}
	msg := "missing prompt: " + missing
	if err := r.failJob(ctx, msg); err != nil {
		return err
	}
	return errors.Mark(errors.New(msg), ErrPromptMissing)
}

// failJob sets the job failed with msg, on a context that survives the
// cancellation of ctx.
func (r *jobRun) failJob(ctx context.Context, msg string) error {
	dctx, cancel := detached(ctx)
	defer cancel()
	if _, err := r.o.generation.SetSarGenerationJobStatus(dctx, r.o.executorFactory.NewExecutor(),
		r.job.Id, models.SarJobStatusFailed, msg); err != nil {
		return errors.Wrap(err, "cannot fail job")
	}
	return nil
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
		if lim, ok := r.plannedLimits[t.InputHash]; ok {
			in.Spec.Limits = lim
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
		wg        sync.WaitGroup
		mu        sync.Mutex
		claimed   bool
		firstErr  error
		rateErr   error
		limitErr  error
		promptErr error
		sem       = make(chan struct{}, r.o.parallelism)
		failed    bool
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
				if errors.Is(err, ErrTaskLimitReached) && limitErr == nil {
					limitErr = err
				}
				if errors.Is(err, ErrPromptMissing) && promptErr == nil {
					promptErr = err
				}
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
	// A missing prompt ends the job for good: it wins over everything else (no
	// retry, no snooze). A limit failure of an essential task ends the job too:
	// it wins over a rate limit (snooze) and over the first error (retry).
	if promptErr != nil {
		return claimed, promptErr
	}
	if limitErr != nil {
		return claimed, limitErr
	}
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
		utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: task failed",
			"task_id", rt.task.Id, "kind", rt.task.Kind, "error", cause.Error())
		if _, ferr := o.generation.FailSarGenerationTask(dctx, exec, rt.task.Id, attempt, PublicError(cause), traceFile); ferr != nil {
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
			AnalystText: analystText(decl),
		}
		if rt.spec.Kind == core.TaskKindReview {
			open, err := o.generation.ListSarQuestions(ctx, exec, r.declId, models.SarQuestionStatusOpen)
			if err != nil {
				return true, fail(err, "")
			}
			tc.Issues = r.format.Validate(doc)
			if len(tc.Issues) > maxReviewIssues {
				tc.Issues = tc.Issues[:maxReviewIssues]
			}
			var questions, blocking []models.SarQuestion
			for _, q := range open {
				switch {
				case q.Kind == models.SarQuestionKindQuestion:
					questions = append(questions, q)
				case q.Severity == models.SarQuestionSeverityBlocking:
					blocking = append(blocking, q)
				}
			}
			if len(questions) > maxReviewQuestions {
				tc.OpenQuestionsOmitted = len(questions) - maxReviewQuestions
				questions = questions[:maxReviewQuestions]
			}
			tc.OpenQuestions = questionViews(questions)
			tc.OpenFindings = questionViews(blocking)
		}
		if rt.spec.NeedsCaseContext {
			cc, err := r.caseContextText(ctx)
			if err != nil {
				return true, fail(err, "")
			}
			tc.CaseContext = cc
		}
		task := rt.task
		task.Attempts = attempt
		var runErr error
		out, runErr = o.runner.Run(ctx, tc, task, rt.spec)
		traceFile = r.storeTrace(ctx, rt.task, attempt, out.Trace)
		if runErr != nil {
			failed := fail(runErr, traceFile)
			if errors.Is(runErr, ErrPromptMissing) {
				// A prompt that disappeared after the plan (checked before the
				// tasks start): same outcome as the check, the job is failed and
				// the worker does not retry.
				if jerr := r.failJob(ctx, runErr.Error()); jerr != nil {
					// Text only: the markers of failed would make the worker cancel
					// the River job while the job row is still running.
					return true, errors.Newf("%v (cause: %v)", jerr, failed)
				}
			}
			return true, failed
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
	// A task went through: the provider is not blocking the job any more.
	if r.rateLimited.CompareAndSwap(true, false) {
		if err := o.generation.ClearSarGenerationJobRateLimited(ctx, exec, r.job.Id); err != nil {
			utils.LoggerFromContext(ctx).WarnContext(ctx, "sar generation: cannot clear rate limit",
				"job_id", r.job.Id, "error", err.Error())
		}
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
	// Structured is the structured output of the task (e.g. the understanding
	// note), kept so that the planner can hand it to the later steps.
	Structured json.RawMessage `json:"structured,omitempty"`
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
		// replacedQs are the questions the review's findings replace.
		replacedQs []uuid.UUID
	)

	var structuredRejected []rejectedView
	if rt.spec.Kind == core.TaskKindNarrative {
		// The analyst may have written the analysis since the job started: a
		// human analysis is never replaced (see StartAnalysis).
		sc := core.EffectiveStructuredContext(decl, doc, r.format.Spec())
		if core.AnalysisHumanWritten(sc) {
			return false, ErrAnalysisHumanWritten
		}
	}
	if !isReview {
		if len(out.Structured) > 0 {
			// Applied to a copy first: a structured output citing objects outside
			// the frozen selection is rejected as a whole, nothing of it applied.
			cand := doc.Clone()
			sctx := StructuredContextFor(r.selection, r.dataModel)
			sctx.AnalystText = analystText(decl)
			if err := r.format.ApplyStructured(rt.spec.Kind, cand, out.Structured, sctx); err != nil {
				return false, errors.Wrap(err, "invalid structured output")
			}
			// Preserve any existing StructuredContext.Actions when the Case Agent
			// drafts the Analysis narrative so Actions is not erased from the leaf.
			if rt.spec.Kind == core.TaskKindNarrative && decl.StructuredContext != nil &&
				strings.TrimSpace(decl.StructuredContext.Actions.Text) != "" {
				if leaf, err := r.format.Spec().AnalystLeaf(); err == nil && leaf != "" {
					if v, ok := cand.Values[leaf]; ok {
						composed := core.ComposeStructuredContext(v.Value, decl.StructuredContext.Actions.Text)
						if maxLen := core.StructuredContextLimits(r.format.Spec()); maxLen != nil && utf8.RuneCountInString(composed) > *maxLen {
							return false, errors.Newf("invalid structured output: composed narrative with existing actions exceeds %d characters", *maxLen)
						}
						v.Value = composed
						cand.Values[leaf] = v
					}
				}
			}
			if bad := sourcesOutsideSelection(doc, cand, newScope(r.selection)); len(bad) > 0 {
				structuredRejected = append(structuredRejected, rejectedView{
					Path: rt.spec.TargetPath, Code: core.CodeSourceOutOfScope,
					Message: "structured output rejected: " + outsideSelectionMessage(bad)})
			} else if manual := manualValuesChangedFor(rt.spec.Kind, r.format.Spec(), doc, cand); len(manual) > 0 {
				structuredRejected = append(structuredRejected, rejectedView{
					Path: rt.spec.TargetPath, Code: core.CodeOriginNotAllowed,
					Message: manualValuesMessage(manual)})
			} else {
				// The fields of the objects the output built items from reach the
				// document through the mappings.
				core.ApplyMappings(r.format.Spec(), cand, sctx.Snapshots, r.mappings)
				// A structured output that leaves the document identical (a
				// note kept in the task output only) writes nothing and bumps
				// no version.
				before, err := json.Marshal(doc)
				if err != nil {
					return false, errors.Wrap(err, "cannot encode document")
				}
				after, err := json.Marshal(cand)
				if err != nil {
					return false, errors.Wrap(err, "cannot encode document")
				}
				if !bytes.Equal(before, after) {
					doc, changed = cand, true
				}
				if sq, ok := r.format.(core.StructuredQuestioner); ok {
					out.Questions = append(slices.Clone(out.Questions), sq.StructuredQuestions(rt.spec.Kind, out.Structured, cand, sctx)...)
				}
			}
			if rt.spec.Kind == core.TaskKindNarrative && len(structuredRejected) > 0 {
				return false, errors.New(structuredRejected[0].Message)
			}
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
		// Built once: it reads the document at call time, which follows the fills.
		allowedSources := AllowedSources(doc, r.selection, r.dataModel, rt.spec.Inputs)
		res = core.ApplyFills(r.format.Spec(), doc, fills, core.ApplyOptions{
			AllowedPrefixes: allowed, Overwrite: core.OverwriteNonManual,
			AllowedSources: allowedSources,
		})
		changed = changed || len(res.Applied) > 0
		result = resultFromApply(res)
		result.Rejected = append(result.Rejected, structuredRejected...)
		if len(out.Structured) > 0 && len(structuredRejected) == 0 {
			result.Structured = out.Structured
		}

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
				case rp.HasProvisionalKey() && !newItemPathKnown(r.format.Spec(), rp):
					result.Rejected = append(result.Rejected, rejectedView{
						Path: rp, Code: CodeUnresolvedPath, Message: "question: path to an element that was not created"})
				case !core.PathAllowed(rp, allowed):
					result.Rejected = append(result.Rejected, rejectedView{
						Path: rp, Code: core.CodeOutOfScope, Message: "question: path outside the part assigned to this task"})
				case !pathInSpec(r.format.Spec(), doc, rp):
					result.Rejected = append(result.Rejected, rejectedView{
						Path: rp, Code: core.CodeUnknownPath, Message: "question: path unknown to the format or to the document"})
				default:
					// A path still holding a provisional key designates an item
					// the analyst creates by choosing an option: kept as is.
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
			opts := make([]core.QuestionOption, 0, len(d.Options))
			createsItem, removalRejected := false, false
			for i, op := range d.Options {
				op.Fills = nil
				// optCreates: this option creates or removes an item; it counts only
				// when the option is kept.
				optCreates := false
				if op.RemoveItem != "" {
					// The item the option removes must be one of the question's
					// own paths and exist in the document the output produced.
					op.RemoveItem = res.Rewrite(op.RemoveItem)
					if !core.PathAllowed(op.RemoveItem, kept) || !doc.HasItem(op.RemoveItem) {
						result.Rejected = append(result.Rejected, rejectedView{
							Path: op.RemoveItem, Code: core.CodeOutOfScope,
							Message: "question option: the item to remove is outside the paths of the question"})
						removalRejected = true
						continue
					}
					// A removing option comes with its own « keep » sibling, which
					// has no fill: it must survive the filter below.
					optCreates = true
				}
				for _, f := range d.Options[i].Fills {
					f.Path = res.Rewrite(f.Path)
					if (f.Path.HasProvisionalKey() && !newItemPathKnown(r.format.Spec(), f.Path)) ||
						!core.PathAllowed(f.Path, kept) {
						result.Rejected = append(result.Rejected, rejectedView{
							Path: f.Path, Code: core.CodeOutOfScope,
							Message: "question option: value outside the fields of the question"})
						continue
					}
					if !sourcesAllowed(f, allowedSources(f.Path)) {
						result.Rejected = append(result.Rejected, rejectedView{
							Path: f.Path, Code: core.CodeSourceOutOfScope,
							Message: "question option: source outside the scope allowed for this field"})
						continue
					}
					// Like the task's own fills: the model never picks the
					// origin nor marks a value reviewed.
					f.Origin, f.TaskID, f.Reviewed = core.OriginLLM, &taskId, false
					optCreates = optCreates || f.Path.HasProvisionalKey()
					op.Fills = append(op.Fills, f)
				}
				if len(op.Fills) < len(d.Options[i].Fills) {
					// A refused value drops the whole option: its label names every
					// value it writes, and writing only some of them would not be what
					// the analyst chose (nor a decline when all were refused).
					continue
				}
				createsItem = createsItem || optCreates
				opts = append(opts, op)
			}
			if removalRejected {
				// Never a question whose removing option was refused: its keep
				// sibling would be dropped and a blocking question left without
				// any option.
				continue
			}
			// An option that arrived with no fill at all cannot be chosen, unless it declines
			// the addition of a new list item proposed by a sibling option.
			if !createsItem {
				opts = slices.DeleteFunc(opts, func(op core.QuestionOption) bool { return len(op.Fills) == 0 })
			}
			var rawOpts []byte
			if len(opts) > 0 {
				if rawOpts, err = json.Marshal(opts); err != nil {
					return false, errors.Wrap(err, "cannot encode question options")
				}
			}
			var severity models.SarQuestionSeverity
			if d.Blocking {
				severity = models.SarQuestionSeverityBlocking
			}
			qs = append(qs, models.SarQuestion{
				Id: pure_utils.NewId(), DeclarationId: r.declId, TaskId: &taskId,
				Kind: models.SarQuestionKindQuestion, Severity: severity, Paths: paths, Text: d.Text,
				Options: rawOpts, Status: models.SarQuestionStatusOpen,
			})
		}
		result.Questions = len(qs)
	} else {
		open, err := o.generation.ListSarQuestions(ctx, tx, r.declId, models.SarQuestionStatusOpen)
		if err != nil {
			return false, errors.Wrap(err, "cannot list questions")
		}
		// The findings of an earlier review are replaced by this one, except the
		// blocking ones (they stand for a question the review replaced: closing them
		// would leave the export blocked or, worse, without any question). What is
		// left open are the questions and those findings: a finding never repeats
		// them, unless it contests a question (its data answer it), which closes the
		// question as replaced.
		openQuestions := map[uuid.UUID]models.SarQuestion{}
		for _, q := range open {
			switch q.Kind {
			case models.SarQuestionKindReviewFinding:
				if q.Severity == models.SarQuestionSeverityBlocking {
					openQuestions[q.Id] = q
				} else {
					closeQs = append(closeQs, q.Id)
				}
			case models.SarQuestionKindQuestion:
				openQuestions[q.Id] = q
			}
		}
		// The options of a finding get the controls of a question's options.
		findingSources := AllowedSources(doc, r.selection, r.dataModel, rt.spec.Inputs)
		for _, fd := range out.Findings {
			// A finding on a computed field is brought back to the fields it is
			// computed from, before it is compared to the open questions: the same
			// problem is not shown twice, and what stays is answerable.
			fd.Paths = core.ResolveComputedPaths(r.format, doc, fd.Paths)
			fd.Paths = slices.DeleteFunc(slices.Clone(fd.Paths), func(p core.Path) bool {
				if pathInSpec(r.format.Spec(), doc, p) {
					return false
				}
				result.Rejected = append(result.Rejected, rejectedView{
					Path: p, Code: core.CodeUnknownPath, Message: "finding: path unknown to the format or to the document"})
				return true
			})
			severity, contested := fd.Severity, false
			if fd.ContestsQuestionID != nil {
				// A question closed since the review started cannot be contested any
				// more: the finding then stands for itself (and is dropped when an
				// open question covers it).
				// It must still cover every path of the question (some may have been
				// removed above): the analyst answering it must be able to do what the
				// question allowed. Otherwise the question stays open.
				// A decision of the analyst is never replaced: a finding in its place
				// would be closed by any of its fields, the decision not taken.
				if cq, ok := openQuestions[*fd.ContestsQuestionID]; ok && coversPaths(fd.Paths, cq.Paths) &&
					!questionViews([]models.SarQuestion{cq})[0].AnalystDecision {
					if cq.Severity == models.SarQuestionSeverityBlocking {
						severity = models.SarQuestionSeverityBlocking
					}
					replacedQs = append(replacedQs, cq.Id)
					delete(openQuestions, cq.Id)
					contested = true
				}
			}
			if !contested && coveredByQuestion(fd.Paths, openQuestions) {
				if len(fd.Paths) > 0 {
					result.Rejected = append(result.Rejected, rejectedView{
						Path: fd.Paths[0], Code: "covered_by_question",
						Message: "finding: same paths as an open question, not stored"})
				}
				continue
			}
			paths := make([]string, len(fd.Paths))
			for i, p := range fd.Paths {
				paths[i] = string(p)
			}
			opts, rejected := r.findingOptions(doc, fd, taskId, findingSources)
			result.Rejected = append(result.Rejected, rejected...)
			var rawOpts []byte
			if len(opts) > 0 {
				if rawOpts, err = marshalOptions(opts); err != nil {
					return false, err
				}
			}
			qs = append(qs, models.SarQuestion{
				Id: pure_utils.NewId(), DeclarationId: r.declId, TaskId: &taskId,
				Kind: models.SarQuestionKindReviewFinding, Severity: severity,
				Paths: paths, Text: fd.Message, Options: rawOpts, Status: models.SarQuestionStatusOpen,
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
	if rt.spec.Kind == core.TaskKindNarrative && len(structuredRejected) == 0 {
		narrative, ok := core.NarrativeOf(out.Structured)
		if !ok {
			return false, errors.New("invalid structured output: the narrative is empty")
		}
		// The narrative becomes the Analysis section, to review; the Actions
		// section is kept as it is.
		at := time.Now().UTC().Truncate(time.Microsecond)
		sc := core.EffectiveStructuredContext(decl, doc, r.format.Spec())
		sc.Analysis = models.SarStructuredContextSection{
			Text: narrative, DraftText: &narrative, Origin: string(core.OriginLLM), UpdatedAt: &at,
		}
		if err := o.declarations.UpdateSarDeclarationNarrative(ctx, tx, r.declId, narrative, sc, at); err != nil {
			return false, errors.Wrap(err, "cannot save the narrative")
		}
	}
	if err := o.generation.CloseSarQuestions(ctx, tx, closeQs, models.SarQuestionStatusDismissed, nil); err != nil {
		return false, errors.Wrap(err, "cannot close findings")
	}
	if err := o.generation.CloseSarQuestions(ctx, tx, replacedQs, models.SarQuestionStatusReplaced, nil); err != nil {
		return false, errors.Wrap(err, "cannot close replaced questions")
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

// sourcesAllowed tells whether every source of f is among the allowed objects.
func sourcesAllowed(f core.Fill, allowed []core.ObjectRef) bool {
	for _, s := range f.Sources {
		if !slices.Contains(allowed, s.Object) {
			return false
		}
	}
	return true
}

// computeInto derives the computed fields into doc (RemoveItems first, then
// the fills as OriginComputed, OverwriteNonManual, SkipMaxItems). changed
// tells whether the document was modified.
func (r *jobRun) computeInto(doc *core.Document) (res core.ApplyResult, changed bool) {
	return core.ComputeInto(r.format, doc)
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

// finish runs Compute (generation jobs, always: it is idempotent, and it
// recomputes what the tasks that ran after a planned compute task changed, e.g.
// corrections) and marks the job done.
func (r *jobRun) finish(ctx context.Context) error {
	o := r.o
	if r.job.Kind == models.SarJobKindGenerate {
		// The backend questions were asked before the review; this pass only adds
		// what is still missing (never twice the same paths). A review job asks
		// none here, an analysis job none at all.
		if err := r.askBackendQuestions(ctx); err != nil {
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

// findingOptions applies to the options of a review finding the controls the
// options of a question get, as the orchestrator never trusts a task output: a
// value stays within the finding's paths, on a copied or judgment field that
// the analyst has neither written nor reviewed, with its sources in the scope
// allowed for the field; an item to remove is one of the finding's paths and
// exists. A refused value is reported; an option left without any value is
// dropped, and the finding itself is always kept.
func (r *jobRun) findingOptions(doc *core.Document, fd core.ReviewFinding, taskId uuid.UUID,
	allowedSources func(core.Path) []core.ObjectRef,
) ([]core.QuestionOption, []rejectedView) {
	spec := r.format.Spec()
	var (
		opts     []core.QuestionOption
		rejected []rejectedView
	)
	reject := func(p core.Path, code, msg string) {
		rejected = append(rejected, rejectedView{Path: p, Code: code, Message: "finding option: " + msg})
	}
	for _, op := range fd.Options {
		if op.RemoveItem != "" && (!core.PathAllowed(op.RemoveItem, fd.Paths) || !doc.HasItem(op.RemoveItem)) {
			reject(op.RemoveItem, core.CodeOutOfScope, "the item to remove is outside the paths of the finding")
			continue
		}
		fills := make([]core.Fill, 0, len(op.Fills))
		for _, f := range op.Fills {
			var node *core.Node
			if spec != nil {
				node = spec.NodeAt(f.Path.Template())
			}
			cur, has := doc.Values[f.Path]
			switch {
			case (f.Path.HasProvisionalKey() && !newItemPathKnown(spec, f.Path)) || !core.PathAllowed(f.Path, fd.Paths):
				reject(f.Path, core.CodeOutOfScope, "value outside the fields of the finding")
			case node == nil || node.Kind != core.NodeField:
				reject(f.Path, core.CodeNotAField, "not a field of the format")
			case node.EffectiveNature() != core.NatureCopied && node.EffectiveNature() != core.NatureJudgment:
				reject(f.Path, core.CodeNotWritableByLLM, "a setting, computed or analyst field is never proposed")
			case has && (cur.Origin == core.OriginManual || cur.Reviewed):
				reject(f.Path, core.CodeOriginNotAllowed, "a value written or reviewed by the analyst is never replaced")
			case !sourcesAllowed(f, allowedSources(f.Path)):
				reject(f.Path, core.CodeSourceOutOfScope, "source outside the scope allowed for this field")
			default:
				// Like a question's option: the model never picks the origin nor
				// marks a value reviewed.
				f.Origin, f.TaskID, f.Reviewed = core.OriginLLM, &taskId, false
				fills = append(fills, f)
			}
		}
		if len(fills) < len(op.Fills) {
			// A refused value drops the whole option: its label names every value
			// it writes (and an option whose values were all refused writes nothing).
			continue
		}
		if len(fills) == 0 && op.RemoveItem == "" {
			continue // an option that writes nothing cannot be chosen
		}
		op.Fills = fills
		opts = append(opts, op)
	}
	return opts, rejected
}

// marshalOptions encodes the options of a stored question.
func marshalOptions(opts []core.QuestionOption) ([]byte, error) {
	raw, err := json.Marshal(opts)
	return raw, errors.Wrap(err, "cannot encode question options")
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

// newItemPathKnown tells whether p, a path holding provisional keys, designates
// a new item of repeatable containers that exist in the spec (every segment
// with a provisional key is a repeatable node) and a known node.
func newItemPathKnown(spec *core.Spec, p core.Path) bool {
	if spec == nil {
		return false
	}
	if _, err := core.ParsePath(string(p)); err != nil {
		return false
	}
	segs := strings.Split(string(p), ".")
	tmpl := make([]string, 0, len(segs))
	for _, seg := range segs {
		name, key := seg, ""
		if j := strings.Index(seg, "["); j >= 0 {
			name, key = seg[:j], seg[j+1:len(seg)-1]
			tmpl = append(tmpl, name+"[]")
		} else {
			tmpl = append(tmpl, name)
		}
		if strings.HasPrefix(key, "+") {
			n := spec.NodeAt(strings.Join(tmpl, "."))
			if n == nil || !n.IsRepeatable() {
				return false
			}
		}
	}
	n := spec.NodeAt(strings.Join(tmpl, "."))
	return n != nil && n.Template != ""
}

// maxReviewIssues bounds the export issues given to the review task.
const maxReviewIssues = 200

// maxReviewQuestions bounds the open questions given to the review task.
const maxReviewQuestions = 100

// coveredByQuestion tells whether every path of a finding is one of the paths
// of an open question (a finding without path is covered by none). The match is
// exact: a question on a whole item (a person) does not cover a finding on one
// of its fields, which says something the question does not ask.
func coveredByQuestion(paths []core.Path, open map[uuid.UUID]models.SarQuestion) bool {
	if len(paths) == 0 {
		return false
	}
	for _, p := range paths {
		covered := false
		for _, q := range open {
			if slices.Contains(q.Paths, string(p)) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// coversPaths reports whether paths holds every path of questionPaths.
func coversPaths(paths []core.Path, questionPaths []string) bool {
	for _, qp := range questionPaths {
		if !slices.Contains(paths, core.Path(qp)) {
			return false
		}
	}
	return true
}

// questionViews are the open questions as the review task reads them.
func questionViews(open []models.SarQuestion) []core.QuestionView {
	out := make([]core.QuestionView, 0, len(open))
	for _, q := range open {
		v := core.QuestionView{Id: q.Id, Kind: q.Kind, Severity: q.Severity, Text: q.Text, OptionLabels: []string{}}
		for _, p := range q.Paths {
			v.Paths = append(v.Paths, core.Path(p))
		}
		var opts []core.QuestionOption
		if len(q.Options) > 0 && json.Unmarshal(q.Options, &opts) == nil {
			for _, o := range opts {
				v.OptionLabels = append(v.OptionLabels, o.Label)
				v.AnalystDecision = v.AnalystDecision || o.RemoveItem != ""
			}
		}
		out = append(out, v)
	}
	return out
}

// caseContextText returns the case context of the job, read once with the
// declaration's organization and case (never from a model output).
func (r *jobRun) caseContextText(ctx context.Context) (string, error) {
	if r.o.caseContext == nil {
		return "", nil
	}
	r.caseCtxMu.Lock()
	defer r.caseCtxMu.Unlock()
	if r.caseCtxDone {
		return r.caseCtx, nil
	}
	text, err := buildCaseContext(ctx, r.o.executorFactory.NewExecutor(), r.o.caseContext, r.orgId, r.caseId)
	if err != nil {
		return "", err // not cached: the next task tries again
	}
	r.caseCtx, r.caseCtxDone = text, true
	return text, nil
}
