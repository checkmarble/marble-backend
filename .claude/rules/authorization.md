---
paths:
  - "usecases/**/*.go"
  - "api/**/*.go"
  - "pubapi/**/*.go"
---

# Authorization

- IDs that are easy to forget: list filters (`assigned_user_id`), each item of a bulk update, optional references (`escalation_inbox_id`), and IDs copied into River job args (check before enqueueing).
- Authorizing the parent does not authorize the child. For `/parents/:id/children/:childId`, load the child and compare its foreign key with the authorized parent (`review.CaseId == case.Id`), or put both IDs in the WHERE clause.
- Open the `enforceSecurity` method you call and read what it checks: a permission, a membership and the organization are three different things. If the organization is not one of them, compare `resource.OrganizationId` yourself.
- A new enforcer method returns `errors.Join(e.Permission(models.X), e.ReadOrganization(resource.OrganizationId))`, with a write permission for a write: `ReadOrganization` alone lets a Viewer modify data. Test a permission, not `HasRole(models.ADMIN)`, which refuses custom roles.
- A customer's own Admin passes both of those checks on their org. What only Marble staff may see or change (environment, quotas, database internals) needs its own check, like `EditOrganizationRestrictedSettings`.
- For Marble admins and in River workers, `enforceSecurity.OrgId()` and `credentials.OrganizationId` are `uuid.Nil` and `ReadOrganization` accepts any organization. Take the org from `utils.OrganizationIdFromRequest(c.Request)` in a handler, from `job.Args` in a worker, or from the resource already loaded; to prove two resources share an organization, compare their `OrganizationId` with each other (`TenantId` groups several organizations).
- `user.OrganizationId` is only the user's home organization. A user ID from input belongs to an org if `ListOrganizationGrantsByUser` returns a grant on it, as in `CreateInboxUser` (`usecases/inboxes/inbox_users.go`).
- The caller is not always a person: `enforceSecurity.UserId()` can be nil. Handle it, and return `models.ForbiddenError` where a human is required.
- In a usecase reached from `pubapi/`, a foreign ID must look like a missing one: compare `OrganizationId` first and return `models.NotFoundError`, with the same `errors.WithDetail` text as the miss, since the client sees it (`createCaseTag`). The enforcer's `ForbiddenError`, a 403, is for a missing permission only.
