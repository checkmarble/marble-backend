package dto

import (
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

type ApiKey struct {
	Id             string        `json:"id"`
	CreatedAt      time.Time     `json:"created_at"`
	Description    string        `json:"description"`
	OrganizationId uuid.UUID     `json:"organization_id"`
	Prefix         string        `json:"prefix"`
	RoleBindings   []RoleBinding `json:"roles"` //nolint:tagliatelle
	// UserId and Permissions are set for personal access tokens.
	UserId      *string             `json:"user_id,omitempty"`
	Permissions []models.Permission `json:"permissions,omitempty"`
}

func AdaptApiKeyDto(apiKey models.ApiKey) ApiKey {
	var userId *string
	if apiKey.UserId != nil {
		userId = utils.Ptr(string(*apiKey.UserId))
	}

	return ApiKey{
		UserId:         userId,
		Permissions:    apiKey.Permissions,
		Id:             apiKey.Id,
		CreatedAt:      apiKey.CreatedAt,
		Description:    apiKey.Description,
		OrganizationId: apiKey.OrganizationId,
		Prefix:         apiKey.Prefix,
		RoleBindings:   pure_utils.Map(apiKey.RoleBindings, AdaptRoleBinding),
	}
}

type CreatedApiKey struct {
	ApiKey
	Key string `json:"key"`
}

func AdaptCreatedApiKeyDto(apiKey models.CreatedApiKey) CreatedApiKey {
	return CreatedApiKey{
		ApiKey: AdaptApiKeyDto(apiKey.ApiKey),
		Key:    apiKey.Key,
	}
}

type CreatePersonalAccessTokenBody struct {
	Description string              `json:"description"`
	Permissions []models.Permission `json:"permissions"`
}

type UpdatePersonalAccessTokenBody struct {
	Permissions []models.Permission `json:"permissions"`
}

type CreateApiKeyBody struct {
	Description  string        `json:"description"`
	RoleBindings []RoleBinding `json:"roles,omitempty"` //nolint:tagliatelle
}
