package usecases

import (
	"context"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type tenantDomainOwnerRepository interface {
	GetTenantIdByDomain(ctx context.Context, exec repositories.Executor, domain string) (*uuid.UUID, error)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ensureEmailDomainUsableByTenant rejects emails on a domain claimed by another
// tenant. Emails are unique across tenants, so such a user would prevent the
// legitimate owner of the address from being created and from logging in.
func ensureEmailDomainUsableByTenant(
	ctx context.Context,
	exec repositories.Executor,
	repository tenantDomainOwnerRepository,
	email string,
	tenantId uuid.UUID,
) error {
	_, domain, found := strings.Cut(normalizeEmail(email), "@")
	if !found {
		return nil
	}

	ownerId, err := repository.GetTenantIdByDomain(ctx, exec, domain)
	if err != nil {
		return errors.Wrap(err, "could not look up the owner of the email domain")
	}

	if ownerId != nil && *ownerId != tenantId {
		return errors.Wrap(models.ConflictError, "this email address cannot be used in this organization")
	}

	return nil
}
