package models

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

type UserId string

type User struct {
	UserId       UserId
	Email        string
	RoleBindings []RoleBinding
	// TODO(MAR-2251): remove OrganizationId after legacy JWT expiry; use grants.
	OrganizationId uuid.UUID
	TenantId       uuid.UUID
	FirstName      string
	LastName       string
	DeletedAt      *time.Time

	// Currently only used to control display of the AI assist button in the UI - DO NOT use for anything else as it will be removed
	AiAssistEnabled bool
	Picture         string

	// TfaEnabled reflects whether the user has at least one multi-factor
	// authentication factor enrolled with the identity provider. It is only
	// populated on demand (it requires an identity provider round-trip) and is
	// nil when not computed, so a nil value must not be read as "no MFA".
	TfaEnabled *bool
}

func (u User) FullName() string {
	if u.FirstName == "" && u.LastName == "" {
		return ""
	}
	return u.FirstName + " " + u.LastName
}

// DisplayName is the user's full name, or their email if they have no name.
func (u User) DisplayName() string {
	if name := strings.TrimSpace(u.FullName()); name != "" {
		return name
	}
	return u.Email
}

// UserRef identifies the user who performed an action, with the name to show for them.
type UserRef struct {
	UserId UserId
	Name   string
}

type CreateUser struct {
	Email          string
	RoleBindings   []RoleBinding
	OrganizationId uuid.UUID
	FirstName      string
	LastName       string
}

type UpdateUser struct {
	UserId       string
	Email        *string
	RoleBindings *[]RoleBinding
	FirstName    *string
	LastName     *string
}
