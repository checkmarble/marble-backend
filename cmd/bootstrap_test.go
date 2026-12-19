package cmd

import (
	"flag"
	"io"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/stretchr/testify/require"
)

func bootstrapEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestParseBootstrapFlags(t *testing.T) {
	withSecret := bootstrapEnv(map[string]string{BootstrapOIDCClientSecretEnv: "secret"})

	t.Run("organization with OIDC", func(t *testing.T) {
		cfg, err := parseBootstrapFlags([]string{
			"-org-name", "Acme",
			"-org-admin-email", "owner@acme.test",
			"-oidc-issuer", "https://id.acme.test",
			"-oidc-client-id", "client",
			"-oidc-scopes", "openid, email,,",
			"-oidc-extra-param", "prompt=login",
			"-oidc-extra-param", "hd=acme.test",
			"-oidc-email-claim", "upn",
			"-oidc-sso-enabled",
			"-oidc-domain", "acme.test",
			"-oidc-domain", "acme.example",
		}, withSecret, io.Discard)
		require.NoError(t, err)

		require.Equal(t, "Acme", cfg.orgName)
		require.Equal(t, "owner@acme.test", cfg.orgAdminEmail)
		require.NotNil(t, cfg.oidc)

		input := cfg.oidc.input

		require.Equal(t, "https://id.acme.test", input.Issuer)
		require.Equal(t, "client", input.ClientId)
		require.Equal(t, "secret", *input.ClientSecret)
		require.Equal(t, []string{"openid", "email"}, input.Scopes)
		require.Equal(t, map[string]string{"prompt": "login", "hd": "acme.test"}, input.ExtraParams)
		require.Equal(t, "upn", input.EmailClaim)
		require.True(t, input.SsoEnabled)
		require.Equal(t, []string{"acme.test", "acme.example"}, cfg.oidc.domains)
	})

	t.Run("SSO is enabled unless explicitly disabled", func(t *testing.T) {
		args := []string{"-org-name", "Acme", "-oidc-issuer", "https://id.acme.test", "-oidc-client-id", "client"}

		cfg, err := parseBootstrapFlags(args, withSecret, io.Discard)
		require.NoError(t, err)
		require.True(t, cfg.oidc.input.SsoEnabled)

		cfg, err = parseBootstrapFlags(append(args, "-oidc-sso-enabled=false"), withSecret, io.Discard)
		require.NoError(t, err)
		require.False(t, cfg.oidc.input.SsoEnabled)
	})

	t.Run("domains alone keep the stored configuration", func(t *testing.T) {
		cfg, err := parseBootstrapFlags([]string{"-org-name", "Acme", "-oidc-domain", "acme.test"}, bootstrapEnv(nil), io.Discard)
		require.NoError(t, err)

		require.NotNil(t, cfg.oidc)
		require.Nil(t, cfg.oidc.input)
		require.Equal(t, []string{"acme.test"}, cfg.oidc.domains)
	})

	t.Run("organization without OIDC", func(t *testing.T) {
		cfg, err := parseBootstrapFlags([]string{"-org-name", "Acme"}, bootstrapEnv(nil), io.Discard)
		require.NoError(t, err)

		require.Equal(t, "Acme", cfg.orgName)
		require.Nil(t, cfg.oidc)
	})

	t.Run("help", func(t *testing.T) {
		_, err := parseBootstrapFlags([]string{"-h"}, bootstrapEnv(nil), io.Discard)
		require.ErrorIs(t, err, flag.ErrHelp)
	})

	for _, tt := range []struct {
		name    string
		args    []string
		env     map[string]string
		wantErr string
	}{
		{name: "no arguments", args: nil, wantErr: "-org-name is required"},
		{name: "positional arguments", args: []string{"-org-name", "Acme", "extra"}, wantErr: "unexpected arguments"},
		{name: "org admin without org", args: []string{"-org-admin-email", "d@e.f"}, wantErr: "-org-name is required"},
		{name: "OIDC without org", args: []string{"-oidc-issuer", "https://id.test"}, wantErr: "-org-name is required"},
		{name: "OIDC without client ID", args: []string{"-org-name", "Acme", "-oidc-issuer", "https://id.test"}, wantErr: "-oidc-client-id are required"},
		{name: "OIDC without secret", args: []string{"-org-name", "Acme", "-oidc-issuer", "https://id.test", "-oidc-client-id", "client"}, wantErr: BootstrapOIDCClientSecretEnv},
		{name: "malformed extra param", args: []string{"-org-name", "Acme", "-oidc-extra-param", "novalue"}, wantErr: "expected key=value"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseBootstrapFlags(tt.args, bootstrapEnv(tt.env), io.Discard)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestValidateBootstrapOIDC(t *testing.T) {
	unlicensed := usecases.SeedUseCase{}

	t.Run("nothing to validate outside tenant-only mode", func(t *testing.T) {
		require.NoError(t, validateBootstrapOIDC(unlicensed, bootstrapConfig{orgName: "Acme"}))
	})

	t.Run("tenant-only mode requires the SSO license", func(t *testing.T) {
		err := validateBootstrapOIDC(unlicensed, bootstrapConfig{orgName: "Acme", tenantOnly: true})
		require.ErrorIs(t, err, models.ForbiddenError)
	})

	t.Run("tenant-only mode rejects disabled SSO", func(t *testing.T) {
		cfg := bootstrapConfig{
			orgName:    "Acme",
			tenantOnly: true,
			oidc:       &bootstrapOIDCConfig{input: &usecases.TenantOIDCConfigurationInput{SsoEnabled: false}},
		}

		require.ErrorContains(t, validateBootstrapOIDC(unlicensed, cfg), "-oidc-sso-enabled cannot be false")
	})
}
