package dto

import "github.com/checkmarble/marble-backend/models"

type OidcConfiguration struct {
	Issuer          string            `json:"issuer"`
	ClientId        string            `json:"client_id"`
	ClientSecretSet bool              `json:"client_secret_set"`
	Scopes          []string          `json:"scopes"`
	ExtraParams     map[string]string `json:"extra_params"`
	EmailClaim      string            `json:"email_claim"`
	SsoEnabled      bool              `json:"sso_enabled"`
}

type PutOidcConfiguration struct {
	Issuer       string            `json:"issuer" binding:"required"`
	ClientId     string            `json:"client_id" binding:"required"`
	ClientSecret *string           `json:"client_secret"`
	Scopes       []string          `json:"scopes"`
	ExtraParams  map[string]string `json:"extra_params"`
	EmailClaim   string            `json:"email_claim"`
	SsoEnabled   *bool             `json:"sso_enabled"`
}

func AdaptOidcConfiguration(c models.TenantOIDCConfiguration) OidcConfiguration {
	return OidcConfiguration{
		Issuer:          c.Issuer,
		ClientId:        c.ClientId,
		ClientSecretSet: true, // a stored configuration always has a secret
		Scopes:          c.Scopes,
		ExtraParams:     c.ExtraParams,
		EmailClaim:      c.EmailClaim,
		SsoEnabled:      c.SsoEnabled,
	}
}
