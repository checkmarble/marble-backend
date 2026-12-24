---
paths:
  - "repositories/migrations/**"
  - "repositories/dbmodels/**"
---

# Migrations

CI replays them in order, as a superuser, on an empty database. Existing rows, locks, rollbacks, the previous release and customers' database roles are yours to check.

- Try a migration on a throwaway database: `mise exec -- env -u CLOUDSQL_CONNECTION_NAME PG_CONNECTION_STRING=<its address> go run . --migrations` (a Cloud SQL name overrides the address). With the variable before `mise`, or with `PG_HOSTNAME` and `PG_PORT`, the address in `.env` wins and the migration runs on the developer's own database.
- A deploy migrates first, then replaces server, analytics server and worker: the previous release serves on the new schema. Drop or rename a column only in a release after the code stopped using it (grep SQL strings too, not just the Db struct). Give a new NOT NULL column a DEFAULT, or a trigger when its value depends on the row: the previous release still inserts without it. Without a DEFAULT, add the column to `pubapi/tests/fixtures/` too, which load with triggers disabled. Before adding a column, `grep -niE 'returning \*|\.\*'` the table's queries in `repositories/`: those fail in the previous release, so listing their columns has to ship one release earlier. Tell the user.
- Self-hosted customers jump several releases at once: a migration that needs clean data does its own backfill or dedup in SQL, even if earlier code already did it.
- A file is one transaction and holds its locks to the end. On a table that gains rows with each decision, record, score or event (`decisions`, `decision_rules`, `screenings`, `screening_matches`, `continuous_screenings`, `scoring_scores`, `cases`, `case_events`, `audit.audit_events`, `webhook_events_v2`…), put the ALTER, the backfill and `VALIDATE CONSTRAINT` in separate files; on other tables, reviewers want these three in one.
- Index a populated table in its own `-- +goose NO TRANSACTION` file: `drop index concurrently if exists x;` then `create index concurrently x …`, as in `20261209100000_screening_review_indexes.sql`. The more common `create index concurrently if not exists` keeps an INVALID index after an interrupted build. To replace an index, create the new one under a new name before dropping the old one.
- A new value of a Go enum stored in a column also needs its CHECK or Postgres enum extended: grep the column in the migrations, under the table's old name too (`sanction_check_matches_status_check` guards `screening_matches.status`). Drop the constraint by its real name, without `if exists`, so that a wrong name fails in CI.
- Customers migrate as a non-superuser: no `ALTER DATABASE`, `CREATE ROLE`, `ALTER EXTENSION` or `DROP EXTENSION`, and no schema on extension functions (`marble.uuid_generate_v4()`).
- Audit is opt-in and nothing reports a missing one: a table users edit gets `create trigger audit after insert or update or delete on … for each row execute function global_audit()`. It needs a uuid `id`, and copies the whole row: strip a secret column by redefining the function from its latest version.
- A foreign key to `organizations` takes `on delete cascade` (deleting an org is a plain DELETE). One from decisions, screenings, cases or rules to configuration must not cascade: history outlives configuration.
- Down runs on rows the new version wrote: first delete or convert those the old constraint rejects, never into a more trusted state.
- `active_grants` is a frozen `select * from grants`: recreate it in the migration that adds a column to `grants`.
