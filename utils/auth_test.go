package utils

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

type MockValidator struct {
	mock.Mock
}

func (m *MockValidator) ValidateTokenOrKey(ctx context.Context, marbleToken, apiKey string, clientIp net.IP) (models.Credentials, error) {
	args := m.Called(ctx, marbleToken, apiKey, clientIp)
	return args.Get(0).(models.Credentials), args.Error(1)
}

func TestAuthedBy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name           string
		methods        []AuthType
		setupHeaders   func(*http.Request)
		setupValidator func(*MockValidator)
		expectedStatus int
	}{
		{
			name:    "success with PublicApiKey",
			methods: []AuthType{PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-api-key")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-api-key", mock.Anything).
					Return(models.Credentials{
						ActorIdentity: models.Identity{ApiKeyName: "test"},
						RoleBindings:  models.NativeRoleBindings([]models.Role{models.ADMIN}),
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "personal access token is refused by default",
			methods: []AuthType{PublicApiKey, ApiKeyAsBearerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-pat")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-pat", mock.Anything).
					Return(models.Credentials{
						ActorIdentity:       models.Identity{ApiKeyName: "test"},
						PersonalAccessToken: true,
					}, nil)
			},
			expectedStatus: http.StatusForbidden,
		},
		{
			name:    "personal access token is accepted when the route opts in",
			methods: []AuthType{PublicApiKey, PersonalAccessToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-pat")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-pat", mock.Anything).
					Return(models.Credentials{
						ActorIdentity:       models.Identity{ApiKeyName: "test"},
						PersonalAccessToken: true,
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "success with BearerToken",
			methods: []AuthType{ApiKeyAsBearerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer test-token")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-token", mock.Anything).
					Return(models.Credentials{
						ActorIdentity: models.Identity{Email: "test@example.com"},
						RoleBindings:  models.NativeRoleBindings([]models.Role{models.VIEWER}),
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "success with FederatedBearerToken",
			methods: []AuthType{FederatedBearerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer test-jwt")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "test-jwt", "", mock.Anything).
					Return(models.Credentials{
						ActorIdentity: models.Identity{Email: "test@example.com"},
						RoleBindings:  models.NativeRoleBindings([]models.Role{models.VIEWER}),
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "invalid bearer token format",
			methods: []AuthType{ApiKeyAsBearerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "InvalidFormat")
			},
			setupValidator: func(v *MockValidator) {},
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:    "unauthorized when validation fails",
			methods: []AuthType{PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "invalid-key")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "invalid-key", mock.Anything).
					Return(models.Credentials{}, models.NotFoundError)
			},
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:    "forbidden when validation is forbidden",
			methods: []AuthType{PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-api-key")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-api-key", mock.Anything).
					Return(models.Credentials{}, errors.Errorf("%w: forbidden", models.ForbiddenError))
			},
			expectedStatus: http.StatusForbidden,
		},
		{
			name:    "forbidden when no role binding is active",
			methods: []AuthType{PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-api-key")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-api-key", mock.Anything).
					Return(credentialsWithoutActiveBinding(), nil)
			},
			expectedStatus: http.StatusForbidden,
		},
		{
			name:    "empty authorization header",
			methods: []AuthType{ApiKeyAsBearerToken},
			setupHeaders: func(r *http.Request) {
				// Don't set any headers
			},
			setupValidator: func(v *MockValidator) {},
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:    "multiple auth methods - none provided",
			methods: []AuthType{ApiKeyAsBearerToken, PublicApiKey},
			setupHeaders: func(r *http.Request) {
				// Don't set any headers
			},
			setupValidator: func(v *MockValidator) {},
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:    "multiple auth methods - valid API key",
			methods: []AuthType{ApiKeyAsBearerToken, PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-api-key")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-api-key", mock.Anything).
					Return(models.Credentials{
						ActorIdentity: models.Identity{ApiKeyName: "test"},
						RoleBindings:  models.NativeRoleBindings([]models.Role{models.ADMIN}),
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "success with ScreeningIndexerToken",
			methods: []AuthType{ScreeningIndexerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "Token test-indexer-token")
			},
			setupValidator: func(v *MockValidator) {},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "unauthorized with wrong ScreeningIndexerToken",
			methods: []AuthType{ScreeningIndexerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "Token wrong-token")
			},
			setupValidator: func(v *MockValidator) {},
			expectedStatus: http.StatusUnauthorized,
		},
		{
			name:    "bad request with malformed ScreeningIndexerToken",
			methods: []AuthType{ScreeningIndexerToken},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("Authorization", "Tokenmalformed")
			},
			setupValidator: func(v *MockValidator) {},
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:    "fallback to API key when ScreeningIndexerToken is missing but allowed",
			methods: []AuthType{ScreeningIndexerToken, PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-api-key")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-api-key", mock.Anything).
					Return(models.Credentials{
						ActorIdentity: models.Identity{ApiKeyName: "test"},
						RoleBindings:  models.NativeRoleBindings([]models.Role{models.ADMIN}),
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
		{
			name:    "forwards the client IP to the validator",
			methods: []AuthType{PublicApiKey},
			setupHeaders: func(r *http.Request) {
				r.Header.Set("X-API-Key", "test-api-key")
				r.Header.Set("X-Real-Ip", "10.1.2.3")
			},
			setupValidator: func(v *MockValidator) {
				v.On("ValidateTokenOrKey", mock.Anything, "", "test-api-key", net.ParseIP("10.1.2.3")).
					Return(models.Credentials{
						ActorIdentity: models.Identity{ApiKeyName: "test"},
						RoleBindings:  models.NativeRoleBindings([]models.Role{models.ADMIN}),
					}, nil)
			},
			expectedStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := new(MockValidator)
			tt.setupValidator(validator)
			auth := NewAuthentication(validator, "test-indexer-token")

			w := httptest.NewRecorder()
			_, engine := gin.CreateTestContext(w)

			// Setup the route with auth middleware and handler
			engine.GET("/test", auth.AuthedBy(tt.methods...), func(c *gin.Context) {
				if tt.expectedStatus == http.StatusOK {
					// ScreeningIndexerToken doesn't set credentials in context
					// We only check for credentials if the Token header was not used
					authHeader := c.Request.Header.Get("Authorization")
					isIndexerTokenSuccess := false
					for _, m := range tt.methods {
						if m == ScreeningIndexerToken && strings.HasPrefix(authHeader, "Token ") {
							isIndexerTokenSuccess = true
							break
						}
					}

					if !isIndexerTokenSuccess {
						creds, exists := c.Request.Context().Value(
							ContextKeyCredentials).(models.Credentials)
						assert.True(t, exists, "credentials should be set in context")
						assert.NotEmpty(t, creds, "credentials should not be empty")
					}
				}
				c.Status(http.StatusOK)
			})

			// Create and setup the request
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			tt.setupHeaders(req)

			// Process the request through the engine
			engine.ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			validator.AssertExpectations(t)
		})
	}
}

func credentialsWithoutActiveBinding() models.Credentials {
	orgId := TextToUUID("org")
	office, _ := models.ParseSubnet("10.0.0.0/8")

	return models.Credentials{
		OrganizationId: orgId,
		ActorIdentity:  models.Identity{Email: "test@example.com"},
		RoleBindings: []models.RoleBinding{{
			Role:       models.ADMIN,
			OrgId:      orgId,
			Conditions: models.RoleBindingConditions{Networks: []models.Subnet{office}},
		}},
		RoleBindingBundle: models.RoleBindingBundle{ClientIp: net.ParseIP("192.168.1.1")},
	}
}

func TestAuthenticateAndRequireActiveBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	activeCreds := credentialsWithoutActiveBinding()
	activeCreds.RoleBindingBundle.ClientIp = net.ParseIP("10.1.2.3")

	tests := []struct {
		name                 string
		creds                models.Credentials
		requireActiveBinding bool
		expectedStatus       int
	}{
		{"authenticate only, inactive binding", credentialsWithoutActiveBinding(), false, http.StatusOK},
		{"require active binding, inactive binding", credentialsWithoutActiveBinding(), true, http.StatusForbidden},
		{"require active binding, active binding", activeCreds, true, http.StatusOK},
		{
			"require active binding, no organization",
			models.Credentials{ActorIdentity: models.Identity{Email: "test@example.com"}},
			true,
			http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			validator := new(MockValidator)
			validator.On("ValidateTokenOrKey", mock.Anything, "test-jwt", "", mock.Anything).
				Return(tt.creds, nil)

			auth := NewAuthentication(validator, "test-indexer-token")

			w := httptest.NewRecorder()
			_, engine := gin.CreateTestContext(w)

			handlers := []gin.HandlerFunc{auth.Authenticate(FederatedBearerToken)}
			if tt.requireActiveBinding {
				handlers = append(handlers, auth.RequireActiveBinding())
			}
			handlers = append(handlers, func(c *gin.Context) {
				creds, found := CredentialsFromCtx(c.Request.Context())
				assert.True(t, found)
				assert.Equal(t, tt.creds.OrganizationId, creds.OrganizationId)
				c.Status(http.StatusOK)
			})

			engine.GET("/test", handlers...)

			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			req.Header.Set("Authorization", "Bearer test-jwt")
			engine.ServeHTTP(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
		})
	}
}

func TestParseAuthorizationTokenHeader(t *testing.T) {
	tests := []struct {
		name          string
		authorization string
		expectedToken string
		expectedErr   bool
	}{
		{
			name:          "valid token",
			authorization: "Token my-secret-token",
			expectedToken: "my-secret-token",
			expectedErr:   false,
		},
		{
			name:          "empty header",
			authorization: "",
			expectedToken: "",
			expectedErr:   false,
		},
		{
			name:          "malformed token - no space",
			authorization: "Tokenmytoken",
			expectedToken: "",
			expectedErr:   true,
		},
		{
			name:          "malformed token - wrong prefix",
			authorization: "Bearer mytoken",
			expectedToken: "",
			expectedErr:   true,
		},
		{
			name:          "token with spaces - split behavior",
			authorization: "Token my Token has spaces",
			expectedToken: "my Token has spaces",
			expectedErr:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := http.Header{}
			if tt.authorization != "" {
				header.Set("Authorization", tt.authorization)
			}
			token, err := ParseAuthorizationTokenHeader(header)
			if tt.expectedErr {
				assert.Error(t, err)
				assert.Empty(t, token)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedToken, token)
			}
		})
	}
}
