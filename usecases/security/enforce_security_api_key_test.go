package security

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

func apiKeySecurity(credentials models.Credentials) *EnforceSecurityApiKeyImpl {
	return &EnforceSecurityApiKeyImpl{EnforceSecurity: NewEnforceSecurity(credentials), Credentials: credentials}
}

func TestCreatePersonalAccessToken(t *testing.T) {
	orgId := utils.TextToUUID("org")
	permissions := []models.Permission{models.MCP_ACCESS, models.SCENARIO_READ}
	holder := models.RoleBinding{Role: "org/mcp", Permissions: permissions}

	user := func(bindings ...models.RoleBinding) models.Credentials {
		return models.Credentials{
			OrganizationId: orgId,
			ActorIdentity:  models.Identity{UserId: "user"},
			RoleBindings:   bindings,
		}
	}

	userId, err := apiKeySecurity(user(holder)).CreatePersonalAccessToken(orgId, permissions)
	assert.NoError(t, err)
	assert.Equal(t, models.UserId("user"), userId)

	_, err = apiKeySecurity(user(holder)).CreatePersonalAccessToken(orgId, append(permissions, models.DATA_MODEL_WRITE))
	assert.ErrorIs(t, err, models.ForbiddenError, "a user cannot give permissions they lack")

	_, err = apiKeySecurity(user(holder)).CreatePersonalAccessToken(utils.TextToUUID("other_org"), permissions)
	assert.ErrorIs(t, err, models.ForbiddenError, "other organizations are out of reach")

	apiKey := models.Credentials{
		OrganizationId: orgId,
		ActorIdentity:  models.Identity{ApiKeyId: "key"},
		RoleBindings:   []models.RoleBinding{holder},
	}
	_, err = apiKeySecurity(apiKey).CreatePersonalAccessToken(orgId, permissions)
	assert.ErrorIs(t, err, models.ForbiddenError, "an API key cannot create a token")
}

func TestUpdatePersonalAccessToken(t *testing.T) {
	orgId := utils.TextToUUID("org")
	owner, other := models.UserId("owner"), models.UserId("other")
	token := models.ApiKey{OrganizationId: orgId, UserId: &owner}

	credentials := func(userId models.UserId, permissions ...models.Permission) models.Credentials {
		return models.Credentials{
			OrganizationId: orgId,
			ActorIdentity:  models.Identity{UserId: userId},
			RoleBindings:   []models.RoleBinding{{Role: "org/custom", Permissions: permissions}},
		}
	}

	assert.NoError(t, apiKeySecurity(credentials(owner, models.SCENARIO_READ)).
		UpdatePersonalAccessToken(token, []models.Permission{models.SCENARIO_READ}))
	assert.NoError(t, apiKeySecurity(credentials(owner)).UpdatePersonalAccessToken(token, nil),
		"permissions the token already has are not checked")
	assert.ErrorIs(t, apiKeySecurity(credentials(owner)).
		UpdatePersonalAccessToken(token, []models.Permission{models.SCENARIO_READ}), models.ForbiddenError,
		"added permissions must be held")
	assert.ErrorIs(t, apiKeySecurity(credentials(other, models.SCENARIO_READ)).
		UpdatePersonalAccessToken(token, nil), models.ForbiddenError, "only the owner can edit a token")
}

func TestDeletePersonalAccessToken(t *testing.T) {
	orgId := utils.TextToUUID("org")
	owner, other := models.UserId("owner"), models.UserId("other")

	credentials := func(userId models.UserId) models.Credentials {
		return models.Credentials{
			OrganizationId: orgId,
			ActorIdentity:  models.Identity{UserId: userId},
			RoleBindings:   models.NativeRoleBindings([]models.Role{models.VIEWER}),
		}
	}

	token := models.ApiKey{OrganizationId: orgId, UserId: &owner}

	assert.NoError(t, apiKeySecurity(credentials(owner)).DeletePersonalAccessToken(token))
	assert.ErrorIs(t, apiKeySecurity(credentials(other)).DeletePersonalAccessToken(token), models.ForbiddenError)
	assert.ErrorIs(t,
		apiKeySecurity(credentials(owner)).DeletePersonalAccessToken(models.ApiKey{OrganizationId: orgId}),
		models.ForbiddenError, "organization API keys are not personal access tokens")
	assert.ErrorIs(t,
		apiKeySecurity(credentials(owner)).DeletePersonalAccessToken(models.ApiKey{OrganizationId: utils.TextToUUID("other_org"), UserId: &owner}),
		models.ForbiddenError)
}
