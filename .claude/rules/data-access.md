---
paths:
  - "repositories/**/*.go"
  - "usecases/**/*.go"
---

# Data access

- The closure given to `transactionFactory.Transaction`, `TransactionInOrgSchema` or `TransactionReturnValue` runs a second time after a deadlock. Reset captured variables at its top, and keep HTTP calls, tracking events and cache invalidation after it. Use `tx` for every query in it: `NewExecutor()`, or a usecase method that calls it, writes outside the transaction.
- A client-data executor or tx (`NewClientDbExecutor`, `TransactionInOrgSchema`) can point at another database, although it shares the Marble one locally and in CI. Never join Marble and client tables, and never pass a client tx to `TaskQueueRepository.Enqueue*`. To write both, open the client tx last, inside the Marble one, as `CreateDataModelTable` does; the client tx commits first, so its write stays if the Marble commit then fails.
- `exec.Cache(ctx)` keys Redis by the org of the ctx credentials, not by your `orgId` argument. To act on another org, or on several, derive `ctx := utils.WithOrganizationInContext(ctx, orgId)` for each. `useCache=false` still reads Redis.
- The in-process LRUs (scenario iterations, data model, screening configs) stay stale on the other instances whatever you invalidate: a value that decides a write is read uncached, inside the transaction.
- Write a table that has a `global_audit()` trigger inside `Transaction`. On a pool executor, or a tx from `exec.Begin`, the audit row is lost or names someone else.
- Never `RETURNING *`, `SELECT *` or `row(t.*)`: list `dbmodels.SelectXColumn`. Scans are strict, so the next `ADD COLUMN` breaks the release still serving.
- A table or field name that comes from a formula or a request is untrusted: look it up in the data model, then quote it (`pgIdentifierWithSchema`, `pgx.Identifier.Sanitize`).
- No query inside a loop over rows: load the children of a page at once (`squirrel.Eq{"parent_id": ids}`), and open `NewClientDbExecutor` once, since each call looks up the organization. Check that the column you filter on has an index: Postgres creates none for a foreign key.
- An empty rule evaluation, screening match `Payload`, entity payload or freeform search result means "offloaded to blob storage", which happens at write time wherever `OFFLOADING_BUCKET_URL` is set, the example `.env` included. After a repository read, call the matching `OffloadedReadWriter` method (`MutateWithOffloadedDecisionRules`, `Hydrate*`); `DecisionUsecase.GetDecision` does it for rule evaluations, not for match payloads. Never filter on these columns in SQL.
- A repository filter left empty filters nothing. When the caller's result must be restricted by a value, return early if that value is empty.
- `ExecBuilder` succeeds when an UPDATE or DELETE matches no row; when a miss matters, check `RowsAffected()`. `SqlToModel` returns `models.NotFoundError`, but a raw `QueryRow().Scan` returns `pgx.ErrNoRows`, which the internal API answers with a 500: convert it.
- When a status depends on sibling rows (the last pending match closes the screening), lock the parent inside the transaction before reading them. Lock order: screening, matches, case.
- In an update, "leave unchanged" is `pure_utils.Null[T]{}`. `pure_utils.NullFromPtr(nil)` clears the stored value.
- `models.Outcome` and `models.DataType` are Go ints stored as Postgres enums: pass `.String()` to the query. pgxmock tests pass without it.
- Session advisory locks (`GetAdvisoryLock`, `GetTryAdvisoryLock`) accept any executor but hold only on a pinned one (`NewPinnedExecutor`, `NewPinnedClientDbExecutor`); in a transaction use `GetAdvisoryLockTx`.
- pgxmock only matches text, so no unit test runs SQL: cover a new query in `integration_test` or `pubapi/tests`, or say that it was never executed. CI does not run `integration_test/screening`: say so in a change to the screening flow.
