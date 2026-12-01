package idp

import (
	"context"
	"testing"

	"firebase.google.com/go/v4/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/models"
)

type mockTokenCookieVerifier struct {
	mock.Mock
}

func (m *mockTokenCookieVerifier) VerifyIDToken(ctx context.Context, idToken string) (*auth.Token, error) {
	args := m.Called(ctx, idToken)
	return args.Get(0).(*auth.Token), args.Error(1)
}

func TestClient_VerifyFirebaseToken(t *testing.T) {
	token := auth.Token{
		Issuer:  infra.MockFirebaseIssuer,
		Subject: "token_subject",
		Firebase: auth.FirebaseInfo{
			Identities: map[string]interface{}{
				"email": []interface{}{"user@email.com"},
			},
		},
	}

	t.Run("nominal", func(t *testing.T) {
		mockVerifier := new(mockTokenCookieVerifier)
		mockVerifier.On("VerifyIDToken", mock.Anything, "token").
			Return(&token, nil)

		c := NewFirebaseClient("project", mockVerifier)

		identity, err := c.VerifyToken(context.Background(), "token", "")
		assert.NoError(t, err)
		assert.Equal(t, models.FirebaseIdentity{
			Issuer:  infra.MockFirebaseIssuer,
			Subject: "token_subject",
			Email:   "user@email.com",
		}, identity)
		mockVerifier.AssertExpectations(t)
	})

	t.Run("VerifyIDToken error", func(t *testing.T) {
		mockVerifier := new(mockTokenCookieVerifier)
		mockVerifier.On("VerifyIDToken", mock.Anything, "token").
			Return(&auth.Token{}, assert.AnError)

		c := NewFirebaseClient("project", mockVerifier)

		_, err := c.VerifyToken(context.Background(), "token", "")
		assert.Error(t, err)
		mockVerifier.AssertExpectations(t)
	})

	t.Run("no email identities in token", func(t *testing.T) {
		mockVerifier := new(mockTokenCookieVerifier)
		mockVerifier.On("VerifyIDToken", mock.Anything, "token").
			Return(&auth.Token{}, nil)

		c := NewFirebaseClient("project", mockVerifier)

		_, err := c.VerifyToken(context.Background(), "token", "")
		assert.Error(t, err)
		mockVerifier.AssertExpectations(t)
	})

	t.Run("missing subject", func(t *testing.T) {
		mockVerifier := new(mockTokenCookieVerifier)
		mockVerifier.On("VerifyIDToken", mock.Anything, "token").
			Return(&auth.Token{Issuer: infra.MockFirebaseIssuer}, nil)

		c := NewFirebaseClient("project", mockVerifier)

		_, err := c.VerifyToken(context.Background(), "token", "")
		assert.ErrorContains(t, err, "subject")
		mockVerifier.AssertExpectations(t)
	})

	t.Run("identities is not an array", func(t *testing.T) {
		mockVerifier := new(mockTokenCookieVerifier)
		mockVerifier.On("VerifyIDToken", mock.Anything, "token").
			Return(&auth.Token{
				Issuer:  infra.MockFirebaseIssuer,
				Subject: "token_subject",
				Firebase: auth.FirebaseInfo{
					Identities: map[string]interface{}{
						"email": "user@email.com",
					},
				},
			}, nil)

		c := NewFirebaseClient("project", mockVerifier)

		_, err := c.VerifyToken(context.Background(), "token", "")
		assert.Error(t, err)
		mockVerifier.AssertExpectations(t)
	})

	t.Run("email is not a string", func(t *testing.T) {
		mockVerifier := new(mockTokenCookieVerifier)
		mockVerifier.On("VerifyIDToken", mock.Anything, "token").
			Return(&auth.Token{
				Issuer:  infra.MockFirebaseIssuer,
				Subject: "token_subject",
				Firebase: auth.FirebaseInfo{
					Identities: map[string]interface{}{
						"email": []interface{}{42},
					},
				},
			}, nil)

		c := NewFirebaseClient("project", mockVerifier)

		_, err := c.VerifyToken(context.Background(), "token", "")
		assert.Error(t, err)
		mockVerifier.AssertExpectations(t)
	})

	t.Run("sign-in provider", func(t *testing.T) {
		for provider, federated := range map[string]bool{
			"password":      false,
			"phone":         false,
			"anonymous":     false,
			"custom":        false,
			"":              false,
			"google.com":    true,
			"microsoft.com": true,
			"apple.com":     false,
			"saml.acme":     false,
			"oidc.acme":     false,
		} {
			t.Run(provider, func(t *testing.T) {
				providerToken := token
				providerToken.Firebase.SignInProvider = provider

				mockVerifier := new(mockTokenCookieVerifier)
				mockVerifier.On("VerifyIDToken", mock.Anything, "token").
					Return(&providerToken, nil)

				c := NewFirebaseClient("project", mockVerifier)

				identity, err := c.VerifyToken(context.Background(), "token", "")
				assert.NoError(t, err)
				assert.Equal(t, federated, identity.GetSecondFactorExempt())
			})
		}
	})
}
