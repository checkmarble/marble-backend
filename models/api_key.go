package models

import (
	"time"

	"github.com/google/uuid"
)

type ApiKey struct {
	Id             string
	CreatedAt      time.Time
	Description    string
	Hash           []byte
	OrganizationId uuid.UUID
	Prefix         string
	RoleBindings   []RoleBinding
	// UserId is set for personal access tokens, which act on behalf of a user.
	UserId *UserId
	// Permissions are only set for personal access tokens, which do not have
	// grants. They only apply as far as the user holds them.
	Permissions []Permission

	DisplayString string
}

type CreateApiKeyInput struct {
	Description    string
	OrganizationId uuid.UUID
	RoleBindings   []RoleBinding
}

type CreatedApiKey struct {
	ApiKey
	Key string
}
