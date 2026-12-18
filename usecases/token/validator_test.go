package token

import (
	"context"
	"encoding/hex"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

func TestValidator_Validate_APIKey(t *testing.T) {
	key := "api_key"
	// hash of "api_key"
	keyHash, err := hex.DecodeString("2e9bc6c94a4cbdfe2a31d2df79103a5eb3702eaf5d7018d47a774e9540a8ec29")
	assert.NoError(t, err)

	apiKey := models.ApiKey{
		Id:             "api_key_id",
		OrganizationId: utils.TextToUUID("organization_id"),
		Prefix:         "abc",
	}

	organization := models.Organization{
		Id:       utils.TextToUUID("organization_id"),
		Name:     "organization",
		TenantId: utils.TextToUUID("tenant_id"),
	}

	grants := []models.RoleBinding{
		{Role: models.ADMIN, OrgId: apiKey.OrganizationId, Permissions: models.ADMIN.Permissions()},
		{Role: models.TENANT_ADMIN, TenantId: organization.TenantId, Permissions: models.TENANT_ADMIN.Permissions()},
		{Role: models.VIEWER, OrgId: utils.TextToUUID("other_organization_id"), Permissions: models.VIEWER.Permissions()},
	}

	creds := models.Credentials{
		OrganizationId: utils.TextToUUID("organization_id"),
		TenantId:       organization.TenantId,
		RoleBindings:   grants[:2],
		Permissions:    models.ADMIN.Permissions(),
		RoleBindingBundle: models.RoleBindingBundle{
			Location:           time.UTC,
			SecondFactorExempt: true,
		},
		ActorIdentity: models.Identity{
			ApiKeyId:   "api_key_id",
			ApiKeyName: "Api key abc*** of organization",
		},
	}

	ctx := context.Background()

	t.Run("nominal", func(t *testing.T) {
		mockKeyAndOrganizationGetter := new(mocks.Database)
		mockKeyAndOrganizationGetter.On("GetApiKeyByHash", ctx, keyHash).
			Return(apiKey, nil)
		mockKeyAndOrganizationGetter.On("GetOrganizationByID", ctx, apiKey.OrganizationId).
			Return(organization, nil)
		mockKeyAndOrganizationGetter.On("ActiveGrantsForPrincipal", mock.Anything, "api_key", apiKey.Id).
			Return(grants, nil)

		v := Validator{
			getter: mockKeyAndOrganizationGetter,
		}

		credentials, err := v.ValidateTokenOrKey(ctx, "", key, nil)
		assert.NoError(t, err)
		assert.Equal(t, creds, credentials)
		mockKeyAndOrganizationGetter.AssertExpectations(t)
	})

	t.Run("no active grant", func(t *testing.T) {
		mockKeyAndOrganizationGetter := new(mocks.Database)
		mockKeyAndOrganizationGetter.On("GetApiKeyByHash", ctx, keyHash).
			Return(apiKey, nil)
		mockKeyAndOrganizationGetter.On("GetOrganizationByID", ctx, apiKey.OrganizationId).
			Return(organization, nil)
		mockKeyAndOrganizationGetter.On("ActiveGrantsForPrincipal", mock.Anything, "api_key", apiKey.Id).
			Return(grants[2:], nil)

		v := Validator{
			getter: mockKeyAndOrganizationGetter,
		}

		_, err := v.ValidateTokenOrKey(ctx, "", key, nil)
		assert.ErrorIs(t, err, models.UnAuthorizedError)
		mockKeyAndOrganizationGetter.AssertExpectations(t)
	})

	t.Run("second factor caveat is not enforced", func(t *testing.T) {
		required := true
		mfaGrants := []models.RoleBinding{{
			Role:        models.ADMIN,
			OrgId:       apiKey.OrganizationId,
			Permissions: models.ADMIN.Permissions(),
			Conditions:  models.RoleBindingConditions{UsedSecondFactor: &required},
		}}

		mockKeyAndOrganizationGetter := new(mocks.Database)
		mockKeyAndOrganizationGetter.On("GetApiKeyByHash", ctx, keyHash).
			Return(apiKey, nil)
		mockKeyAndOrganizationGetter.On("GetOrganizationByID", ctx, apiKey.OrganizationId).
			Return(organization, nil)
		mockKeyAndOrganizationGetter.On("ActiveGrantsForPrincipal", mock.Anything, "api_key", apiKey.Id).
			Return(mfaGrants, nil)

		v := Validator{
			getter: mockKeyAndOrganizationGetter,
		}

		credentials, err := v.ValidateTokenOrKey(ctx, "", key, nil)
		assert.NoError(t, err)
		assert.Equal(t, models.ADMIN.Permissions(), credentials.Permissions)
		mockKeyAndOrganizationGetter.AssertExpectations(t)
	})

	t.Run("network caveat", func(t *testing.T) {
		officeNetwork, err := models.ParseSubnet("10.0.0.0/8")
		assert.NoError(t, err)

		restrictedGrants := []models.RoleBinding{{
			Role:        models.ADMIN,
			OrgId:       apiKey.OrganizationId,
			Permissions: models.ADMIN.Permissions(),
			Conditions:  models.RoleBindingConditions{Networks: []models.Subnet{officeNetwork}},
		}}

		for name, test := range map[string]struct {
			clientIp    net.IP
			permissions []models.Permission
		}{
			"inside":  {net.ParseIP("10.1.2.3"), models.ADMIN.Permissions()},
			"outside": {net.ParseIP("192.168.1.1"), []models.Permission{}},
			"unknown": {nil, models.ADMIN.Permissions()},
		} {
			t.Run(name, func(t *testing.T) {
				mockKeyAndOrganizationGetter := new(mocks.Database)
				mockKeyAndOrganizationGetter.On("GetApiKeyByHash", ctx, keyHash).
					Return(apiKey, nil)
				mockKeyAndOrganizationGetter.On("GetOrganizationByID", ctx, apiKey.OrganizationId).
					Return(organization, nil)
				mockKeyAndOrganizationGetter.On("ActiveGrantsForPrincipal", mock.Anything, "api_key", apiKey.Id).
					Return(restrictedGrants, nil)

				v := Validator{getter: mockKeyAndOrganizationGetter}

				credentials, err := v.ValidateTokenOrKey(ctx, "", key, test.clientIp)
				assert.NoError(t, err)
				assert.Equal(t, test.clientIp, credentials.RoleBindingBundle.ClientIp)
				assert.ElementsMatch(t, test.permissions, credentials.Permissions)
				assert.Equal(t, len(test.permissions) > 0, credentials.HasRole(models.ADMIN))
				assert.Equal(t, len(test.permissions) > 0, credentials.HasActiveBinding())
			})
		}
	})

	t.Run("GetApiKeyByHash error", func(t *testing.T) {
		mockKeyAndOrganizationGetter := new(mocks.Database)
		mockKeyAndOrganizationGetter.On("GetApiKeyByHash", ctx, keyHash).
			Return(models.ApiKey{}, assert.AnError)

		v := Validator{
			getter: mockKeyAndOrganizationGetter,
		}

		_, err := v.ValidateTokenOrKey(ctx, "", key, nil)
		assert.Error(t, err)
		mockKeyAndOrganizationGetter.AssertExpectations(t)
	})

	t.Run("GetOrganizationByID error", func(t *testing.T) {
		mockKeyAndOrganizationGetter := new(mocks.Database)
		mockKeyAndOrganizationGetter.On("GetApiKeyByHash", ctx, keyHash).
			Return(apiKey, nil)
		mockKeyAndOrganizationGetter.On("GetOrganizationByID", ctx, apiKey.OrganizationId).
			Return(models.Organization{}, assert.AnError)

		v := Validator{
			getter: mockKeyAndOrganizationGetter,
		}

		_, err := v.ValidateTokenOrKey(ctx, "", key, nil)
		assert.Error(t, err)
		mockKeyAndOrganizationGetter.AssertExpectations(t)
	})
}

func TestValidator_Validate_PersonalAccessToken(t *testing.T) {
	key := "api_key"
	// hash of "api_key"
	keyHash, err := hex.DecodeString("2e9bc6c94a4cbdfe2a31d2df79103a5eb3702eaf5d7018d47a774e9540a8ec29")
	assert.NoError(t, err)

	userId := models.UserId("user_id")
	stored := []models.Permission{
		models.MCP_ACCESS, models.SCENARIO_READ, models.CASE_READ_WRITE, models.ANY_ORGANIZATION_ID_IN_CONTEXT,
	}
	apiKey := models.ApiKey{
		Id:             "api_key_id",
		OrganizationId: utils.TextToUUID("organization_id"),
		Prefix:         "abc",
		UserId:         &userId,
		Permissions:    stored,
	}
	organization := models.Organization{
		Id:       apiKey.OrganizationId,
		Name:     "organization",
		TenantId: utils.TextToUUID("tenant_id"),
	}
	userGrant := func(permissions ...models.Permission) models.RoleBinding {
		return models.RoleBinding{Role: "org/custom", OrgId: apiKey.OrganizationId, Permissions: permissions}
	}

	ctx := context.Background()
	required := true

	for name, test := range map[string]struct {
		userGrants  []models.RoleBinding
		permissions []models.Permission
		err         error
	}{
		"user holds every permission": {
			userGrants:  []models.RoleBinding{userGrant(models.MCP_ACCESS, models.SCENARIO_READ, models.CASE_READ_WRITE)},
			permissions: []models.Permission{models.MCP_ACCESS, models.SCENARIO_READ},
		},
		"user lost a permission": {
			userGrants:  []models.RoleBinding{userGrant(models.SCENARIO_READ, models.CASE_READ_WRITE)},
			permissions: []models.Permission{models.SCENARIO_READ},
		},
		"permissions of the user outside of the token are not granted": {
			userGrants: []models.RoleBinding{{
				Role: models.ADMIN, OrgId: apiKey.OrganizationId, Permissions: models.ADMIN.Permissions(),
			}},
			permissions: []models.Permission{models.MCP_ACCESS, models.SCENARIO_READ},
		},
		"user has no grant": {
			userGrants: []models.RoleBinding{},
			err:        models.UnAuthorizedError,
		},
		"user only has a grant on another organization": {
			userGrants: []models.RoleBinding{{
				Role: "org/custom", OrgId: utils.TextToUUID("other_organization_id"),
				Permissions: stored,
			}},
			err: models.UnAuthorizedError,
		},
		"second factor of the user is not exempted": {
			userGrants: []models.RoleBinding{{
				Role: "org/custom", OrgId: apiKey.OrganizationId, Permissions: stored,
				Conditions: models.RoleBindingConditions{UsedSecondFactor: &required},
			}},
			err: models.UnAuthorizedError,
		},
	} {
		t.Run(name, func(t *testing.T) {
			mockGetter := new(mocks.Database)
			mockGetter.On("GetApiKeyByHash", ctx, keyHash).Return(apiKey, nil)
			mockGetter.On("GetOrganizationByID", ctx, apiKey.OrganizationId).Return(organization, nil)
			mockGetter.On("ActiveGrantsForPrincipal", mock.Anything, "user", "user_id").Return(test.userGrants, nil)

			v := Validator{getter: mockGetter}

			credentials, err := v.ValidateTokenOrKey(ctx, "", key, nil)
			if test.err != nil {
				assert.ErrorIs(t, err, test.err)
				return
			}

			assert.NoError(t, err)
			assert.True(t, credentials.PersonalAccessToken)
			assert.Equal(t, apiKey.OrganizationId, credentials.OrganizationId)
			assert.ElementsMatch(t, test.permissions, credentials.Permissions)
			for _, permission := range test.permissions {
				assert.True(t, credentials.HasPermission(permission), permission)
			}
			assert.False(t, credentials.HasRole(models.ADMIN, models.VIEWER), "tokens have no role")
			assert.NoError(t, utils.EnforceOrganizationAccess(credentials, apiKey.OrganizationId))
			assert.Len(t, apiKey.Permissions, len(stored), "stored permissions must not be modified")
		})
	}
}

func TestValidator_Validate_Token(t *testing.T) {
	token := "token"
	ctx := context.Background()

	organizationId := utils.TextToUUID("organization_id")
	tenantId := utils.TextToUUID("tenant_id")

	tokenCreds := models.Credentials{
		OrganizationId: organizationId,
		// Bindings embedded in the token are ignored in favor of current grants.
		RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN}),
		ActorIdentity: models.Identity{
			UserId: "user_id",
			Email:  "user@email.com",
		},
	}

	grants := []models.RoleBinding{
		{Role: models.VIEWER, OrgId: organizationId, Permissions: models.VIEWER.Permissions()},
		{Role: models.MARBLE_ADMIN, Permissions: models.MARBLE_ADMIN.Permissions()},
	}

	t.Run("nominal", func(t *testing.T) {
		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(tokenCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("GetOrganizationByID", ctx, organizationId).
			Return(models.Organization{Id: organizationId, TenantId: tenantId}, nil)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return(grants, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		expected := tokenCreds
		expected.TenantId = tenantId
		expected.RoleBindings = grants[:1]
		expected.Permissions = models.VIEWER.Permissions()
		expected.RoleBindingBundle.Location = time.UTC

		credentials, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.NoError(t, err)
		assert.Equal(t, expected, credentials)
		mockValidator.AssertExpectations(t)
		mockGetter.AssertExpectations(t)
	})

	t.Run("tenant grant", func(t *testing.T) {
		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(tokenCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("GetOrganizationByID", ctx, organizationId).
			Return(models.Organization{Id: organizationId, TenantId: tenantId}, nil)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return([]models.RoleBinding{{Role: models.TENANT_ADMIN, TenantId: tenantId}}, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		credentials, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.NoError(t, err)
		assert.True(t, credentials.HasRole(models.TENANT_ADMIN))
		mockGetter.AssertExpectations(t)
	})

	t.Run("revoked grants", func(t *testing.T) {
		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(tokenCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("GetOrganizationByID", ctx, organizationId).
			Return(models.Organization{Id: organizationId, TenantId: tenantId}, nil)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return([]models.RoleBinding{}, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		_, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.ErrorIs(t, err, models.UnAuthorizedError)
	})

	t.Run("no grant on the token's organization", func(t *testing.T) {
		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(tokenCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("GetOrganizationByID", ctx, organizationId).
			Return(models.Organization{Id: organizationId, TenantId: tenantId}, nil)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return([]models.RoleBinding{{
				Role:        models.VIEWER,
				OrgId:       utils.TextToUUID("other_organization_id"),
				Permissions: models.VIEWER.Permissions(),
			}}, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		_, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.ErrorIs(t, err, models.UnAuthorizedError)
	})

	t.Run("platform token", func(t *testing.T) {
		platformCreds := tokenCreds
		platformCreds.OrganizationId = [16]byte{}

		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(platformCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return(grants, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		credentials, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.NoError(t, err)
		assert.Equal(t, grants[1:], credentials.RoleBindings)
		assert.Equal(t, uuid.Nil, credentials.TenantId)
		mockGetter.AssertExpectations(t)
	})

	t.Run("platform token without platform grants", func(t *testing.T) {
		platformCreds := tokenCreds
		platformCreds.OrganizationId = [16]byte{}

		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(platformCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return([]models.RoleBinding{
				{Role: models.VIEWER, OrgId: organizationId, Permissions: models.VIEWER.Permissions()},
				{Role: models.TENANT_ADMIN, TenantId: tenantId},
			}, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		// The user can still authenticate to select an organization, but holds
		// no role nor permission until then.
		credentials, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.NoError(t, err)
		assert.Empty(t, credentials.RoleBindings)
		assert.Empty(t, credentials.Permissions)
		mockGetter.AssertExpectations(t)
	})

	t.Run("tenant-bound token rejects an organization from another tenant", func(t *testing.T) {
		creds := tokenCreds
		creds.AuthTenantId = utils.TextToUUID("another_tenant")
		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).Return(creds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("GetOrganizationByID", mock.Anything, organizationId).
			Return(models.Organization{Id: organizationId, TenantId: tenantId}, nil)

		v := Validator{validator: mockValidator, getter: mockGetter}
		_, err := v.ValidateTokenOrKey(context.Background(), token, "", nil)

		assert.ErrorIs(t, err, models.UnAuthorizedError)
		mockValidator.AssertExpectations(t)
		mockGetter.AssertExpectations(t)
	})

	t.Run("second factor caveat", func(t *testing.T) {
		required := true
		mfaGrants := []models.RoleBinding{{
			Role:        models.VIEWER,
			OrgId:       organizationId,
			Permissions: models.VIEWER.Permissions(),
			Conditions:  models.RoleBindingConditions{UsedSecondFactor: &required},
		}}

		unrestrictedGrant := models.RoleBinding{
			Role:        "org/custom",
			OrgId:       organizationId,
			Permissions: []models.Permission{models.CASE_READ_WRITE},
		}

		for name, test := range map[string]struct {
			usedSecondFactor bool
			exempt           bool
			grants           []models.RoleBinding
			permissions      []models.Permission
		}{
			"used":     {true, false, mfaGrants, models.VIEWER.Permissions()},
			"not used": {false, false, mfaGrants, nil},
			"exempt":   {false, true, mfaGrants, models.VIEWER.Permissions()},
			"not used, with an unrestricted binding": {
				false,
				false,
				append(slices.Clone(mfaGrants), unrestrictedGrant),
				[]models.Permission{models.CASE_READ_WRITE},
			},
		} {
			t.Run(name, func(t *testing.T) {
				mfaCreds := tokenCreds
				mfaCreds.RoleBindingBundle.UsedSecondFactor = test.usedSecondFactor
				mfaCreds.RoleBindingBundle.SecondFactorExempt = test.exempt

				mockValidator := new(mocks.JWTEncoderValidator)
				mockValidator.On("ValidateMarbleToken", token).
					Return(mfaCreds, nil)
				mockGetter := new(mocks.Database)
				mockGetter.On("GetOrganizationByID", ctx, organizationId).
					Return(models.Organization{Id: organizationId, TenantId: tenantId}, nil)
				mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
					Return(test.grants, nil)

				v := Validator{
					getter:    mockGetter,
					validator: mockValidator,
				}

				credentials, err := v.ValidateTokenOrKey(ctx, token, "", nil)
				assert.NoError(t, err)
				assert.ElementsMatch(t, test.permissions, credentials.Permissions)
				assert.Equal(t, test.usedSecondFactor || test.exempt, credentials.HasRole(models.VIEWER))
				assert.Equal(t, test.permissions != nil, credentials.HasActiveBinding())
			})
		}
	})

	t.Run("uses the organization's time zone for caveats", func(t *testing.T) {
		paris := "Europe/Paris"

		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(tokenCreds, nil)
		mockGetter := new(mocks.Database)
		mockGetter.On("GetOrganizationByID", ctx, organizationId).
			Return(models.Organization{Id: organizationId, TenantId: tenantId, DefaultScenarioTimezone: &paris}, nil)
		mockGetter.On("ActiveGrantsForPrincipal", ctx, "user", "user_id").
			Return(grants, nil)

		v := Validator{
			getter:    mockGetter,
			validator: mockValidator,
		}

		credentials, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.NoError(t, err)
		assert.Equal(t, "Europe/Paris", credentials.RoleBindingBundle.Location.String())
	})

	t.Run("ValidateMarbleToken error", func(t *testing.T) {
		mockValidator := new(mocks.JWTEncoderValidator)
		mockValidator.On("ValidateMarbleToken", token).
			Return(models.Credentials{}, assert.AnError)

		v := Validator{
			validator: mockValidator,
		}

		_, err := v.ValidateTokenOrKey(ctx, token, "", nil)
		assert.Error(t, err)
		mockValidator.AssertExpectations(t)
	})
}
