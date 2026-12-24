# Marble Backend

Go monolith: one binary whose components (`--server`, `--worker`, `--analytics`, `--migrations`) share the Marble Postgres. The checks are the spec: on stop, a hook (it needs `jq`) formats the Go files changed during the turn, then runs golangci-lint, `go mod tidy -diff` and checks the migrations; CI adds `go test ./...` and a licence allowlist. Fix what your changes broke, without working around the check; report the rest.

- `api/` serves our web app and `pubapi/` customers; both call `usecases/`, which call `repositories/`.
- Much of the code predates the rules below. Where a rule and the neighbouring code disagree, follow the rule, and leave the old code alone unless asked.
- `mocks/` is hand-written: there is no generator to run. Compile with `go vet ./...`, which includes the tests; `go build .` leaves a binary git does not ignore.
- `integration_test` and `pubapi/tests` need Docker. Without it: `go test $(go list ./... | grep -vE '/integration_test$|/pubapi/tests$')`.
- Run `mise exec -- go run . --migrations --server` and, for anything asynchronous, `mise exec -- go run . --worker` in a second process. mise loads `.env`; the binary does not.
- Never edit, rename or delete a migration that is on `main`: databases that ran it never run it again, and CI stays green. Write a new one.
- What no check catches lives in path-scoped `.claude/rules/*.md`. Claude loads them when it opens a matching file with its tools, not when a shell command writes one: then, like other agents, read the matching file first, and the matching `.claude/skills/*/SKILL.md` before a change that spans files.

## Tenant isolation

Every resource whose ID comes from a body, query or URL, secondary IDs included (`inbox_id`, `tag_id`, `scenario_id`), is fetched in the usecase and its `OrganizationId` checked before use: assume that `Get*ById` and `List*ByIds` in `repositories/` do not filter by organization. A user ID is checked by the user's grants, not by their home organization. The traps are in `.claude/rules/authorization.md`; `/auth-review` audits a diff.

## Contracts outside this repo

The web app's client is generated from hand-written specs in `marble-frontend`, `packages/marble-api/openapis/` (a new core route also needs its `$ref` in `marblecore-api.yaml`). Nothing compares them with this code: when an internal route, parameter or `dto/` field changes, tell the user which file there must follow.
