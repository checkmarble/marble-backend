package dto

import (
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/google/uuid"
)

type User struct {
	UserId         string        `json:"user_id"`
	Email          string        `json:"email"`
	RoleBindings   []RoleBinding `json:"roles"` //nolint:tagliatelle
	OrganizationId uuid.UUID     `json:"organization_id"`
	FirstName      string        `json:"first_name"`
	LastName       string        `json:"last_name"`
	Picture        string        `json:"picture"`
	DeletedAt      *time.Time    `json:"deleted_at,omitempty"`
	TfaEnabled     *bool         `json:"tfa_enabled,omitempty"`
}

// UserRef identifies the user who performed an action, with the name to show for them.
type UserRef struct {
	UserId string `json:"user_id"`
	Name   string `json:"name"`
}

func AdaptUserRef(ref *models.UserRef) *UserRef {
	if ref == nil {
		return nil
	}
	return &UserRef{UserId: string(ref.UserId), Name: ref.Name}
}

type TenantUser struct {
	UserId         string    `json:"user_id"`
	Email          string    `json:"email"`
	OrganizationId uuid.UUID `json:"organization_id"`
	FirstName      string    `json:"first_name"`
	LastName       string    `json:"last_name"`
	Picture        string    `json:"picture"`
	// RoleBindings are the user's role bindings in the listed organization,
	// which may not be its home organization.
	RoleBindings []RoleBinding `json:"roles"` //nolint:tagliatelle
}

type TenantUsersResponse struct {
	Users []TenantUser `json:"users"`
}

func AdaptTenantUserDto(grant models.OrganizationUserGrant) TenantUser {
	user := grant.User
	return TenantUser{
		UserId:         string(user.UserId),
		Email:          user.Email,
		OrganizationId: user.OrganizationId,
		FirstName:      user.FirstName,
		LastName:       user.LastName,
		Picture:        user.Picture,
		RoleBindings:   pure_utils.Map(grant.RoleBindings, AdaptRoleBinding),
	}
}

func AdaptUserDto(user models.User) User {
	return User{
		UserId:         string(user.UserId),
		Email:          user.Email,
		RoleBindings:   pure_utils.Map(user.RoleBindings, AdaptRoleBinding),
		OrganizationId: user.OrganizationId,
		FirstName:      user.FirstName,
		LastName:       user.LastName,
		Picture:        user.Picture,
		DeletedAt:      user.DeletedAt,
		TfaEnabled:     user.TfaEnabled,
	}
}

type CreateUser struct {
	Email          string        `json:"email"`
	RoleBindings   []RoleBinding `json:"roles"` //nolint:tagliatelle
	OrganizationId uuid.UUID     `json:"organization_id"`
	FirstName      string        `json:"first_name"`
	LastName       string        `json:"last_name"`
}

type UpdateUser struct {
	Email        *string        `json:"email"`
	RoleBindings *[]RoleBinding `json:"roles"` //nolint:tagliatelle
	FirstName    *string        `json:"first_name"`
	LastName     *string        `json:"last_name"`
}

type UserGrantDto struct {
	OrganizationId uuid.UUID     `json:"organization_id"`
	TenantId       uuid.UUID     `json:"tenant_id"`
	RoleBindings   []RoleBinding `json:"roles"` //nolint:tagliatelle
}

// UserWithGrants is a user listed with `with_grants=true`.
type UserWithGrants struct {
	User
	Grants []UserGrantDto `json:"grants"`
}

func AdaptUserWithGrantsDto(user models.User, grants []models.Grant) UserWithGrants {
	return UserWithGrants{
		User:   AdaptUserDto(user),
		Grants: pure_utils.Map(grants, AdaptUserGrantDto),
	}
}

func AdaptUserGrantDto(grant models.Grant) UserGrantDto {
	return UserGrantDto{
		OrganizationId: grant.OrganizationId,
		TenantId:       grant.TenantId,
		RoleBindings:   pure_utils.Map(grant.RoleBindings, AdaptRoleBinding),
	}
}

// ReplaceOrganizationGrant replaces the role bindings of a user in an
// organization of its tenant. An empty list removes them all.
type ReplaceOrganizationGrant struct {
	RoleBindings []RoleBinding `json:"roles" binding:"required"` //nolint:tagliatelle
}

func AdaptCreateUser(dto CreateUser) models.CreateUser {
	return models.CreateUser{
		Email:          dto.Email,
		RoleBindings:   pure_utils.Map(dto.RoleBindings, AdaptRoleBindingInput),
		OrganizationId: dto.OrganizationId,
		FirstName:      dto.FirstName,
		LastName:       dto.LastName,
	}
}

func AdaptUpdateUser(dto UpdateUser, userId string) models.UpdateUser {
	var updatedBindings *[]models.RoleBinding
	if dto.RoleBindings != nil {
		bindings := pure_utils.Map(*dto.RoleBindings, AdaptRoleBindingInput)
		updatedBindings = &bindings
	}

	return models.UpdateUser{
		UserId:       userId,
		Email:        dto.Email,
		RoleBindings: updatedBindings,
		FirstName:    dto.FirstName,
		LastName:     dto.LastName,
	}
}
