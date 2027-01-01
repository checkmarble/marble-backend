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

// personalAccessTokenOwner returns the user a personal access token would be
// owned by: only users own tokens, in organizations they have access to.
func (e *EnforceSecurityApiKeyImpl) personalAccessTokenOwner(organizationId uuid.UUID) (models.UserId, error) {
	userId := e.UserId()
	if userId == nil {
		return "", errors.Wrap(models.ForbiddenError, "only users have personal access tokens")
	}

	return models.UserId(*userId), e.ReadOrganization(organizationId)
}

func (e *EnforceSecurityApiKeyImpl) ListPersonalAccessTokens(organizationId uuid.UUID) (models.UserId, error) {
	return e.personalAccessTokenOwner(organizationId)
}

// CreatePersonalAccessToken only lets users give a token permissions they hold.
func (e *EnforceSecurityApiKeyImpl) CreatePersonalAccessToken(organizationId uuid.UUID, permissions []models.Permission) (models.UserId, error) {
	userId, err := e.personalAccessTokenOwner(organizationId)
	if err != nil {
		return "", err
	}

	return userId, e.Permissions(permissions)
}

// UpdatePersonalAccessToken only checks the added permissions, so that a token
// can be edited by a user who lost some of the permissions it already has.
func (e *EnforceSecurityApiKeyImpl) UpdatePersonalAccessToken(apiKey models.ApiKey, added []models.Permission) error {
	if err := e.DeletePersonalAccessToken(apiKey); err != nil {
		return err
	}

	return e.Permissions(added)
}

func (e *EnforceSecurityApiKeyImpl) DeletePersonalAccessToken(apiKey models.ApiKey) error {
	userId, err := e.personalAccessTokenOwner(apiKey.OrganizationId)
	if err != nil {
		return err
	}
	if apiKey.UserId == nil || *apiKey.UserId != userId {
		return errors.Wrap(models.ForbiddenError, "not the owner of this personal access token")
	}

	return nil
}

func (e *EnforceSecurityApiKeyImpl) DeleteApiKey(apiKey models.ApiKey) error {
	// For now, we don't have any specific permission for deleting an API key
	return e.CreateApiKey(apiKey.OrganizationId)
}
