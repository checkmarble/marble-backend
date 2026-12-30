---
name: backend-developer
description: Use when adding or extending something in marble-backend that spans several files - a usecase and its endpoint, a public API route, a River job or queue, a permission, a licensed feature, an environment setting or feature flag, a webhook event, or a new field on a rule, screening config, workflow, inbox or organization.
---

# Backend changes that span files

The lists below hold the touch points that compile, pass CI and fail silently when forgotten; the compiler shows you the others. How to write each file is in the path-scoped `.claude/rules/`.

## Usecase and internal endpoint

1. Repository: the method takes a `repositories.Transaction` if it is only correct inside one, a `repositories.Executor` otherwise. A list method takes `orgId` as a mandatory argument and always filters on it.
2. Usecase: fetch, `enforceSecurity.…`, then write inside `transactionFactory.Transaction`. Factory in `usecases/usecases_with_creds.go`. Feature access is checked here, not in the handler, so that jobs and the public API get it too.
3. `dto/`: a struct and its `Adapt…`, not `gin.H`. Build slices with `pure_utils.Map`, since a nil slice is `null` for the web app. In a PATCH, `pure_utils.Null[T]` tells an absent field from a null one; `*T` cannot.
4. Test with a resource of another org.

## Public endpoint

1. Input in `pubapi/v1/params`, output in `pubapi/v1/dto`, never a `dto/` type; reuse `types.PaginationParams` and `types.DateTime`. No internal vocabulary (`stable_…`, table names) in public fields.
2. `pubapi.UsecasesWithCreds(ctx, uc)`. The `API_CLIENT` list in `models/role_permission.go` is written by hand: it needs every permission the usecase checks.
3. A licensed feature is checked in the usecase; `pubapi.CheckFeatureAccess` is for screening.
4. CI does not parse `pubapi/openapi/v1beta.yml`: after editing it, run `go run pubapi/openapi/generate.go v1beta >/dev/null`.
5. Spec in `pubapi/tests/specs/v1/`, called from `v1.go`.

## River job

1. Args and `Kind()` in `models/river_job.go`, with `OrgId` when it works for one org.
2. Enqueue method on `TaskQueueRepository` (interface, implementation, mock), taking the Marble tx that writes the row the job reads. `InsertOpts.Queue` is the org's UUID: there is no `default` queue.
3. Worker next to its feature under `usecases/`, not in `jobs/`, with `Timeout`; factory in `usecases/usecases_with_creds.go`.
4. `river.AddWorker` in `cmd/worker.go`, under the same condition as whatever enqueues it: otherwise every job fails with an unknown kind that never reaches Sentry. Add a case to `singleJobRun` in the same file.
5. Periodic, per org: `worker_jobs.NewOrgPeriodicJob`, added to `listOrgPeriodics` in `usecases/task_queue.go`. Every org gets it, so check feature access in `Work`. If a late retry next to a newer run would do harm, set `MaxAttempts: 1`.
6. Global: a `Queue…()` function in `usecases/task_queue.go`, copied into `nonOrgQueues` in `cmd/worker.go` (otherwise the queue is paused as a deleted org's), and `NewPeriodicJob` appended to `globalPeriodics`.
7. Try it once: `mise exec -- go run . --worker --worker-only=<name> --worker-args='{"org_id":"…"}'`. It exits 0 even on error: read the log.

## Permission

1. `models/permission.go`: the constant, and exactly one of `ValidPermissions` (custom roles can grant it) or `PLATFORM_PERMISSIONS`.
2. `models/role_permission.go`: the lowest native role that needs it (Viewer, Builder, Publisher, Admin inherit upwards), and `API_CLIENT` if a public endpoint checks it.
3. `packages/shared/src/permissions.ts` in `marble-frontend`.
4. Custom roles store their permissions: requiring a new one on an existing endpoint locks their holders out, unless a migration adds it to `roles.permissions`.

## Licensed feature

Grep `UserScoring|user_scoring` in `models/`, `dto/` and `repositories/`, and mirror each hit. The ones usually missed: `CreateLicense` (columns and values) and `UpdateLicense`; `AdaptLicense`; `AdaptLicenseEntitlements`; `NewFullLicense`; the `if !l.X { o.X = Restricted }` guard in `MergeWithLicenseEntitlement`, without which every unlicensed customer gets the feature, since the column defaults to `allowed`; the `redis:"…"` tag on `OrganizationFeatureAccess`, without which the cached copy reads as restricted.

## Setting or feature flag

- Environment variable: add a line to `.env.example`. Pass `utils.GetEnv` a base type and convert the result: a named type panics for the first customer who sets the variable. When renaming one, keep reading the old name.
- Feature flag: add it to `knownFeatureFlags` in `infra/feature_flags.go`, or admins cannot set it. Flags are read once at boot, and `RouteWithFeatureFlag` registers the routes only if the flag is on then.

## Field on a copied struct

Rules, screening configs, workflows, inboxes, continuous screening configs and organizations are copied field by field in several places, and a missed copy drops the field without an error. Find the copies by grepping the target literal (`CreateRuleInput{`, `UpdateScreeningConfigInput{`), not a recent field, which a stale copy lacks too:

- `CreateDraftFromScenarioIteration` (the complete reference), `CopyScenario`;
- organization export and import (`dto/org_export.go`, `usecases/org_import_usecase.go`);
- for continuous screening, `createUpdatedConfig` and `isUpdateDifferent` in `org_config.go`: a field missing from the second (nil guard and comparison) is dropped when it changes alone.

## Webhook event

The constant, `validWebhookEventTypes` and the constructor in `models/webhook.go`; the data field in both `WebhookEventData` structs (`models/`, `pubapi/v1/dto/webhooks.go`), `AdaptWebhookEventData`, and its branch in `ApiVersion()`, or a beta payload is announced as `v1`. The web app has its own list: `packages/app-builder/src/models/webhook.ts` in `marble-frontend`.
