package sargen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// Paths and issue codes of the generation preconditions. The paths are not
// document paths: the front maps selection to its own area; a setting issue
// carries the settings path itself.
const (
	PreconditionSelectionPath      core.Path = "selection"
	CodePreconditionSelectionEmpty           = "selection_empty"
	PreconditionAnalysisPath       core.Path = "structured_context.analysis"
	CodePreconditionAnalysisEmpty            = "analysis_empty"
	CodePreconditionSettingMissing           = "setting_missing"
	CodePreconditionSettingInvalid           = "setting_invalid"
)

var (
	// ErrGenerationInProgress (409) is returned by every write on a declaration
	// while one of its jobs is pending or running.
	ErrGenerationInProgress = models.NewSarError(models.ConflictError, models.SarCodeGenerationInProgress, "a generation is running")
	// ErrSelectionFrozen (409) is returned by UpdateSelection once a generate
	// job is done, or has written to the document, for the declaration.
	ErrSelectionFrozen = models.NewSarError(models.ConflictError, models.SarCodeSelectionFrozen,
		"the selection cannot change after generation; create a new declaration")
	// ErrAlreadyGenerated (409) is returned by StartGeneration when a generate
	// job is already done (no regeneration in V1).
	ErrAlreadyGenerated = models.NewSarError(models.ConflictError, models.SarCodeAlreadyGenerated,
		"this declaration was already generated; regeneration is not available")
	// ErrAnalysisHumanWritten (409) is returned by StartAnalysis when the
	// analysis holds text the analyst wrote: the Case Agent never replaces it.
	ErrAnalysisHumanWritten = models.NewSarError(models.ConflictError, models.SarCodeAnalysisHumanWritten,
		"the analysis was written by an analyst: empty it before generating a new one")
	// ErrAnalysisOverwriteUnconfirmed (409) is returned by StartAnalysis when the
	// analysis holds text the Case Agent drafted and the call does not confirm
	// its replacement.
	ErrAnalysisOverwriteUnconfirmed = models.NewSarError(models.ConflictError, models.SarCodeAnalysisOverwrite,
		"the analysis already holds a drafted text: confirm its replacement")
)

// SarGenerationRepository is the subset of the jobs/tasks/questions repository
// used by the usecase (satisfied by *repositories.MarbleDbRepository).
type SarGenerationRepository interface {
	// CreateSarGenerationJob returns models.ErrSarJobAlreadyActive when a
	// pending/running job exists for the declaration (partial unique index).
	CreateSarGenerationJob(ctx context.Context, exec repositories.Executor, j models.SarGenerationJob) error
	GetSarGenerationJob(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarGenerationJob, error)
	// ListSarGenerationJobs returns the jobs of a declaration, newest first.
	ListSarGenerationJobs(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) ([]models.SarGenerationJob, error)
	// ResumeSarGenerationJob moves a job back to pending (updated_at bumped)
	// only from failed, or from pending/running untouched for longer than
	// staleAfter (database clock); false = not resumable. It may return
	// models.ErrSarJobAlreadyActive.
	ResumeSarGenerationJob(ctx context.Context, exec repositories.Executor, id uuid.UUID,
		staleAfter time.Duration) (bool, error)
	// FailStaleSarGenerationJobs moves the pending/running jobs of a declaration
	// untouched for longer than staleAfter (database clock) to failed, with
	// errMsg; it returns how many jobs were failed.
	FailStaleSarGenerationJobs(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID,
		staleAfter time.Duration, errMsg string) (int, error)
	// DeleteSarGenerationTasks deletes every task of a job, done ones included.
	DeleteSarGenerationTasks(ctx context.Context, exec repositories.Executor, jobId uuid.UUID) error
	// SarGenerationJobWroteToDocument tells whether a done task of the job changed
	// the declaration document.
	SarGenerationJobWroteToDocument(ctx context.Context, exec repositories.Executor, jobId uuid.UUID) (bool, error)
	// ListSarGenerationTaskSummaries lists the tasks without input, output or trace.
	ListSarGenerationTaskSummaries(ctx context.Context, exec repositories.Executor, jobId uuid.UUID) ([]models.SarGenerationTask, error)
	ListSarQuestions(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID, status models.SarQuestionStatus) ([]models.SarQuestion, error)
	GetSarQuestion(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.SarQuestion, error)
	CloseSarQuestions(ctx context.Context, exec repositories.Executor, ids []uuid.UUID, status models.SarQuestionStatus, closedBy *uuid.UUID) error
	CreateSarQuestions(ctx context.Context, exec repositories.Executor, qs []models.SarQuestion) error
}

// GenerationEnqueuer is satisfied by repositories.TaskQueueRepository: it
// inserts the River job inside the caller's transaction.
type GenerationEnqueuer interface {
	EnqueueSarGenerationTask(ctx context.Context, tx repositories.Transaction,
		organizationId uuid.UUID, jobId, declarationId uuid.UUID, maxAttempts int) error
}

// AiAccessChecker tells whether the organization may use the AI features. It
// returns models.ForbiddenError (wrapped, English message) when not allowed.
type AiAccessChecker interface {
	CheckAiAccess(ctx context.Context, orgId uuid.UUID) error
}

// caseReviewAiAccess is what the case review uses (ai_agent.AiAgentUsecase):
// the organization feature access CaseAiAssist (license / entitlement).
type caseReviewAiAccess interface {
	HasAiCaseReviewEnabled(ctx context.Context, orgId uuid.UUID) (bool, error)
	// CheckSarGenerationConfigured refuses (SarError, code SarCodeAiNotConfigured) when the
	// server AI configuration or the prompts cannot run a generation.
	CheckSarGenerationConfigured() error
}

// AiAccessFromCaseReview adapts the case review access check to AiAccessChecker.
func AiAccessFromCaseReview(r caseReviewAiAccess) AiAccessChecker { return aiAccessAdapter{r} }

type aiAccessAdapter struct{ r caseReviewAiAccess }

func (a aiAccessAdapter) CheckAiAccess(ctx context.Context, orgId uuid.UUID) error {
	ok, err := a.r.HasAiCaseReviewEnabled(ctx, orgId)
	if err != nil {
		return errors.Wrap(err, "cannot check AI access")
	}
	if !ok {
		return models.NewSarError(models.ForbiddenError, models.SarCodeAiUnavailable, "AI generation is not available for your organization")
	}
	return a.r.CheckSarGenerationConfigured()
}

// StartGeneration starts the `generate` job of a declaration.
//
//   - same AI access check as the case review (AiAccessChecker; ForbiddenError);
//   - 409 ErrAlreadyGenerated when a `generate` job is already done (no
//     regeneration in V1); 409 models.ErrSarJobAlreadyActive when one is active;
//   - 400 when the selection is empty or the analysis is empty (the analysis is
//     written or drafted on the Inputs step, see StartAnalysis: every step of
//     the generation reads it);
//   - 400 "incomplete organization settings" listing the missing or
//     invalid paths when requiredSettingPaths(format, stored values) are not all
//     present and valid (see requiredSettingPaths for the exact rule); no job is
//     created;
//   - re-applies the org settings to the document (OriginOrgSetting,
//     core.OverwriteNonManual) so settings filled after creation are used;
//     the document is saved with a version bump only if it changed;
//   - creates the job (status pending, kind generate, created_by) and enqueues
//     it (GenerationEnqueuer) in the same transaction, under the declaration
//     row lock (GetSarDeclarationForUpdate); when the last generate job failed,
//     that job is resumed instead (same id, done tasks kept, enqueued again);
//   - an active job that is stale (no update for 2 x the job timeout, database
//     clock) is failed first, so it neither blocks nor survives the call.
func (uc *Usecase) StartGeneration(ctx context.Context, id uuid.UUID) (models.SarGenerationJob, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	if err := uc.aiAccess.CheckAiAccess(ctx, d.OrganizationId); err != nil {
		return models.SarGenerationJob{}, err
	}
	var job models.SarGenerationJob
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, locked); err != nil {
			return err
		}
		if err := requirePending(locked); err != nil {
			return err
		}
		jobs, err := uc.listJobsFailingStale(ctx, tx, id)
		if err != nil {
			return err
		}
		if hasDoneGenerate(jobs) {
			return ErrAlreadyGenerated
		}
		if hasActiveJob(jobs) {
			return models.ErrSarJobAlreadyActive
		}
		_, spec, values, err := uc.checkGenerationPreconditions(ctx, tx, locked)
		if err != nil {
			return err
		}

		// Re-apply the organization settings to the document.
		doc, err := decodeDocument(locked.Document)
		if err != nil {
			return err
		}
		before, err := json.Marshal(doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		paths := make([]string, 0, len(values))
		for p := range values {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		fills := make([]core.Fill, 0, len(paths))
		for _, p := range paths {
			fills = append(fills, core.Fill{Path: core.Path(p), Value: values[p], Origin: core.OriginOrgSetting})
		}
		logger := utils.LoggerFromContext(ctx)
		for _, r := range core.ApplyFills(spec, doc, fills, core.ApplyOptions{Overwrite: core.OverwriteNonManual}).Rejected {
			logger.WarnContext(ctx, "sar generation: org setting rejected",
				"path", string(r.Fill.Path), "code", r.Issue.Code)
		}
		after, err := json.Marshal(doc)
		if err != nil {
			return errors.Wrap(err, "cannot encode declaration document")
		}
		if !bytes.Equal(before, after) {
			if _, err := uc.repository.UpdateSarDeclarationDocument(ctx, tx, id, locked.Version, after,
				locked.Analysis, locked.ExtraInfo); err != nil {
				return err
			}
		}

		// A failed generation is resumed, never replaced: a new job would not
		// know the tasks already done (placement included) and would replay them.
		if failed, ok := lastFailedGenerate(jobs); ok {
			job, err = uc.resumeLocked(ctx, tx, locked, failed.Id)
			return err
		}
		job, err = uc.createAndEnqueue(ctx, tx, locked, models.SarJobKindGenerate)
		return err
	})
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	return job, nil
}

// checkGenerationPreconditions applies, under the declaration lock, what a
// generation needs: a non-empty selection, an analysis and complete, valid
// organization settings. StartGeneration and ResumeJob (generate jobs)
// share it. It returns the format, its spec and the settings values.
func (uc *Usecase) checkGenerationPreconditions(ctx context.Context, tx repositories.Transaction,
	locked models.SarDeclaration,
) (core.Format, *core.Spec, map[string]string, error) {
	// Every failed precondition is reported at once, as issues the front maps
	// (selection, one per missing or invalid setting path).
	var issues []core.Issue
	selection, err := uc.selectionRepo.ListSarSelection(ctx, tx, locked.Id)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(selection) == 0 {
		issues = append(issues, core.Issue{
			Path: PreconditionSelectionPath, Code: CodePreconditionSelectionEmpty, Severity: core.SeverityBlocking,
			Message: "the selection is empty: select objects before generating",
		})
	}
	if locked.AnalystText() == "" {
		issues = append(issues, core.Issue{
			Path: PreconditionAnalysisPath, Code: CodePreconditionAnalysisEmpty, Severity: core.SeverityBlocking,
			Message: "the analysis is empty: write or generate it before generating",
		})
	}
	format, err := uc.formatOf(locked)
	if err != nil {
		return nil, nil, nil, err
	}
	spec := format.Spec()
	settings, err := uc.repository.GetSarOrgFormatSettings(ctx, tx, locked.OrganizationId, format.Key().Family)
	if err != nil {
		return nil, nil, nil, err
	}
	values := map[string]string{}
	if settings != nil {
		values = settings.Values
	}
	ready := settingsReadiness(format, values)
	for _, p := range ready.Missing {
		issues = append(issues, core.Issue{
			Path: p, Code: CodePreconditionSettingMissing, Severity: core.SeverityBlocking,
			Message: "missing organization setting",
		})
	}
	for _, p := range ready.Invalid {
		issues = append(issues, core.Issue{
			Path: p, Code: CodePreconditionSettingInvalid, Severity: core.SeverityBlocking,
			Message: "invalid organization setting",
		})
	}
	if len(issues) > 0 {
		return nil, nil, nil, &IssuesError{
			code: models.SarCodeGenerationPrecondition, issues: issues, message: preconditionMessage(issues),
		}
	}
	return format, spec, values, nil
}

// createAndEnqueue inserts a pending job and enqueues it, in tx.
func (uc *Usecase) createAndEnqueue(ctx context.Context, tx repositories.Transaction,
	d models.SarDeclaration, kind models.SarJobKind,
) (models.SarGenerationJob, error) {
	j := models.SarGenerationJob{
		Id: pure_utils.NewId(), DeclarationId: d.Id, Kind: kind,
		Status: models.SarJobStatusPending, CreatedBy: actorId(ctx),
	}
	if err := uc.generation.CreateSarGenerationJob(ctx, tx, j); err != nil {
		return models.SarGenerationJob{}, err
	}
	if err := uc.enqueuer.EnqueueSarGenerationTask(ctx, tx, d.OrganizationId, j.Id, d.Id, GenerationMaxAttempts); err != nil {
		return models.SarGenerationJob{}, errors.Wrap(err, "cannot enqueue generation job")
	}
	return uc.generation.GetSarGenerationJob(ctx, tx, j.Id)
}

func hasActiveJob(jobs []models.SarGenerationJob) bool {
	return slices.ContainsFunc(jobs, func(j models.SarGenerationJob) bool { return isActiveJob(j.Status) })
}

func isActiveJob(s models.SarJobStatus) bool {
	return s == models.SarJobStatusPending || s == models.SarJobStatusRunning
}

// lastFailedGenerate returns the most recent failed generate job (jobs are
// newest first).
func lastFailedGenerate(jobs []models.SarGenerationJob) (models.SarGenerationJob, bool) {
	for _, j := range jobs {
		if j.Kind == models.SarJobKindGenerate && j.Status == models.SarJobStatusFailed {
			return j, true
		}
	}
	return models.SarGenerationJob{}, false
}

// staleJobMessage is the public error of a job failed for staleness.
const staleJobMessage = "the generation stopped responding and was halted; you can restart it"

// listJobsFailingStale fails the stale active jobs of the declaration (SQL,
// database clock), then lists its jobs. Called inside the writers'
// transactions after the declaration row lock.
func (uc *Usecase) listJobsFailingStale(ctx context.Context, exec repositories.Executor,
	declarationId uuid.UUID,
) ([]models.SarGenerationJob, error) {
	if _, err := uc.generation.FailStaleSarGenerationJobs(ctx, exec, declarationId,
		uc.staleAfter(), staleJobMessage); err != nil {
		return nil, err
	}
	return uc.generation.ListSarGenerationJobs(ctx, exec, declarationId)
}

// hasGeneratedTask tells whether a generate job of the declaration has written
// to the document (a done task whose output changed it): its results exist and
// the selection must not change any more. A done task that wrote nothing, such
// as the understanding step, does not count.
func (uc *Usecase) hasGeneratedTask(ctx context.Context, exec repositories.Executor,
	jobs []models.SarGenerationJob,
) (bool, error) {
	for _, j := range jobs {
		if j.Kind != models.SarJobKindGenerate {
			continue
		}
		wrote, err := uc.generation.SarGenerationJobWroteToDocument(ctx, exec, j.Id)
		if err != nil {
			return false, err
		}
		if wrote {
			return true, nil
		}
	}
	return false, nil
}

// selectionFrozen tells whether the selection can never change again: a
// generate job is done, or one wrote to the document. An active job only locks
// it for now (ErrGenerationInProgress).
func (uc *Usecase) selectionFrozen(ctx context.Context, exec repositories.Executor,
	jobs []models.SarGenerationJob,
) (bool, error) {
	if hasDoneGenerate(jobs) {
		return true, nil
	}
	return uc.hasGeneratedTask(ctx, exec, jobs)
}

// refuseIfSelectionFrozen is the read-only, lock-free pre-check of the selection
// freeze: it only refuses what is already certain. The authoritative check
// stays in the transaction.
func (uc *Usecase) refuseIfSelectionFrozen(ctx context.Context, exec repositories.Executor, id uuid.UUID) error {
	jobs, err := uc.generation.ListSarGenerationJobs(ctx, exec, id)
	if err != nil {
		return err
	}
	frozen, err := uc.selectionFrozen(ctx, exec, jobs)
	if err != nil {
		return err
	}
	if frozen {
		return ErrSelectionFrozen
	}
	return nil
}

func hasDoneGenerate(jobs []models.SarGenerationJob) bool {
	return slices.ContainsFunc(jobs, func(j models.SarGenerationJob) bool {
		return j.Kind == models.SarJobKindGenerate && j.Status == models.SarJobStatusDone
	})
}

// staleAfter: an active job with no update for this long is presumed lost.
func (uc *Usecase) staleAfter() time.Duration { return 2 * uc.jobTimeout }

// isStale: pending (River job lost before any worker took it) or running
// (worker dead) with no update for more than 2 x the job timeout.
func (uc *Usecase) isStale(j models.SarGenerationJob) bool {
	return uc.isStaleAt(j, uc.now())
}

// isStaleAt is isStale at a given instant: a response that judges several
// fields of the same job reads the clock once.
func (uc *Usecase) isStaleAt(j models.SarGenerationJob, now time.Time) bool {
	return isActiveJob(j.Status) && now.Sub(j.UpdatedAt) > uc.staleAfter()
}

// GetJob returns the progress of a job. Access is checked through the job's
// declaration (loadDeclaration); another organization -> ForbiddenError.
func (uc *Usecase) GetJob(ctx context.Context, jobId uuid.UUID) (core.JobState, error) {
	exec := uc.executorFactory.NewExecutor()
	job, err := uc.generation.GetSarGenerationJob(ctx, exec, jobId)
	if err != nil {
		return core.JobState{}, err
	}
	if _, err := uc.loadDeclaration(ctx, exec, job.DeclarationId); err != nil {
		return core.JobState{}, err
	}
	tasks, err := uc.generation.ListSarGenerationTaskSummaries(ctx, exec, jobId)
	if err != nil {
		return core.JobState{}, err
	}
	st := core.JobState{Job: job, Total: len(tasks), Attempt: job.Attempt, MaxAttempts: GenerationMaxAttempts}
	// The most recently failed task (by finished_at; creation order breaks ties).
	lastTaskErr, lastTaskAt := "", time.Time{}
	for _, t := range tasks {
		st.Tasks = append(st.Tasks, core.TaskSummary{
			Id: t.Id, Kind: t.Kind, TargetPath: t.TargetPath, Status: t.Status,
			Attempts: t.Attempts, Error: t.Error, StartedAt: t.StartedAt, FinishedAt: t.FinishedAt,
		})
		if t.Status == models.SarJobStatusDone {
			st.Done++
		}
		if t.Status == models.SarJobStatusFailed && t.Error != "" {
			var at time.Time
			if t.FinishedAt != nil {
				at = *t.FinishedAt
			}
			if lastTaskErr == "" || !at.Before(lastTaskAt) {
				lastTaskErr, lastTaskAt = t.Error, at
			}
		}
	}
	st.LastError = job.Error
	if uc.isStale(job) {
		st.Job.Status = models.SarJobStatusFailed
		if st.LastError == "" {
			st.LastError = "the generation stopped responding"
		}
	}
	if st.LastError == "" {
		st.LastError = lastTaskErr
	}
	return st, nil
}

// ResumeJob puts a job back to pending and re-enqueues it (same transaction),
// only when it is `failed`, or `pending`/`running` with no update (job
// updated_at) for more than 2 x the job timeout (Deps.JobTimeout); otherwise
// 409. The transition is guarded again in SQL (database clock). Same AI
// access check as StartGeneration. A failed job whose declaration already has
// another active job conflicts (models.ErrSarJobAlreadyActive).
func (uc *Usecase) ResumeJob(ctx context.Context, jobId uuid.UUID) (models.SarGenerationJob, error) {
	exec := uc.executorFactory.NewExecutor()
	job, err := uc.generation.GetSarGenerationJob(ctx, exec, jobId)
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	d, err := uc.loadDeclaration(ctx, exec, job.DeclarationId)
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	if err := uc.aiAccess.CheckAiAccess(ctx, d.OrganizationId); err != nil {
		return models.SarGenerationJob{}, err
	}
	var out models.SarGenerationJob
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, d.Id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, locked); err != nil {
			return err
		}
		if err := requirePending(locked); err != nil {
			return err
		}
		cur, err := uc.generation.GetSarGenerationJob(ctx, tx, jobId)
		if err != nil {
			return err
		}
		if cur.Status != models.SarJobStatusFailed && !uc.isStale(cur) {
			return models.NewSarError(models.ConflictError, models.SarCodeGenerationNotRelaunchable, "this generation cannot be restarted")
		}
		if cur.Kind == models.SarJobKindAnalysis {
			// Same refusals as StartAnalysis, the replacement of a drafted
			// analysis included: it was confirmed when the job started.
			if _, err := uc.checkAnalysisPreconditions(ctx, tx, locked, true); err != nil {
				return err
			}
		}
		if cur.Kind == models.SarJobKindGenerate {
			jobs, err := uc.generation.ListSarGenerationJobs(ctx, tx, d.Id)
			if err != nil {
				return err
			}
			if hasDoneGenerate(jobs) {
				return ErrAlreadyGenerated
			}
			// Same preconditions as StartGeneration: the selection of a failed
			// job may have changed (even emptied) since it failed.
			if _, _, _, err := uc.checkGenerationPreconditions(ctx, tx, locked); err != nil {
				return err
			}
		}
		out, err = uc.resumeLocked(ctx, tx, locked, jobId)
		return err
	})
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	return out, nil
}

// resumeLocked puts the job back to pending (SQL-guarded) and enqueues it, in
// tx, under the declaration row lock.
//
// A stale job may still have its River job queued (workers down, busy queue):
// the River job is unique per generation job, so that one runs the job and no
// second run starts next to it. Known limit: a resume in the instant the River
// job of a failed run is finishing is skipped as a duplicate; the job then
// shows as stale after 2 x timeout and can be resumed again.
func (uc *Usecase) resumeLocked(ctx context.Context, tx repositories.Transaction,
	locked models.SarDeclaration, jobId uuid.UUID,
) (models.SarGenerationJob, error) {
	ok, err := uc.generation.ResumeSarGenerationJob(ctx, tx, jobId, uc.staleAfter())
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	if !ok {
		return models.SarGenerationJob{}, models.NewSarError(models.ConflictError, models.SarCodeGenerationNotRelaunchable, "this generation cannot be restarted")
	}
	if err := uc.enqueuer.EnqueueSarGenerationTask(ctx, tx, locked.OrganizationId, jobId, locked.Id, GenerationMaxAttempts); err != nil {
		return models.SarGenerationJob{}, errors.Wrap(err, "cannot enqueue generation job")
	}
	return uc.generation.GetSarGenerationJob(ctx, tx, jobId)
}

// StartAnalysis starts an `analysis` job: the Case Agent drafts the Analysis
// section of the structured context from the case data alone (case context,
// selected and context-only objects, extra information), and stores it, to
// review, before the generation reads it.
//
//   - same AI access check as StartGeneration;
//   - the SAR must be Pending; 409 models.ErrSarJobAlreadyActive when a job is
//     active (a stale one is failed first); 409 ErrSelectionFrozen once the
//     draft is generated (the analysis then belongs to Draft & edit);
//   - 400 sar_generation_preconditions when the selection is empty;
//   - 409 sar_analysis_human_written when the analysis holds text the analyst
//     wrote: it is never replaced (the analyst empties it first);
//   - 409 sar_analysis_overwrite_unconfirmed when it holds text the Case Agent
//     drafted and overwrite is false;
//   - the job is created and enqueued in the same transaction, under the
//     declaration row lock. It does not write the document now: the version
//     changes when the job stores the analysis.
func (uc *Usecase) StartAnalysis(ctx context.Context, id uuid.UUID, overwrite bool) (models.SarGenerationJob, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	if err := uc.aiAccess.CheckAiAccess(ctx, d.OrganizationId); err != nil {
		return models.SarGenerationJob{}, err
	}
	var job models.SarGenerationJob
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, locked); err != nil {
			return err
		}
		if err := requirePending(locked); err != nil {
			return err
		}
		jobs, err := uc.listJobsFailingStale(ctx, tx, id)
		if err != nil {
			return err
		}
		if hasActiveJob(jobs) {
			return models.ErrSarJobAlreadyActive
		}
		if _, err := uc.checkAnalysisPreconditions(ctx, tx, locked, overwrite); err != nil {
			return err
		}
		job, err = uc.createAndEnqueue(ctx, tx, locked, models.SarJobKindAnalysis)
		return err
	})
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	return job, nil
}

// checkAnalysisPreconditions applies, under the declaration lock, what an
// analysis job needs (see StartAnalysis); it returns the format.
func (uc *Usecase) checkAnalysisPreconditions(ctx context.Context, tx repositories.Transaction,
	locked models.SarDeclaration, overwrite bool,
) (core.Format, error) {
	jobs, err := uc.generation.ListSarGenerationJobs(ctx, tx, locked.Id)
	if err != nil {
		return nil, err
	}
	frozen, err := uc.selectionFrozen(ctx, tx, jobs)
	if err != nil {
		return nil, err
	}
	if frozen {
		return nil, ErrSelectionFrozen
	}
	selection, err := uc.selectionRepo.ListSarSelection(ctx, tx, locked.Id)
	if err != nil {
		return nil, err
	}
	if len(selection) == 0 {
		return nil, &IssuesError{
			code: models.SarCodeGenerationPrecondition,
			issues: []core.Issue{{
				Path: PreconditionSelectionPath, Code: CodePreconditionSelectionEmpty, Severity: core.SeverityBlocking,
				Message: "the selection is empty: select objects before generating the analysis",
			}},
			message: "the selection is empty: select objects before generating the analysis",
		}
	}
	format, err := uc.formatOf(locked)
	if err != nil {
		return nil, err
	}
	doc, err := decodeDocument(locked.Document)
	if err != nil {
		return nil, err
	}
	sc := core.EffectiveStructuredContext(locked, doc, format.Spec())
	switch {
	case core.AnalysisHumanWritten(sc):
		return nil, ErrAnalysisHumanWritten
	case strings.TrimSpace(sc.Analysis.Text) != "" && !overwrite:
		return nil, ErrAnalysisOverwriteUnconfirmed
	}
	return format, nil
}

// StartReview starts a `review` job (the format plans only the `review` task,
// PlanState.JobKind == models.SarJobKindReview). Same AI access check; 409
// sar_not_generated "no finished generation" when the declaration has no done
// `generate` job; allowed any number of times; never writes the document (the
// version does not change). Job and enqueue in the same transaction.
func (uc *Usecase) StartReview(ctx context.Context, id uuid.UUID) (models.SarGenerationJob, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	if err := uc.aiAccess.CheckAiAccess(ctx, d.OrganizationId); err != nil {
		return models.SarGenerationJob{}, err
	}
	var job models.SarGenerationJob
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, locked); err != nil {
			return err
		}
		if err := requirePending(locked); err != nil {
			return err
		}
		jobs, err := uc.listJobsFailingStale(ctx, tx, id)
		if err != nil {
			return err
		}
		if hasActiveJob(jobs) {
			return models.ErrSarJobAlreadyActive
		}
		if !hasDoneGenerate(jobs) {
			return models.NewSarError(models.ConflictError, models.SarCodeNotGenerated, "no finished generation: run the generation first")
		}
		job, err = uc.createAndEnqueue(ctx, tx, locked, models.SarJobKindReview)
		return err
	})
	if err != nil {
		return models.SarGenerationJob{}, err
	}
	return job, nil
}

// requireNoActiveJob returns ErrGenerationInProgress while a job of the
// declaration is pending or running. A stale job (no update for 2 x the job
// timeout, database clock) is failed first, so a lost job never locks the
// declaration. Called inside the writers' transactions after the row lock.
func (uc *Usecase) requireNoActiveJob(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) error {
	jobs, err := uc.listJobsFailingStale(ctx, exec, declarationId)
	if err != nil {
		return err
	}
	if hasActiveJob(jobs) {
		return ErrGenerationInProgress
	}
	return nil
}

// requiredSettingPaths returns the organization setting paths that must be
// filled and valid before a generation starts, sorted.
//
// Rule (generic, spec-driven): walk every NatureSetting field leaf outside a
// repeatable container; the leaf is required when its own Min >= 1 AND every
// ancestor group is "present", i.e. the group has Min >= 1 or at least one
// non-blank stored setting value lives under it (a filled value shows the
// organization chose to fill that optional group; then its mandatory leaves are
// required; a blank value, as a settings form may send, does not).
// PLUS the paths of Format.RequiredSettings().
//
// A format whose spec leaves a group optional but always needs it lists the
// paths through Format.RequiredSettings (the optional group is then not
// detected by the generic rule above).
func requiredSettingPaths(format core.Format, values map[string]string) []core.Path {
	spec := format.Spec()
	seen := map[core.Path]bool{}
	hasValueUnder := func(group string) bool {
		for p, v := range values {
			if strings.HasPrefix(p, group+".") && strings.TrimSpace(v) != "" {
				return true
			}
		}
		return false
	}
	var walk func(n *core.Node, groupsPresent bool)
	walk = func(n *core.Node, groupsPresent bool) {
		if n == nil || strings.Contains(n.Template, "[]") {
			return
		}
		switch n.Kind {
		case core.NodeField:
			if groupsPresent && n.EffectiveNature() == core.NatureSetting && n.Min >= 1 {
				seen[core.Path(n.Template)] = true
			}
		case core.NodeGroup:
			present := groupsPresent && (n.Template == "" || n.Min >= 1 || hasValueUnder(n.Template))
			for _, c := range n.Children {
				walk(c, present)
			}
		}
	}
	walk(spec.Root, true)
	for _, p := range format.RequiredSettings() {
		seen[p] = true
	}
	out := make([]core.Path, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// preconditionMessage is the analyst sentence of a refused generation: no
// technical path, the issues carry them.
func preconditionMessage(issues []core.Issue) string {
	var parts []string
	settings := 0
	for _, i := range issues {
		switch i.Code {
		case CodePreconditionSelectionEmpty:
			parts = append(parts, "the selection is empty")
		case CodePreconditionAnalysisEmpty:
			parts = append(parts, "the analysis is empty")
		default:
			settings++
		}
	}
	switch {
	case settings == 1:
		parts = append(parts, "1 missing or invalid setting")
	case settings > 1:
		parts = append(parts, fmt.Sprintf("%d missing or invalid settings", settings))
	}
	return "generation is impossible: " + strings.Join(parts, "; ")
}
