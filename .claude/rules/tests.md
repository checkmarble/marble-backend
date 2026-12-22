---
paths:
  - "**/*_test.go"
  - "mocks/**"
  - "integration_test/**"
  - "pubapi/tests/**"
---

# Tests

- Every org check gets a test where the resource belongs to another org than the caller, with a real `security.EnforceSecurityImpl` holding org-scoped credentials (`usecases/security/enforce_security_inboxes_test.go`): assert the error, and that the write mock was not called. A `mocks` enforcer returns what the test told it to, and Marble admin credentials pass every check.
- To prove a write is inside the transaction, return a `*mocks.Executor` from `NewExecutor` and a `*mocks.Transaction` through `mocks.TransactionFactory{TxMock: tx}`, and match that value, not `mock.Anything` (`CaseEntityMutationSuite`). Many suites use one mock for both, which hides the mistake.
- In a suite, assert every mock field from `TearDownTest`: testify never calls the `AssertExpectations()` helper that older suites define. Before relying on a mock to prove which org was passed, check that its method records that argument in `Called(…)`.
- pgxmock only matches text, so no unit test runs SQL. Cover a new query in `integration_test` or `pubapi/tests`, or say that it was never executed.
- `integration_test` shares one database, removed after 180 s: keep tests short, poll your own object instead of sleeping, and scope every assertion to your org. Create the org with `setupOrgAndCreds`, or its queue is never worked, and register a new job kind in `init_test.go` too.
- CI never runs `integration_test/screening`: say so in a change to the screening flow.
