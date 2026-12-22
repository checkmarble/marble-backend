package cmd

import (
	"testing"

	"github.com/checkmarble/marble-backend/infra"
	"github.com/checkmarble/marble-backend/usecases/auth"
	"github.com/stretchr/testify/require"
)

func TestConfiguredAuthProvidersIgnoresOIDCSettingsWhenFirebaseSelected(t *testing.T) {
	t.Setenv("AUTH_PROVIDER", "firebase")
	t.Setenv("AUTH_OIDC_ISSUER", "https://id.example.test")
	t.Setenv("AUTH_OIDC_CLIENT_ID", "client")

	providers, err := configuredAuthProviders()

	require.NoError(t, err)
	require.Equal(t, auth.TokenProviders{auth.TokenProviderFirebase}, providers)
}

func TestTenantOIDCRequested(t *testing.T) {
	firebase := auth.TokenProviders{auth.TokenProviderFirebase}

	t.Run("instance-wide providers without secrets key", func(t *testing.T) {
		t.Setenv(infra.OidcSecretsKeyEnv, "")

		require.False(t, tenantOIDCRequested(firebase))
	})

	t.Run("instance-wide providers with secrets key", func(t *testing.T) {
		t.Setenv(infra.OidcSecretsKeyEnv, "key")

		require.True(t, tenantOIDCRequested(firebase))
	})

	t.Run("tenant only without secrets key", func(t *testing.T) {
		t.Setenv(infra.OidcSecretsKeyEnv, "")

		require.True(t, tenantOIDCRequested(auth.TokenProviders{}))
	})
}

func TestEnforceSsoEntitlement(t *testing.T) {
	firebase := auth.TokenProviders{auth.TokenProviderFirebase}
	legacy := auth.TokenProviders{auth.TokenProviderOidc}
	firebaseLegacy := auth.TokenProviders{auth.TokenProviderFirebase, auth.TokenProviderOidc}
	tenantOnly := auth.TokenProviders{}

	tests := []struct {
		name           string
		providers      auth.TokenProviders
		tenantOIDC     bool
		sso            bool
		wantProviders  auth.TokenProviders
		wantTenantOIDC bool
		wantErr        bool
	}{
		{name: "firebase without SSO", providers: firebase, wantProviders: firebase},
		{name: "firebase and tenant OIDC with SSO", providers: firebase, tenantOIDC: true, sso: true, wantProviders: firebase, wantTenantOIDC: true},
		{name: "firebase drops tenant OIDC without SSO", providers: firebase, tenantOIDC: true, wantProviders: firebase},
		{name: "firebase drops legacy OIDC without SSO", providers: firebaseLegacy, wantProviders: firebase},
		{name: "legacy OIDC requires SSO", providers: legacy, wantErr: true},
		{name: "tenant only with SSO", providers: tenantOnly, tenantOIDC: true, sso: true, wantProviders: tenantOnly, wantTenantOIDC: true},
		{name: "tenant only requires SSO", providers: tenantOnly, tenantOIDC: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providers, tenantOIDC, err := enforceSsoEntitlement(tt.providers, tt.tenantOIDC, tt.sso)
			if tt.wantErr {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.wantProviders, providers)
			require.Equal(t, tt.wantTenantOIDC, tenantOIDC)
		})
	}
}
