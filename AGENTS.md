# Marble Backend

Go monolith: one binary whose components (`--server`, `--worker`, `--analytics`, `--migrations`) share the Marble Postgres. The checks are the spec: on stop, a hook formats the Go files you changed, then runs golangci-lint, `go mod tidy -diff` and a migration-order check; CI adds `go test ./...` and a licence allowlist. Fix what they report; don't work around them.

- `api/` serves our web app and `pubapi/` customers; both call `usecases/`, which call `repositories/`.
- Much of the code predates the rules below. Where a rule and the neighbouring code disagree, follow the rule, and leave the old code alone unless asked.
- `mocks/` is hand-written: there is no generator to run. Compile with `go vet ./...`, which includes the tests; `go build .` leaves a binary git does not ignore.
- `integration_test` and `pubapi/tests` need Docker. Without it: `go test $(go list ./... | grep -vE '/integration_test$|/pubapi/tests$')`.
- Run `mise exec -- go run . --migrations --server` and, for anything asynchronous, `mise exec -- go run . --worker` in a second process. mise loads `.env`; the binary does not.
- What no check catches lives in path-scoped `.claude/rules/*.md`, which Claude loads automatically. Other agents read the matching file before editing, and the matching `.claude/skills/*/SKILL.md` before a change that spans files.

## Tenant isolation

Every resource whose ID comes from a body, query or URL, secondary IDs included (`inbox_id`, `tag_id`, `scenario_id`), is fetched in the usecase and its `OrganizationId` checked before use: assume that `Get*ById` and `List*ByIds` in `repositories/` do not filter by organization. A user ID is checked by the user's grants, not by their home organization. The traps are in `.claude/rules/authorization.md`; `/auth-review` audits a diff.

## Contracts outside this repo

The web app's client is generated from hand-written specs in `marble-frontend`, `packages/marble-api/openapis/` (a new core route also needs its `$ref` in `marblecore-api.yaml`). Nothing compares them with this code: when an internal route, parameter or `dto/` field changes, tell the user which file there must follow.
