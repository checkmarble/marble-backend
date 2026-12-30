---
paths:
  - "**/*.go"
---

# Go

- At most one `%w` per `errors.Errorf` (cockroachdb): with two, `errors.Is` matches neither and the intended 4xx is a 500. To give a cause a status, `errors.Join(models.BadParameterError, err)`; the internal API shows that text to the client, so keep SQL, provider responses and other tenants' data out of it.
- Return repository errors as they are, or wrapped with context. `errors.Wrap(models.NotFoundError, err.Error())` turns a database outage into a 404 nobody sees.
- Don't log an error you return. Where an unexpected one stops (`continue`, a goroutine, `return nil`), call `utils.LogAndReportSentryError`: `logger.ErrorContext` does not reach Sentry.
- A panic in a goroutine kills the process for every organization; gin and River only recover their own. Start it with `defer utils.RecoverAndReportSentryError(ctx, "name")`, deferred directly, and if it returns an error, recover into that error instead.
- `cmd/server.go` and `cmd/worker.go` each read the environment and build their own config and `With…` options. Add a setting to both unless a single process uses it: the other one silently runs on the zero value.
- A new value of a Go enum that is stored (a case or match status, an outcome) also needs a migration that extends its CHECK or Postgres enum; tests with mocks pass without it. See `.claude/rules/migrations.md`.
- Fetch a URL a customer can set only with a client that has a timeout and checks the IP when it dials (`net.Dialer.Control`). Checking the URL beforehand is not enough: DNS can change before the connection.
