package dbmodels

import (
	"encoding/json"
	"net"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

type DBOrganizationResult struct {
	Id                      uuid.UUID       `db:"id"`
	TenantId                uuid.UUID       `db:"tenant_id"`
	PublicId                uuid.UUID       `db:"public_id"`
	DeletedAt               *int            `db:"deleted_at"`
	Name                    string          `db:"name"`
	AllowedNetworks         []net.IPNet     `db:"allowed_networks"`
	AiCaseReviewEnabled     bool            `db:"ai_case_review_enabled"`
	DefaultScenarioTimezone *string         `db:"default_scenario_timezone"`
	ScreeningProviders      json.RawMessage `db:"screening_providers"`
	ScreeningThreshold      int             `db:"sanctions_threshold"`
	ScreeningLimit          int             `db:"sanctions_limit"`
	AutoAssignQueueLimit    int             `db:"auto_assign_queue_limit"`
	SentryReplayEnabled     bool            `db:"sentry_replay_enabled"`
	Environment             string          `db:"environment"`

	SessionMaxAgeSeconds      *int `db:"session_max_age_seconds"`
	SessionIdleTimeoutSeconds *int `db:"session_idle_timeout_seconds"`
}

const TABLE_ORGANIZATION = "organizations"

var ColumnsSelectOrganization = utils.ColumnList[DBOrganizationResult]()

func AdaptOrganization(db DBOrganizationResult) (models.Organization, error) {
	screeningProviders := make(map[models.ScreeningFeature]models.ScreeningProvider)

	if err := json.Unmarshal(db.ScreeningProviders, &screeningProviders); err != nil {
		return models.Organization{}, err
	}

	return models.Organization{
		Id:                      db.Id,
		TenantId:                db.TenantId,
		PublicId:                db.PublicId,
		Name:                    db.Name,
		WhitelistedSubnets:      db.AllowedNetworks,
		AiCaseReviewEnabled:     db.AiCaseReviewEnabled,
		DefaultScenarioTimezone: db.DefaultScenarioTimezone,
		OpenSanctionsConfig: models.OrganizationOpenSanctionsConfig{
			Providers:      screeningProviders,
			MatchThreshold: db.ScreeningThreshold,
			MatchLimit:     db.ScreeningLimit,
		},
		AutoAssignQueueLimit: db.AutoAssignQueueLimit,
		SentryReplayEnabled:  db.SentryReplayEnabled,
		Environment:          models.ParseOrganizationEnvironment(db.Environment),

		SessionMaxAgeSeconds:      db.SessionMaxAgeSeconds,
		SessionIdleTimeoutSeconds: db.SessionIdleTimeoutSeconds,
	}, nil
}

type DbOrganizationWhitelistedSubnets struct {
	AllowedNetworks []net.IPNet `db:"allowed_networks"`
}

func AdaptOrganizationWhitelistedSubnets(db DbOrganizationWhitelistedSubnets) ([]net.IPNet, error) {
	return db.AllowedNetworks, nil
}
