package utils

import (
	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"

	"github.com/cockroachdb/errors"
)

func EnforceOrganizationAccess(creds models.Credentials, organizationId uuid.UUID) error {
	if creds.HasPermission(models.ANY_ORGANIZATION_ID_IN_CONTEXT) {
		return nil
	}

	if err := EnforceOrganizationMembership(creds, organizationId); err != nil {
		return err
	}

	if !creds.HasActiveBinding() {
		return errors.Wrapf(models.ForbiddenError, "no active role binding grants access to organization %s", organizationId)
	}

	return nil
}

// EnforceOrganizationMembership only checks that the credentials belong to the
// organization, regardless of whether their role bindings are active for this
// request. It must only guard information needed before access is granted.
func EnforceOrganizationMembership(creds models.Credentials, organizationId uuid.UUID) error {
	if creds.HasPermission(models.ANY_ORGANIZATION_ID_IN_CONTEXT) {
		return nil
	}

	if organizationId == uuid.Nil {
		return errors.New("Empty organization Id passed to EnforceOrganizationAccess")
	}

	if creds.OrganizationId == uuid.Nil {
		return errors.Wrap(models.ForbiddenError, "credentials does not grant access to any organization")
	}

	if creds.OrganizationId != organizationId {
		return errors.Wrapf(models.OtherOrganizationError, "credentials does not grant access to organization %s", organizationId)
	}

	return nil
}
