package dto

import (
	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
)

type Identity struct {
	UserId    string `json:"user_id,omitempty"`
	Email     string `json:"email,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`

	ApiKeyId   string `json:"api_key_id,omitempty"`
	ApiKeyName string `json:"api_key_name,omitempty"`
}

type Credentials struct {
	ActorIdentity  Identity            `json:"actor_identity"`
	OrganizationId uuid.UUID           `json:"organization_id"`
	AuthTenantId   uuid.UUID           `json:"auth_tenant_id,omitempty"`
	Permissions    []models.Permission `json:"permissions"`
	// Roles is informative: authorization is resolved from grants on every request.
	Roles              []models.Role `json:"roles,omitempty"`
	UsedSecondFactor   bool          `json:"used_second_factor"`
	SecondFactorExempt bool          `json:"second_factor_exempt,omitempty"`
}

type CredentialsResponse struct {
	Credentials Credentials                `json:"credentials"`
	Sections    map[models.AppSection]bool `json:"sections"`
}

func AdaptCredentialsResponse(creds models.Credentials) (CredentialsResponse, error) {
	credentials, err := AdaptCredentialDto(creds)
	if err != nil {
		return CredentialsResponse{}, err
	}

	return CredentialsResponse{
		Credentials: credentials,
		Sections:    models.RoleBindingsSections(creds.RoleBindings, creds.RoleBindingBundle),
	}, nil
}

func AdaptCredentialDto(creds models.Credentials) (Credentials, error) {
	return Credentials{
		ActorIdentity: Identity{
			UserId:     string(creds.ActorIdentity.UserId),
			Email:      creds.ActorIdentity.Email,
			FirstName:  creds.ActorIdentity.FirstName,
			LastName:   creds.ActorIdentity.LastName,
			ApiKeyId:   creds.ActorIdentity.ApiKeyId,
			ApiKeyName: creds.ActorIdentity.ApiKeyName,
		},
		OrganizationId:     creds.OrganizationId,
		AuthTenantId:       creds.AuthTenantId,
		Permissions:        creds.Permissions,
		Roles:              models.RoleNames(creds.RoleBindings),
		UsedSecondFactor:   creds.RoleBindingBundle.UsedSecondFactor,
		SecondFactorExempt: creds.RoleBindingBundle.SecondFactorExempt,
	}, nil
}

func AdaptCredential(dto Credentials) models.Credentials {
	return models.Credentials{
		ActorIdentity: models.Identity{
			UserId:     models.UserId(dto.ActorIdentity.UserId),
			Email:      dto.ActorIdentity.Email,
			FirstName:  dto.ActorIdentity.FirstName,
			LastName:   dto.ActorIdentity.LastName,
			ApiKeyId:   dto.ActorIdentity.ApiKeyId,
			ApiKeyName: dto.ActorIdentity.ApiKeyName,
		},
		OrganizationId: dto.OrganizationId,
		AuthTenantId:   dto.AuthTenantId,
		Permissions:    dto.Permissions,
		RoleBindingBundle: models.RoleBindingBundle{
			UsedSecondFactor:   dto.UsedSecondFactor,
			SecondFactorExempt: dto.SecondFactorExempt,
		},
	}
}
