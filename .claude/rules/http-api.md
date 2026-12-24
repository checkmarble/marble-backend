---
paths:
  - "api/**/*.go"
  - "pubapi/**"
  - "dto/**/*.go"
---

# HTTP API

- Bind errors go opposite ways. In `api/`: `presentError(ctx, c, errors.Join(models.BadParameterError, err)); return`; given the raw error, malformed JSON or a bad uuid is a 500 and a Sentry event. In `pubapi/`: pass the raw error to `WithError`, which switches on its concrete type; wrapped, it is a 500, or a 400 without a message. Even raw, a malformed number or bool in a query (`?limit=abc`) and truncated JSON are 500s there.
- Errors are mapped twice, in `api/present_error.go` and in `WithError` (`pubapi/types/response.go`): a new base error needs a case in both. `UnAuthorizedError`, `MissingLicenseEntitlementError`, `MissingRequirementError` and `LLMRateLimitedError` have none in the public one and come out as 500.
- The internal API shows the client the wrap chain, the public API only `errors.WithDetail` texts. In a usecase both reach: `errors.WithDetail(errors.Wrap(models.BadParameterError, msg), msg)`. Keep SQL, provider responses and other tenants' data out of both.
- Only `binding:"…"` rules run (`validate:"…"` is ignored); start an optional field's rules with `omitempty`, and check a `pure_utils.Null` field by hand, since the validator cannot read inside it. Type IDs as `string` with `binding:"uuid"` and parse them after: a `uuid.UUID` field answers 500 to a malformed ID in a public body, and rejects every value in a query struct. `types.DateTime` parses query parameters, not JSON bodies.
- Register internal routes on `router`, the group that carries every access check, not on `authenticated` or `r` (inside an `infra.RouteWithFeatureFlag` callback, `r` is a sub-group of the one you passed, which also checks the flag).
- `tom` answers 408 after 5 s, but what the handler already committed stays. Use `timeoutMiddleware(conf.BatchTimeout)` (55 s) when it waits on an LLM or a screening provider or writes item by item, and a River job for anything longer. The timeout middleware buffers the response, so a streamed route goes without it.
- An upload route sets its own body limit: `limits.RequestSizeLimiter` in `api/` and `http.MaxBytesReader` in `pubapi/` (`HandleCreateCaseFile`), where the former ends in a 500.
- A public v1 route is registered twice in `pubapi/v1/routes.go`, in `Routes` and under `// Graduated` in `BetaRoutes` (a beta-only one just there, under `// v1beta only`), and documented by hand in the same change, in whichever file of `pubapi/openapi/` holds the path. No check compares them, and releases publish these files to customers.
- `pubapi/v1/dto` structs are also the webhook payload: add fields, but never rename or remove one, or switch it between `null` and omitted.
- In `pubapi/`, errors go through `WithError`: `NewErrorResponse().Serve(c, status)` ignores `status` and answers 200.
