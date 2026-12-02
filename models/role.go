package models

import (
	"bytes"
	"encoding/json"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

type RbacRole struct {
	Id             uuid.UUID
	OrgId          uuid.UUID
	Slug           string
	Name           string
	Permissions    []Permission
	HiddenSections []AppSection
}

type RoleBindingConditions struct {
	NotBefore        *time.Time      `json:"notBefore,omitempty"`        //nolint:tagliatelle
	NotAfter         *time.Time      `json:"notAfter,omitempty"`         //nolint:tagliatelle
	DayOfWeek        *[]time.Weekday `json:"dayOfWeek,omitempty"`        //nolint:tagliatelle
	TimeOfDay        *TimeOfDayRange `json:"timeOfDay,omitempty"`        //nolint:tagliatelle
	UsedSecondFactor *bool           `json:"usedSecondFactor,omitempty"` //nolint:tagliatelle
	Networks         []Subnet        `json:"networks,omitempty"`
}

// Normalize drops the conditions that do not restrict anything, so they are
// neither stored nor considered as caveats.
func (conditions RoleBindingConditions) Normalize() RoleBindingConditions {
	if conditions.DayOfWeek != nil && len(*conditions.DayOfWeek) == 0 {
		conditions.DayOfWeek = nil
	}
	if conditions.UsedSecondFactor != nil && !*conditions.UsedSecondFactor {
		conditions.UsedSecondFactor = nil
	}
	if len(conditions.Networks) == 0 {
		conditions.Networks = nil
	}

	return conditions
}

func (conditions RoleBindingConditions) IsEmpty() bool {
	conditions = conditions.Normalize()

	return conditions.NotBefore == nil &&
		conditions.NotAfter == nil &&
		conditions.DayOfWeek == nil &&
		conditions.TimeOfDay == nil &&
		conditions.UsedSecondFactor == nil &&
		len(conditions.Networks) == 0
}

func (conditions RoleBindingConditions) Validate() error {
	if conditions.NotBefore != nil && conditions.NotAfter != nil && !conditions.NotBefore.Before(*conditions.NotAfter) {
		return errors.Errorf("notBefore must be before notAfter: %w", BadParameterError)
	}
	if conditions.TimeOfDay != nil {
		if err := conditions.TimeOfDay.Validate(); err != nil {
			return err
		}
	}
	if conditions.DayOfWeek != nil {
		for _, day := range *conditions.DayOfWeek {
			if day < time.Sunday || day > time.Saturday {
				return errors.Errorf("invalid day of week %d, expected 0 (Sunday) to 6 (Saturday): %w",
					int(day), BadParameterError)
			}
		}
	}

	return nil
}

type RoleBinding struct {
	Id             uuid.UUID
	TenantId       uuid.UUID
	OrgId          uuid.UUID
	UserId         *UserId
	ApiKeyId       *uuid.UUID
	Role           Role
	CustomRoleId   *uuid.UUID
	Conditions     RoleBindingConditions
	Permissions    []Permission
	HiddenSections []AppSection
}

// RequireRolesFeature reports whether binding these roles needs the user
// roles license: anything beyond a single native role without conditions.
func RequireRolesFeature(bindings []RoleBinding) bool {
	if len(bindings) > 1 {
		return true
	}

	for _, binding := range bindings {
		if binding.Role.IsCustom() || !binding.Conditions.IsEmpty() {
			return true
		}
	}

	return false
}

// Clock is the time source caveats are evaluated against, satisfied by
// repositories/clock.Clock.
type Clock interface {
	Now() time.Time
}

// RoleBindingBundle holds what the caveats of role bindings are evaluated
// against.
type RoleBindingBundle struct {
	// Clock is the time source caveats are evaluated against. A nil clock
	// means the current time.
	Clock            Clock
	UsedSecondFactor bool
	// SecondFactorExempt is set for principals whose second factor cannot be
	// observed (API keys, SSO), for which the second factor caveat is not
	// enforced. Bindings can be shared between users and API keys, so the
	// caveat is accepted on any binding and only skipped at evaluation.
	SecondFactorExempt bool
	// ClientIp is resolved on every request and is never part of the token.
	ClientIp net.IP
	// Location is the time zone of the organization the caveats are evaluated
	// for, used for calendar-based caveats. A nil location means UTC.
	Location *time.Location
	// Potential evaluates the caveats of a principal outside of its own
	// requests, for instance to check whether a user can be assigned a case.
	// Caveats depending on the request (second factor, network) or on when it
	// is made (day of week, time of day) are then considered satisfied, while
	// the validity period of the binding is still enforced.
	Potential bool
}

// Now returns the time caveats are evaluated at.
func (bundle RoleBindingBundle) Now() time.Time {
	if bundle.Clock == nil {
		return time.Now()
	}

	return bundle.Clock.Now()
}

// Local returns a time in the bundle's time zone, or in UTC when no time zone
// is known.
func (bundle RoleBindingBundle) Local(t time.Time) time.Time {
	if bundle.Location == nil {
		return t.In(time.UTC)
	}

	return t.In(bundle.Location)
}

func (b RoleBinding) IsActive(bundle RoleBindingBundle) bool {
	now := bundle.Now()
	localNow := bundle.Local(now)

	if b.Conditions.NotBefore != nil && now.Before(*b.Conditions.NotBefore) {
		return false
	}
	if b.Conditions.NotAfter != nil && now.After(*b.Conditions.NotAfter) {
		return false
	}

	if bundle.Potential {
		return true
	}

	// An empty list of week days is unrestricted, like an empty list of
	// networks. Days are evaluated in the organization's time zone if
	// available.
	if b.Conditions.DayOfWeek != nil && len(*b.Conditions.DayOfWeek) > 0 &&
		!slices.Contains(*b.Conditions.DayOfWeek, localNow.Weekday()) {
		return false
	}
	// The time of day is also evaluated in the organization's time zone.
	if b.Conditions.TimeOfDay != nil && !b.Conditions.TimeOfDay.Contains(localNow) {
		return false
	}
	if b.Conditions.UsedSecondFactor != nil && *b.Conditions.UsedSecondFactor &&
		!bundle.SecondFactorExempt && !bundle.UsedSecondFactor {
		return false
	}

	// Like the organization allowed networks guard, an empty list is
	// unrestricted, and an unknown client IP fails open.
	if len(b.Conditions.Networks) > 0 && bundle.ClientIp != nil {
		inNetworks := slices.ContainsFunc(b.Conditions.Networks, func(subnet Subnet) bool {
			return subnet.Contains(bundle.ClientIp)
		})

		if !inNetworks {
			return false
		}
	}

	return true
}

// Equivalent reports whether two bindings grant the same role under the same
// conditions. Conditions are compared through their stored JSON form, which
// covers every caveat, after normalizing timestamps: the same instant may be
// read back from the database with a different offset than it was given.
func (b RoleBinding) Equivalent(other RoleBinding) bool {
	if b.Role != other.Role {
		return false
	}

	left, errLeft := json.Marshal(b.Conditions.normalized())
	right, errRight := json.Marshal(other.Conditions.normalized())

	return errLeft == nil && errRight == nil && bytes.Equal(left, right)
}

func (conditions RoleBindingConditions) normalized() RoleBindingConditions {
	if conditions.NotBefore != nil {
		notBefore := conditions.NotBefore.UTC()
		conditions.NotBefore = &notBefore
	}
	if conditions.NotAfter != nil {
		notAfter := conditions.NotAfter.UTC()
		conditions.NotAfter = &notAfter
	}

	return conditions
}

// AppliesTo reports whether the binding grants its role when acting within
// the given organization (and its tenant). Without an organization, only
// platform-scoped bindings apply.
func (b RoleBinding) AppliesTo(orgId, tenantId uuid.UUID) bool {
	if orgId == uuid.Nil {
		return b.OrgId == uuid.Nil && b.TenantId == uuid.Nil
	}

	return b.OrgId == orgId || (b.TenantId != uuid.Nil && b.TenantId == tenantId)
}

func ScopeRoleBindings(bindings []RoleBinding, orgId, tenantId uuid.UUID) []RoleBinding {
	scoped := make([]RoleBinding, 0, len(bindings))

	for _, binding := range bindings {
		if binding.AppliesTo(orgId, tenantId) {
			scoped = append(scoped, binding)
		}
	}

	return scoped
}

// ScopeAuthRoleBindings scopes role bindings for credentials authenticated
// through a tenant's identity provider, which never receive platform-wide
// bindings.
func ScopeAuthRoleBindings(bindings []RoleBinding, orgId, tenantId, authTenantId uuid.UUID) []RoleBinding {
	if orgId == uuid.Nil && authTenantId != uuid.Nil {
		return []RoleBinding{}
	}

	return ScopeRoleBindings(bindings, orgId, tenantId)
}

func (b RoleBinding) RoleName() Role {
	return b.Role
}

func NewNativeRoleBinding(role Role) RoleBinding {
	return RoleBinding{Role: role, Permissions: role.Permissions(), HiddenSections: role.HiddenSections()}
}

func RoleNames(bindings []RoleBinding) []Role {
	roles := make([]Role, 0, len(bindings))

	for _, binding := range bindings {
		if role := binding.RoleName(); role != "" && !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}

	return roles
}

func NativeRoleBindings(roles []Role) []RoleBinding {
	bindings := make([]RoleBinding, 0, len(roles))

	for _, role := range roles {
		bindings = append(bindings, NewNativeRoleBinding(role))
	}

	return bindings
}

// LegacyRoleValue returns the value stored in the singular role column for
// rollback compatibility. The legacy schema can represent only one native
// role, so the first native binding is used.
func LegacyRoleValue(bindings []RoleBinding) int {
	values := map[Role]int{
		SYSTEM:       0,
		VIEWER:       1,
		BUILDER:      2,
		PUBLISHER:    3,
		ADMIN:        4,
		API_CLIENT:   5,
		MARBLE_ADMIN: 6,
		ANALYST:      9,
	}

	for _, binding := range bindings {
		if value, ok := values[binding.Role]; ok {
			return value
		}
	}

	return 0
}

type Role string

var CUSTOM_ROLE_PATTERN = regexp.MustCompile(`^org/[a-zA-Z\.]+$`)

func (r Role) IsCustom() bool {
	return strings.HasPrefix(string(r), "org/")
}

func (r Role) IsValidCustom() bool {
	return CUSTOM_ROLE_PATTERN.MatchString(string(r))
}

// Do not remove or reorder entries here, even if a role if deleted, since the
// value is used for identity.
const (
	SYSTEM       Role = "SYSTEM"
	VIEWER       Role = "VIEWER"
	BUILDER      Role = "BUILDER"
	PUBLISHER    Role = "PUBLISHER"
	ADMIN        Role = "ADMIN"
	API_CLIENT   Role = "API_CLIENT"
	MARBLE_ADMIN Role = "MARBLE_ADMIN"
	ANALYST      Role = "ANALYST"
	TENANT_ADMIN Role = "TENANT_ADMIN"

	OIDC_CONFIG_EDITOR Role = "OIDC_CONFIG_EDITOR"
)

func GetValidUserRoles() []Role {
	return []Role{
		VIEWER,
		BUILDER,
		PUBLISHER,
		ADMIN,
		MARBLE_ADMIN,
		ANALYST,
	}
}

func GetValidOrganizationGrantRoles() []Role {
	return []Role{
		VIEWER,
		BUILDER,
		PUBLISHER,
		ADMIN,
		ANALYST,
	}
}

func (r Role) String() string {
	return string(r)
}

// RoleFromString parses a native role name, returning an empty role for
// unknown or internal (SYSTEM) roles.
func RoleFromString(s string) Role {
	switch role := Role(s); role {
	case VIEWER, BUILDER, PUBLISHER, ADMIN, API_CLIENT, MARBLE_ADMIN, ANALYST, TENANT_ADMIN, OIDC_CONFIG_EDITOR:
		return role
	}
	return ""
}

func (r Role) Permissions() []Permission {
	permissions := ROLES_PERMISSIONS[r]
	if permissions == nil {
		return []Permission{}
	}
	return permissions
}

func (r Role) HasPermission(permission Permission) bool {
	return slices.Contains(r.Permissions(), permission)
}
