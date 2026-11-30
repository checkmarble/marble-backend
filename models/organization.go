package models

import (
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/pure_utils"
)

type OrganizationEnvironment int

const (
	OrganizationEnvironmentUnknown OrganizationEnvironment = iota
	OrganizationEnvironmentProduction
	OrganizationEnvironmentDemo
	OrganizationEnvironmentStaging
)

func (e OrganizationEnvironment) String() string {
	switch e {
	case OrganizationEnvironmentProduction:
		return "production"
	case OrganizationEnvironmentDemo:
		return "demo"
	case OrganizationEnvironmentStaging:
		return "staging"
	default:
		return "unknown"
	}
}

func ParseOrganizationEnvironment(s string) OrganizationEnvironment {
	switch s {
	case "production":
		return OrganizationEnvironmentProduction
	case "demo":
		return OrganizationEnvironmentDemo
	case "staging":
		return OrganizationEnvironmentStaging
	default:
		return OrganizationEnvironmentUnknown
	}
}

type Organization struct {
	Id       uuid.UUID
	TenantId uuid.UUID

	PublicId uuid.UUID

	// Name of the organization. Because this can be used to map to the organization's ingested data schema, it is unique and immutable.
	Name string

	WhitelistedSubnets []net.IPNet

	// Default timezone used during scenario execution to interpret timestamps, e.g. when extracting a date/time part from a timestamp.
	// Uses a IANA timezone validated with the go time std lib. "UTC" is used if not set.
	DefaultScenarioTimezone *string

	// Flag to enable AI case review.
	// Temporary simple flag before we activate more fine-grained workflows based on organization and inbox.
	AiCaseReviewEnabled bool

	OpenSanctionsConfig  OrganizationOpenSanctionsConfig
	AutoAssignQueueLimit int

	// Flag to enable Sentry session replay capture for this organization (used for test orgs).
	SentryReplayEnabled bool

	// Environment of the organization (production or demo). Used to skip Sentry cron monitoring for demo orgs.
	Environment OrganizationEnvironment

	// Session limits for the web app, in seconds. Nil means the instance default applies.
	SessionMaxAgeSeconds      *int
	SessionIdleTimeoutSeconds *int
}

func (org Organization) GetScreeningProviderFor(feature ScreeningFeature) ScreeningProvider {
	if p, ok := org.OpenSanctionsConfig.Providers[feature]; ok {
		return p
	}
	return ScreeningProviderOpenSanctions
}

// TODO: Add other organization-level configuration options
type OrganizationOpenSanctionsConfig struct {
	Providers      map[ScreeningFeature]ScreeningProvider
	MatchThreshold int
	MatchLimit     int
}

type OrganizationOpenSanctionsConfigUpdateInput struct {
	Providers      map[string]ScreeningProvider
	MatchThreshold *int
	MatchLimit     *int
}

type CreateOrganizationInput struct {
	Name        string
	Environment *OrganizationEnvironment
}

type UpdateOrganizationInput struct {
	DefaultScenarioTimezone *string
	ScreeningConfig         OrganizationOpenSanctionsConfigUpdateInput
	AutoAssignQueueLimit    *int
	SentryReplayEnabled     *bool
	Environment             *OrganizationEnvironment

	SessionMaxAgeSeconds      pure_utils.Null[int]
	SessionIdleTimeoutSeconds pure_utils.Null[int]
}

type SeedOrgConfiguration struct {
	CreateGlobalAdminEmail string
	CreateOrgAdminEmail    string
	CreateOrgName          string
}

type InitOrgInput struct {
	OrgName    string
	AdminEmail string
}

// Timezone returns the organization's default time zone, falling back to UTC
// when it is not set or cannot be loaded.
func (org Organization) Timezone() *time.Location {
	if org.DefaultScenarioTimezone == nil || *org.DefaultScenarioTimezone == "" {
		return time.UTC
	}

	location, err := time.LoadLocation(*org.DefaultScenarioTimezone)
	if err != nil {
		return time.UTC
	}

	return location
}

// Bounds for the organization session limits, in seconds.
const (
	MinSessionMaxAgeSeconds      = 3600      // 1 hour
	MinSessionIdleTimeoutSeconds = 300       // 5 minutes
	MaxSessionDurationSeconds    = 2_592_000 // 30 days
)
