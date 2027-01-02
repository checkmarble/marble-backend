package auth_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/clock"
	"github.com/checkmarble/marble-backend/usecases/auth"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

func TestGenerator_GenerateToken_APIKey(t *testing.T) {
	key := "api_key"

	apiKey := models.ApiKey{
		Id:             "api_key_id",
		OrganizationId: utils.TextToUUID("organization_id"),
		Prefix:         "abc",
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
		DisplayString:  "Api key abc*** of organization",
	}

	token := "token"
	now := time.Now()

	ctx := context.Background()

	t.Run("nominal", func(t *testing.T) {
		mockRepository := new(mocks.Database)

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", "", mock.Anything, models.Credentials{
			OrganizationId:    utils.TextToUUID("organization_id"),
			RoleBindings:      []models.RoleBinding{grant(models.ADMIN, apiKey.OrganizationId, uuid.Nil)},
			Permissions:       models.ADMIN.Permissions(),
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			ActorIdentity: models.Identity{
				ApiKeyId:   "api_key_id",
				ApiKeyName: "Api key abc*** of organization",
			},
		}).
			Return(token, nil)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "api_key", apiKey.Id).
			Return([]models.RoleBinding{grant(models.ADMIN, apiKey.OrganizationId, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, apiKey.OrganizationId).Return(models.Organization{}, nil)
		creds, err := generator.GenerateToken(ctx, auth.Credentials{
			Type: auth.CredentialsApiKey, Value: key,
		}, apiKey, models.FirebaseIdentity{}, apiKey.OrganizationId)
		assert.NoError(t, err)
		assert.Equal(t, token, creds.Value)
		assert.Equal(t, now.Add(60*time.Second), creds.Expiration)

		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("EncodeMarbleToken error", func(t *testing.T) {
		mockRepository := new(mocks.Database)

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", "", mock.Anything, models.Credentials{
			OrganizationId:    utils.TextToUUID("organization_id"),
			RoleBindings:      []models.RoleBinding{grant(models.ADMIN, apiKey.OrganizationId, uuid.Nil)},
			Permissions:       models.ADMIN.Permissions(),
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			ActorIdentity: models.Identity{
				ApiKeyId:   "api_key_id",
				ApiKeyName: "Api key abc*** of organization",
			},
		}).
			Return(token, nil)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "api_key", apiKey.Id).
			Return([]models.RoleBinding{grant(models.ADMIN, apiKey.OrganizationId, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, apiKey.OrganizationId).Return(models.Organization{}, nil)
		receivedToken, err := generator.GenerateToken(ctx, auth.Credentials{
			Type: auth.CredentialsApiKey, Value: key,
		}, apiKey, models.FirebaseIdentity{}, apiKey.OrganizationId)
		assert.NoError(t, err)
		assert.Equal(t, token, receivedToken.Value)
		assert.Equal(t, now.Add(60*time.Second), receivedToken.Expiration)

		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})
}

func TestGenerator_GenerateToken_FirebaseToken(t *testing.T) {
	firebaseToken := auth.Credentials{Type: auth.CredentialsBearer, Value: "firebaseToken"}
	firebaseIdentity := models.FirebaseIdentity{
		Issuer: infra.MockFirebaseIssuer,
		Email:  "user@email.com",
	}
	token := "token"
	now := time.Now()

	user := models.User{
		UserId:         "user_id",
		Email:          "user@email.com",
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
		OrganizationId: utils.TextToUUID("organization_id"),
	}
	orgIdString := user.OrganizationId

	t.Run("nominal", func(t *testing.T) {
		mockVerifier := new(mocks.FirebaseTokenVerifier)
		mockVerifier.On("Verify", mock.Anything, firebaseToken).
			Return(user, firebaseIdentity, nil)

		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.ADMIN, user.OrganizationId, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, orgIdString).
			Return(models.Organization{SessionIdleTimeoutSeconds: utils.Ptr(600)}, nil)

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, models.Credentials{
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			OrganizationId:    utils.TextToUUID("organization_id"),
			RoleBindings:      []models.RoleBinding{grant(models.ADMIN, user.OrganizationId, uuid.Nil)},
			Permissions:       models.ADMIN.Permissions(),
			ActorIdentity: models.Identity{
				UserId: user.UserId,
				Email:  user.Email,
			},
		}).
			Return(token, nil)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		tokenHandler := auth.NewTokenHandler(mocks.NewStaticTokenExtractor(firebaseToken), mockVerifier, generator)
		receivedToken, err := tokenHandler.GetToken(context.Background(), nil)

		assert.NoError(t, err)
		assert.Equal(t, token, receivedToken.Value)
		assert.Equal(t, now.Add(60*time.Second), receivedToken.Expiration)
		assert.Equal(t, utils.Ptr(600), receivedToken.SessionIdleTimeoutSeconds)
		assert.Nil(t, receivedToken.SessionMaxAgeSeconds)
		mockRepository.AssertExpectations(t)
		mockVerifier.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("nominal first connection", func(t *testing.T) {
		mockVerifier := new(mocks.FirebaseTokenVerifier)
		mockVerifier.On("Verify", mock.Anything, firebaseToken).
			Return(user, firebaseIdentity, nil)

		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.ADMIN, user.OrganizationId, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, orgIdString).
			Return(models.Organization{}, nil)

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, models.Credentials{
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			OrganizationId:    utils.TextToUUID("organization_id"),
			RoleBindings:      []models.RoleBinding{grant(models.ADMIN, user.OrganizationId, uuid.Nil)},
			Permissions:       models.ADMIN.Permissions(),
			ActorIdentity: models.Identity{
				UserId: user.UserId,
				Email:  user.Email,
			},
		}).
			Return(token, nil)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		tokenHandler := auth.NewTokenHandler(mocks.NewStaticTokenExtractor(firebaseToken), mockVerifier, generator)
		receivedToken, err := tokenHandler.GetToken(context.Background(), nil)

		assert.NoError(t, err)
		assert.Equal(t, token, receivedToken.Value)
		assert.Equal(t, now.Add(60*time.Second), receivedToken.Expiration)
		mockRepository.AssertExpectations(t)
		mockVerifier.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("EncodeMarbleToken error", func(t *testing.T) {
		mockVerifier := new(mocks.FirebaseTokenVerifier)
		mockVerifier.On("Verify", mock.Anything, firebaseToken).
			Return(user, firebaseIdentity, nil)

		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.ADMIN, user.OrganizationId, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, orgIdString).
			Return(models.Organization{}, nil)

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, models.Credentials{
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			OrganizationId:    utils.TextToUUID("organization_id"),
			RoleBindings:      []models.RoleBinding{grant(models.ADMIN, user.OrganizationId, uuid.Nil)},
			Permissions:       models.ADMIN.Permissions(),
			ActorIdentity: models.Identity{
				UserId: user.UserId,
				Email:  user.Email,
			},
		}).
			Return("", assert.AnError)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		tokenHandler := auth.NewTokenHandler(mocks.NewStaticTokenExtractor(firebaseToken), mockVerifier, generator)
		_, err := tokenHandler.GetToken(context.Background(), nil)

		assert.Error(t, err)
		mockRepository.AssertExpectations(t)
		mockVerifier.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("organization and tenant grants union", func(t *testing.T) {
		tenantId := utils.TextToUUID("tenant_id")

		mockVerifier := new(mocks.FirebaseTokenVerifier)
		mockVerifier.On("Verify", mock.Anything, firebaseToken).
			Return(user, firebaseIdentity, nil)

		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{
				grant(models.TENANT_ADMIN, uuid.Nil, tenantId),
				grant(models.ADMIN, user.OrganizationId, uuid.Nil),
			}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, orgIdString).
			Return(models.Organization{TenantId: tenantId}, nil)

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, models.Credentials{
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			OrganizationId:    orgIdString,
			RoleBindings: []models.RoleBinding{
				grant(models.TENANT_ADMIN, uuid.Nil, tenantId),
				grant(models.ADMIN, user.OrganizationId, uuid.Nil),
			},
			Permissions: append([]models.Permission{models.TENANT_OIDC_CONFIG_UPDATE}, models.ADMIN.Permissions()...),
			ActorIdentity: models.Identity{
				UserId: user.UserId,
				Email:  user.Email,
			},
		}).
			Return(token, nil)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		tokenHandler := auth.NewTokenHandler(mocks.NewStaticTokenExtractor(firebaseToken), mockVerifier, generator)
		receivedToken, err := tokenHandler.GetToken(context.Background(), nil)

		assert.NoError(t, err)
		assert.Equal(t, token, receivedToken.Value)
		mockRepository.AssertExpectations(t)
		mockVerifier.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("marble admin platform token", func(t *testing.T) {
		admin := models.User{
			UserId: "admin_id",
			Email:  "admin@email.com",
		}

		mockVerifier := new(mocks.FirebaseTokenVerifier)
		mockVerifier.On("Verify", mock.Anything, firebaseToken).
			Return(admin, firebaseIdentity, nil)

		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(admin.UserId)).
			Return([]models.RoleBinding{grant(models.MARBLE_ADMIN, uuid.Nil, uuid.Nil)}, nil)

		roleBindingBundle := models.RoleBindingBundle{Clock: clock.NewMock(now)}

		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, models.Credentials{
			RoleBindingBundle: models.RoleBindingBundle{Location: time.UTC},
			RoleBindings:      []models.RoleBinding{grant(models.MARBLE_ADMIN, uuid.Nil, uuid.Nil)},
			Permissions:       models.RoleBindingsPermissions([]models.RoleBinding{grant(models.MARBLE_ADMIN, uuid.Nil, uuid.Nil)}, roleBindingBundle),
			ActorIdentity: models.Identity{
				UserId: admin.UserId,
				Email:  admin.Email,
			},
		}).
			Return(token, nil)

		generator := auth.NewGenerator(
			mockRepository,
			mockEncoder,
			60*time.Second,
			clock.NewMock(now),
		)

		tokenHandler := auth.NewTokenHandler(mocks.NewStaticTokenExtractor(firebaseToken), mockVerifier, generator)
		receivedToken, err := tokenHandler.GetToken(context.Background(), nil)

		assert.NoError(t, err)
		assert.Equal(t, token, receivedToken.Value)
		mockRepository.AssertExpectations(t)
		mockVerifier.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})
}

func TestGenerator_GenerateToken_OrganizationSelection(t *testing.T) {
	organizationID := utils.TextToUUID("organization_id")
	secondOrganizationID := utils.TextToUUID("second_organization_id")
	tenantID := utils.TextToUUID("tenant_id")
	user := models.User{
		UserId: "user_id",
		Email:  "user@email.com",
	}
	claims := models.FirebaseIdentity{Issuer: infra.MockFirebaseIssuer}
	now := time.Now()

	t.Run("rejects a principal without active grants", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			uuid.Nil,
		)

		assert.ErrorIs(t, err, models.ForbiddenError)
		assert.Empty(t, token)
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertNotCalled(t, "EncodeMarbleToken", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("second factor caveat", func(t *testing.T) {
		required := true
		mfaGrant := grant(models.ADMIN, organizationID, uuid.Nil)
		mfaGrant.Conditions = models.RoleBindingConditions{UsedSecondFactor: &required}

		tests := map[string]struct {
			usedSecondFactor bool
			federated        bool
			active           bool
		}{
			"used":                      {true, false, true},
			"not used":                  {false, false, false},
			"exempt through federation": {false, true, true},
		}

		for name, test := range tests {
			t.Run(name, func(t *testing.T) {
				mockRepository := new(mocks.Database)
				mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
					Return([]models.RoleBinding{mfaGrant}, nil)
				mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
					Return(models.Organization{Id: organizationID, TenantId: tenantID, Name: "Acme"}, nil)
				mockEncoder := new(mocks.JWTEncoderValidator)
				mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.Anything).
					Return("token", nil)

				mfaClaims := claims
				mfaClaims.UsedSecondFactor = test.usedSecondFactor
				mfaClaims.Federated = test.federated

				generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
				token, err := generator.GenerateToken(
					context.Background(),
					auth.Credentials{Type: auth.CredentialsBearer},
					user,
					mfaClaims,
					uuid.Nil,
				)

				assert.NoError(t, err)
				assert.Equal(t, test.usedSecondFactor, token.Credentials.RoleBindingBundle.UsedSecondFactor)
				assert.Equal(t, test.federated, token.Credentials.RoleBindingBundle.SecondFactorExempt)
				assert.Equal(t, test.active, len(token.Credentials.Permissions) > 0)
				mockEncoder.AssertCalled(t, "EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything,
					mock.MatchedBy(func(creds models.Credentials) bool {
						return creds.RoleBindingBundle.UsedSecondFactor == test.usedSecondFactor &&
							creds.RoleBindingBundle.SecondFactorExempt == test.federated
					}))
			})
		}
	})

	t.Run("uses the organization's time zone for caveats", func(t *testing.T) {
		paris := "Europe/Paris"

		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.ADMIN, organizationID, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
			Return(models.Organization{Id: organizationID, TenantId: tenantID, DefaultScenarioTimezone: &paris}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.Anything).
			Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			uuid.Nil,
		)

		assert.NoError(t, err)
		assert.Equal(t, "Europe/Paris", token.Credentials.RoleBindingBundle.Location.String())
	})

	t.Run("auto selects the only accessible organization", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.ADMIN, organizationID, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
			Return(models.Organization{Id: organizationID, TenantId: tenantID, Name: "Acme"}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.Anything).
			Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			uuid.Nil,
		)

		assert.NoError(t, err)
		assert.Equal(t, organizationID, token.Credentials.OrganizationId)
		assert.Equal(t, []models.Role{models.ADMIN}, models.RoleNames(token.Credentials.RoleBindings))
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("keeps a platform token for a marble admin with one accessible organization", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{
				models.NewNativeRoleBinding(models.MARBLE_ADMIN),
				{Role: models.ADMIN, OrgId: organizationID, Permissions: models.ADMIN.Permissions()},
			}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.Anything).
			Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			uuid.Nil,
		)

		assert.NoError(t, err)
		assert.Equal(t, uuid.Nil, token.Credentials.OrganizationId)
		assert.Equal(t, []models.Role{models.MARBLE_ADMIN}, models.RoleNames(token.Credentials.RoleBindings))
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("keeps a platform token when several organizations are accessible", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{
				grant(models.ADMIN, organizationID, uuid.Nil),
				grant(models.VIEWER, secondOrganizationID, uuid.Nil),
			}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.Anything).
			Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			uuid.Nil,
		)

		assert.NoError(t, err)
		assert.Equal(t, uuid.Nil, token.Credentials.OrganizationId)
		assert.Empty(t, token.Credentials.RoleBindings)
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("uses a tenant grant for an explicitly selected organization", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.TENANT_ADMIN, uuid.Nil, tenantID)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
			Return(models.Organization{Id: organizationID, TenantId: tenantID, Name: "Acme"}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.Anything).
			Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			organizationID,
		)

		assert.NoError(t, err)
		assert.Equal(t, organizationID, token.Credentials.OrganizationId)
		assert.Equal(t, []models.Role{models.TENANT_ADMIN}, models.RoleNames(token.Credentials.RoleBindings))
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("marble admin selects an organization with an explicit grant", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{
				models.NewNativeRoleBinding(models.MARBLE_ADMIN),
				{Role: models.ADMIN, OrgId: organizationID, Permissions: models.ADMIN.Permissions()},
			}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
			Return(models.Organization{Id: organizationID, TenantId: tenantID, Name: "Acme"}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.MatchedBy(func(creds models.Credentials) bool {
			return creds.OrganizationId == organizationID &&
				slices.Equal(models.RoleNames(creds.RoleBindings), []models.Role{models.ADMIN})
		})).Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			organizationID,
		)

		assert.NoError(t, err)
		assert.Equal(t, organizationID, token.Credentials.OrganizationId)
		assert.Equal(t, []models.Role{models.ADMIN}, models.RoleNames(token.Credentials.RoleBindings))
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("marble admin cannot select an organization without an explicit grant", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{models.NewNativeRoleBinding(models.MARBLE_ADMIN)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
			Return(models.Organization{Id: organizationID, TenantId: tenantID, Name: "Acme"}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			organizationID,
		)

		assert.ErrorIs(t, err, models.ForbiddenError)
		assert.Empty(t, token)
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertNotCalled(t, "EncodeMarbleToken", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("rejects an explicitly selected organization without an applicable grant", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.ADMIN, organizationID, uuid.Nil)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, secondOrganizationID).
			Return(models.Organization{Id: secondOrganizationID, TenantId: tenantID, Name: "Other"}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer},
			user,
			claims,
			secondOrganizationID,
		)

		assert.ErrorIs(t, err, models.ForbiddenError)
		assert.Empty(t, token)
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertNotCalled(t, "EncodeMarbleToken", mock.Anything, mock.Anything, mock.Anything)
	})

	t.Run("tenant authentication never receives platform roles", func(t *testing.T) {
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{
				grant(models.MARBLE_ADMIN, uuid.Nil, uuid.Nil),
				grant(models.TENANT_ADMIN, uuid.Nil, tenantID),
			}, nil)
		mockEncoder := new(mocks.JWTEncoderValidator)
		mockEncoder.On("EncodeMarbleToken", infra.MockFirebaseIssuer, mock.Anything, mock.MatchedBy(func(creds models.Credentials) bool {
			return creds.AuthTenantId == tenantID && creds.OrganizationId == uuid.Nil && len(creds.RoleBindings) == 0
		})).Return("token", nil)

		generator := auth.NewGenerator(mockRepository, mockEncoder, time.Minute, clock.NewMock(now))
		token, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer, TenantId: tenantID},
			user,
			claims,
			uuid.Nil,
		)

		assert.NoError(t, err)
		assert.Equal(t, tenantID, token.Credentials.AuthTenantId)
		assert.Empty(t, token.Credentials.RoleBindings)
		mockRepository.AssertExpectations(t)
		mockEncoder.AssertExpectations(t)
	})

	t.Run("tenant authentication rejects another tenant organization", func(t *testing.T) {
		otherTenantID := uuid.New()
		mockRepository := new(mocks.Database)
		mockRepository.On("ActiveGrantsForPrincipal", mock.Anything, "user", string(user.UserId)).
			Return([]models.RoleBinding{grant(models.TENANT_ADMIN, uuid.Nil, tenantID)}, nil)
		mockRepository.On("GetOrganizationByID", mock.Anything, organizationID).
			Return(models.Organization{Id: organizationID, TenantId: otherTenantID}, nil)

		generator := auth.NewGenerator(mockRepository, new(mocks.JWTEncoderValidator), time.Minute, clock.NewMock(now))
		_, err := generator.GenerateToken(
			context.Background(),
			auth.Credentials{Type: auth.CredentialsBearer, TenantId: tenantID},
			user,
			claims,
			organizationID,
		)

		assert.ErrorIs(t, err, models.ForbiddenError)
		mockRepository.AssertExpectations(t)
	})
}

func grant(role models.Role, orgId, tenantId uuid.UUID) models.RoleBinding {
	return models.RoleBinding{Role: role, OrgId: orgId, TenantId: tenantId, Permissions: role.Permissions()}
}
