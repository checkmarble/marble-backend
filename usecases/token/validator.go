package token

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type keyAndOrganizationGetter interface {
	GetApiKeyByHash(ctx context.Context, hash []byte) (models.ApiKey, error)
	GetOrganizationByID(ctx context.Context, organizationID uuid.UUID) (models.Organization, error)
	ActiveGrantsForPrincipal(ctx context.Context, principalType, principalID string) ([]models.RoleBinding, error)
}

type marbleTokenValidator interface {
	ValidateMarbleToken(marbleToken string) (models.Credentials, error)
}

type Validator struct {
	getter    keyAndOrganizationGetter
	validator marbleTokenValidator
}

func (v *Validator) fromAPIKey(ctx context.Context, key string, clientIp net.IP) (models.Credentials, error) {
	hash := sha256.Sum256([]byte(key))
	apiKey, err := v.getter.GetApiKeyByHash(ctx, hash[:])
	if err != nil {
		return models.Credentials{}, errors.Errorf("getter.GetApiKeyByHash error: %w", err)
	}

	organization, err := v.getter.GetOrganizationByID(ctx, apiKey.OrganizationId)
	if err != nil {
		return models.Credentials{}, errors.Errorf("getter.GetOrganizationByID error: %w", err)
	}

	apiKey.DisplayString = fmt.Sprintf("Api key %s*** of %s", apiKey.Prefix, organization.Name)
	credentials := apiKey.IntoCredentials()
	credentials.RoleBindingBundle.ClientIp = clientIp
	credentials.RoleBindingBundle.Location = organization.Timezone()

	if apiKey.UserId != nil {
		return v.personalAccessTokenCredentials(ctx, credentials, apiKey, organization.TenantId)
	}

	return v.withRoleBindings(ctx, credentials, organization.TenantId)
}

// personalAccessTokenCredentials gives a personal access token its stored
// permissions, limited to the ones its owner currently holds in the
// organization: removing a permission from the user also removes it from their
// tokens. The second factor is not exempted, since the user is not the one
// authenticating. The token gets no role, so no check based on roles passes.
func (v *Validator) personalAccessTokenCredentials(
	ctx context.Context,
	credentials models.Credentials,
	apiKey models.ApiKey,
	tenantId uuid.UUID,
) (models.Credentials, error) {
	grants, err := v.getter.ActiveGrantsForPrincipal(ctx, "user", string(*apiKey.UserId))
	if err != nil {
		return models.Credentials{}, errors.Errorf("ActiveGrantsForPrincipal error: %w", err)
	}

	userBundle := credentials.RoleBindingBundle
	userBundle.SecondFactorExempt = false

	owned := models.RoleBindingsPermissions(models.ScopeRoleBindings(grants, credentials.OrganizationId, tenantId), userBundle)
	if len(owned) == 0 {
		return models.Credentials{}, errors.Errorf("%w: token owner has no active access to the organization", models.UnAuthorizedError)
	}

	permissions := slices.DeleteFunc(slices.Clone(apiKey.Permissions), func(permission models.Permission) bool {
		return !slices.Contains(models.PERSONAL_ACCESS_TOKEN_PERMISSIONS, permission) || !slices.Contains(owned, permission)
	})

	credentials.TenantId = tenantId
	credentials.RoleBindings = []models.RoleBinding{{OrgId: credentials.OrganizationId, Permissions: permissions}}
	credentials.Permissions = permissions

	return credentials, nil
}

func (v *Validator) fromMarbleToken(ctx context.Context, marbleToken string, clientIp net.IP) (models.Credentials, error) {
	credentials, err := v.validator.ValidateMarbleToken(marbleToken)
	if err != nil {
		return models.Credentials{}, err
	}
	credentials.RoleBindingBundle.ClientIp = clientIp

	// Tokens do not carry the tenant, which is needed to apply tenant-scoped
	// grants, nor the organization's time zone, used to evaluate caveats.
	tenantId := uuid.Nil
	credentials.RoleBindingBundle.Location = time.UTC
	if credentials.OrganizationId != uuid.Nil {
		organization, err := v.getter.GetOrganizationByID(ctx, credentials.OrganizationId)
		if err != nil {
			return models.Credentials{}, errors.Errorf("getter.GetOrganizationByID error: %w", err)
		}
		if credentials.AuthTenantId != uuid.Nil && organization.TenantId != credentials.AuthTenantId {
			return models.Credentials{}, errors.Errorf("%w: organization is outside the authentication tenant", models.UnAuthorizedError)
		}

		tenantId = organization.TenantId
		credentials.RoleBindingBundle.Location = organization.Timezone()
	}

	return v.withRoleBindings(ctx, credentials, tenantId)
}

// withRoleBindings resolves the principal's role bindings from its active
// grants, so that grant changes apply immediately, regardless of the roles
// that were current when a token was issued.
func (v *Validator) withRoleBindings(ctx context.Context, credentials models.Credentials, tenantId uuid.UUID) (models.Credentials, error) {
	var principalType, principalId string

	switch {
	case credentials.ActorIdentity.UserId != "":
		principalType, principalId = "user", string(credentials.ActorIdentity.UserId)
	case credentials.ActorIdentity.ApiKeyId != "":
		principalType, principalId = "api_key", credentials.ActorIdentity.ApiKeyId
	default:
		return models.Credentials{}, errors.Errorf("%w: credentials do not identify a principal", models.UnAuthorizedError)
	}

	grants, err := v.getter.ActiveGrantsForPrincipal(ctx, principalType, principalId)
	if err != nil {
		return models.Credentials{}, errors.Errorf("ActiveGrantsForPrincipal error: %w", err)
	}

	if len(grants) == 0 {
		return models.Credentials{}, errors.Errorf("%w: principal has no active grant", models.UnAuthorizedError)
	}

	credentials.RoleBindings = models.ScopeAuthRoleBindings(grants, credentials.OrganizationId, tenantId, credentials.AuthTenantId)

	// A credential bound to an organization (API keys always are) is useless
	// without a grant applying to it, for instance after access was revoked.
	if (principalType == "api_key" || credentials.OrganizationId != uuid.Nil) &&
		len(credentials.RoleBindings) == 0 {
		return models.Credentials{}, errors.Errorf("%w: no applicable grant", models.UnAuthorizedError)
	}

	credentials.TenantId = tenantId
	credentials.Permissions = models.RoleBindingsPermissions(credentials.RoleBindings, credentials.RoleBindingBundle)

	return credentials, nil
}

func (v *Validator) ValidateTokenOrKey(ctx context.Context, marbleToken, apiKey string, clientIp net.IP) (models.Credentials, error) {
	if apiKey != "" {
		return v.fromAPIKey(ctx, apiKey, clientIp)
	}
	return v.fromMarbleToken(ctx, marbleToken, clientIp)
}

func NewValidator(getter keyAndOrganizationGetter, validator marbleTokenValidator) *Validator {
	return &Validator{
		getter:    getter,
		validator: validator,
	}
}
