package postgres

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/checkmarble/marble-backend/models"
	crdberrors "github.com/cockroachdb/errors"
)

func (db *Database) GetOrganizationByID(ctx context.Context, organizationID uuid.UUID) (models.Organization, error) {
	query := `
		SELECT id, name, tenant_id, default_scenario_timezone, session_max_age_seconds, session_idle_timeout_seconds
		FROM organizations
		WHERE id = $1
	`

	var organization models.Organization
	err := db.pool.QueryRow(ctx, query, organizationID).Scan(
		&organization.Id,
		&organization.Name,
		&organization.TenantId,
		&organization.DefaultScenarioTimezone,
		&organization.SessionMaxAgeSeconds,
		&organization.SessionIdleTimeoutSeconds,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.Organization{}, models.NotFoundError
	}
	if err != nil {
		return models.Organization{}, crdberrors.Errorf("pool.QueryRow error: %w", err)
	}
	return organization, nil
}
