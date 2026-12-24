---
paths:
  - "usecases/worker_jobs/**"
  - "usecases/**/worker_*.go"
  - "usecases/**/*_job.go"
  - "usecases/**/*worker.go"
  - "usecases/ai_agent/async_*.go"
  - "usecases/ingestion_usecase.go"
  - "usecases/scoring/scoring_jobs/**"
  - "usecases/metrics_collection/**"
  - "usecases/task_queue*.go"
  - "repositories/task_queue_repository.go"
  - "models/river_job.go"
  - "jobs/**"
  - "cmd/worker.go"
---

# River jobs

Adding a job or a queue: follow `.claude/skills/backend-developer/SKILL.md`, a forgotten registration is silent.

- Workers run as SYSTEM, without an org, even on an org queue. Call only usecase methods that take the org as a parameter; pass `job.Args.OrgId` and compare a loaded row's org with it. Older args lack it: use the loaded row's org.
- Recover a panic in `Work` into the returned error, as `recoverEvaluationPanic` does, so that the job is retried.
- In a loop over organizations, one failure must not stop the others: call `utils.LogAndReportSentryError` on each and go on, then return the joined error. The joined error alone never reaches Sentry if one of them is a timeout.
- Declare `Timeout`: the default is 1 minute. Timeouts and cancellations never reach Sentry; when a timeout must, return `errors.Wrap(errors.Handled(err), "…")`. Never do that to a cancellation: River would count a deploy as a failed attempt.
- A deploy cancels running jobs after 5 s, so `Work` must be safe to restart. Record a failure outside the transaction whose error you return, on `context.WithTimeout(context.WithoutCancel(ctx), …)`, as `failAttempt` does in `usecases/ingestion_usecase.go`.
- `UniqueOpts` drops a duplicate with a nil error, and by default a job completed in the last 24 h counts as one. For repeatable work set `ByState` without `completed` (`EnqueueScreeningHitSuggestionTask`) or a `ByPeriod`. A running job always counts as a duplicate too, so a change made while it works is dropped: a job that recomputes looks for newer changes before it ends. Without `ByArgs`, jobs with different args are duplicates. In a batch, remove equal keys yourself, then use `InsertManyTx` (`EnqueueManyTriggerScoreComputation`): two in one batch fail it, and any conflict fails `InsertManyFastTx`.
- Args are stored, sent to Sentry, and decoded by the next release: pass IDs, not customer data, and handle the zero value of a new field.
- A returned error is retried after attempt⁴ seconds, hours by the tenth: give a resumable job a capped `NextRetry` (`BatchExecutionCoordinatorWorker`). To wait for a provider or another job, return `river.JobSnooze`, which uses no attempt. `river.JobCancel(err)` is for a failure no retry can fix, and is reported to Sentry. For an expected end, log and return nil.
- In a deferred unlock, log the error; assigning it to the named return turns every failure into a success.
