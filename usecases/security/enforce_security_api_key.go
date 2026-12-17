package security

import (
	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type EnforceSecurityApiKeyImpl struct {
	EnforceSecurity
	Credentials models.Credentials
}

func (e *EnforceSecurityApiKeyImpl) ReadApiKey(apiKey models.ApiKey) error {
	return errors.Join(
		e.Permission(models.APIKEY_READ), e.ReadOrganization(apiKey.OrganizationId),
	)
}

func (e *EnforceSecurityApiKeyImpl) CreateApiKey(organizationId uuid.UUID) error {
	return errors.Join(
		e.Permission(models.APIKEY_CREATE), e.ReadOrganization(organizationId),
	)
}

// GrantRoleBindings only lets principals give an API key custom roles whose
// permissions they hold themselves.
func (e *EnforceSecurityApiKeyImpl) GrantRoleBindings(bindings []models.RoleBinding) error {
	return enforceCanGrant(e, grantedCustomRolePermissions(nil, bindings))
}

func (e *EnforceSecurityApiKeyImpl) DeleteApiKey(apiKey models.ApiKey) error {
	// For now, we don't have any specific permission for deleting an API key
	return e.CreateApiKey(apiKey.OrganizationId)
}

// CheckApiKeyTenant guards the creation of tenant-scoped API keys.
func (e *EnforceSecurityApiKeyImpl) CheckApiKeyTenant(tenantID uuid.UUID) error {
	if err := e.Permission(models.TENANT_OIDC_CONFIG_UPDATE); err != nil {
		return err
	}
	if !e.Credentials.HasRole(models.MARBLE_ADMIN) && (e.Credentials.TenantId == uuid.Nil || e.Credentials.TenantId != tenantID) {
		return models.ForbiddenError
	}
	return nil
}
