package repositories

import (
	"context"
	"fmt"
	"net"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type OrganizationRepository interface {
	// organization
	AllOrganizations(ctx context.Context, exec Executor) ([]models.Organization, error)
	GetOrganizationById(ctx context.Context, exec Executor, organizationId uuid.UUID) (models.Organization, error)
	CreateOrganization(
		ctx context.Context,
		exec Executor,
		newOrganizationId uuid.UUID,
		input models.CreateOrganizationInput) error
	UpdateOrganization(ctx context.Context, exec Executor, orgId uuid.UUID,
		updateOrganization models.UpdateOrganizationInput) error
	DeleteOrganization(ctx context.Context, exec Executor, organizationId uuid.UUID) error
	DeleteOrganizationDecisionRulesAsync(ctx context.Context, exec Executor, organizationId uuid.UUID)
	GetOrganizationFeatureAccess(ctx context.Context, exec Executor, organizationId uuid.UUID) (
		models.DbStoredOrganizationFeatureAccess, error,
	)
	UpdateOrganizationFeatureAccess(
		ctx context.Context,
		exec Executor,
		updateFeatureAccess models.UpdateOrganizationFeatureAccessInput,
	) error
	HasOrganizations(ctx context.Context, exec Executor) (bool, error)
	UpdateOrganizationAllowedNetworks(ctx context.Context, exec Executor, orgId uuid.UUID,
		subnets []net.IPNet) ([]net.IPNet, error)
	ReassignOrganizationsToTenant(ctx context.Context, exec Executor, targetId uuid.UUID, sourceIds []uuid.UUID) error
}

func (repo *MarbleDbRepository) LockOrganizationTenant(ctx context.Context, tx Transaction, organizationID uuid.UUID) (uuid.UUID, error) {
	if err := validateMarbleDbExecutor(tx); err != nil {
		return uuid.Nil, err
	}
	return SqlToRow(ctx, tx, NewQueryBuilder().Select("tenant_id").
		From(dbmodels.TABLE_ORGANIZATION).Where(squirrel.Eq{"id": organizationID, "deleted_at": nil}).
		Suffix("FOR SHARE"), func(row pgx.CollectableRow) (uuid.UUID, error) {
		var id uuid.UUID
		err := row.Scan(&id)
		return id, err
	})
}

func (repo *MarbleDbRepository) ReassignOrganizationsToTenant(
	ctx context.Context,
	exec Executor,
	targetId uuid.UUID,
	sourceIds []uuid.UUID,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Update(dbmodels.TABLE_ORGANIZATION).
		Set("tenant_id", targetId).
		Where(squirrel.Eq{"tenant_id": sourceIds}))
}

func (repo *MarbleDbRepository) AllOrganizations(ctx context.Context, exec Executor) ([]models.Organization, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	return SqlToListOfModels(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.ColumnsSelectOrganization...).
			From(dbmodels.TABLE_ORGANIZATION).
			OrderBy("id"),
		dbmodels.AdaptOrganization,
	)
}

func (repo *MarbleDbRepository) GetOrganizationById(ctx context.Context,
	exec Executor, organizationId uuid.UUID,
) (models.Organization, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.Organization{}, err
	}

	return SqlToModel(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.ColumnsSelectOrganization...).
			From(dbmodels.TABLE_ORGANIZATION).
			Where("id = ?", organizationId),
		dbmodels.AdaptOrganization,
	)
}

func (repo *MarbleDbRepository) CreateOrganization(
	ctx context.Context,
	exec Executor,
	newOrganizationId uuid.UUID,
	input models.CreateOrganizationInput,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	var environment models.OrganizationEnvironment
	if input.Environment != nil {
		environment = *input.Environment
	} else {
		environment = models.OrganizationEnvironmentProduction
	}
	tenantId := pure_utils.NewId()
	if err := ExecBuilder(ctx, exec, NewQueryBuilder().
		Insert("tenants").
		Columns("id", "name").
		Values(tenantId, input.Name)); err != nil {
		return err
	}

	err := ExecBuilder(
		ctx,
		exec,
		NewQueryBuilder().Insert(dbmodels.TABLE_ORGANIZATION).
			Columns(
				"id",
				"name",
				"environment",
				"tenant_id",
			).
			Values(
				newOrganizationId,
				input.Name,
				environment.String(),
				tenantId,
			),
	)
	if err != nil {
		return err
	}

	newErr := ExecBuilder(ctx, exec, NewQueryBuilder().
		Insert(dbmodels.TABLE_ORGANIZATION_FEATURE_ACCESS).
		Columns("org_id").
		Values(newOrganizationId))

	return newErr
}

func (repo *MarbleDbRepository) UpdateOrganization(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	updateOrganization models.UpdateOrganizationInput,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	updateRequest := NewQueryBuilder().Update(dbmodels.TABLE_ORGANIZATION)
	hasUpdates := false

	if updateOrganization.DefaultScenarioTimezone != nil {
		updateRequest = updateRequest.Set(
			"default_scenario_timezone",
			*updateOrganization.DefaultScenarioTimezone)
		hasUpdates = true
	}
	if updateOrganization.ScreeningConfig.MatchThreshold != nil {
		updateRequest = updateRequest.Set("sanctions_threshold",
			*updateOrganization.ScreeningConfig.MatchThreshold)
		hasUpdates = true
	}
	if updateOrganization.ScreeningConfig.MatchLimit != nil {
		updateRequest = updateRequest.Set("sanctions_limit",
			*updateOrganization.ScreeningConfig.MatchLimit)
		hasUpdates = true
	}
	if updateOrganization.ScreeningConfig.Providers != nil {
		updateRequest = updateRequest.Set("screening_providers",
			updateOrganization.ScreeningConfig.Providers)
		hasUpdates = true
	}
	if updateOrganization.AutoAssignQueueLimit != nil {
		updateRequest = updateRequest.Set("auto_assign_queue_limit",
			updateOrganization.AutoAssignQueueLimit)
		hasUpdates = true
	}
	if updateOrganization.SentryReplayEnabled != nil {
		updateRequest = updateRequest.Set("sentry_replay_enabled",
			*updateOrganization.SentryReplayEnabled)
		hasUpdates = true
	}
	if updateOrganization.Environment != nil {
		updateRequest = updateRequest.Set("environment",
			*updateOrganization.Environment)
		hasUpdates = true
	}
	if updateOrganization.SessionMaxAgeSeconds.Set {
		updateRequest = updateRequest.Set("session_max_age_seconds",
			updateOrganization.SessionMaxAgeSeconds.Ptr())
		hasUpdates = true
	}
	if updateOrganization.SessionIdleTimeoutSeconds.Set {
		updateRequest = updateRequest.Set("session_idle_timeout_seconds",
			updateOrganization.SessionIdleTimeoutSeconds.Ptr())
		hasUpdates = true
	}

	if !hasUpdates {
		return nil
	}
	updateRequest = updateRequest.Where("id = ?", orgId)

	err := ExecBuilder(ctx, exec, updateRequest)
	return err
}

func (repo *MarbleDbRepository) DeleteOrganization(ctx context.Context, exec Executor, organizationId uuid.UUID) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	err := ExecBuilder(ctx, exec, NewQueryBuilder().Delete(dbmodels.TABLE_ORGANIZATION).Where("id = ?", organizationId))
	return err
}

func (repo *MarbleDbRepository) DeleteOrganizationDecisionRulesAsync(
	ctx context.Context, exec Executor, organizationId uuid.UUID,
) {
	// This is used asynchronously after the organization is deleted, because it is not dramatic if it fails
	go func() {
		err := ExecBuilder(
			ctx,
			exec,
			NewQueryBuilder().
				Delete(dbmodels.TABLE_DECISION_RULES).
				Where("org_id = ?", organizationId),
		)
		if err != nil {
			utils.LogAndReportSentryError(ctx, err)
		}
	}()
}

func (repo *MarbleDbRepository) GetOrganizationFeatureAccess(ctx context.Context, exec Executor,
	organizationId uuid.UUID,
) (models.DbStoredOrganizationFeatureAccess, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.DbStoredOrganizationFeatureAccess{}, err
	}

	return SqlToModel(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.SelectOrganizationFeatureAccessColumn...).
			From(dbmodels.TABLE_ORGANIZATION_FEATURE_ACCESS).
			Where(squirrel.Eq{"org_id": organizationId}),
		dbmodels.AdaptOrganizationFeatureAccess,
	)
}

func (repo *MarbleDbRepository) UpdateOrganizationFeatureAccess(
	ctx context.Context,
	exec Executor,
	updateFeatureAccess models.UpdateOrganizationFeatureAccessInput,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_ORGANIZATION_FEATURE_ACCESS).
		Where(squirrel.Eq{"org_id": updateFeatureAccess.OrganizationId})

	nbUpdated := 0
	if updateFeatureAccess.TestRun != nil {
		query = query.Set("test_run", *updateFeatureAccess.TestRun)
		nbUpdated++
	}
	if updateFeatureAccess.Sanctions != nil {
		query = query.Set("sanctions", *updateFeatureAccess.Sanctions)
		nbUpdated++
	}
	if updateFeatureAccess.CaseAutoAssign != nil {
		query = query.Set("case_auto_assign", *updateFeatureAccess.CaseAutoAssign)
		nbUpdated++
	}
	if updateFeatureAccess.CaseAiAssist != nil {
		query = query.Set("case_ai_assist", *updateFeatureAccess.CaseAiAssist)
		nbUpdated++
	}
	if updateFeatureAccess.ContinuousScreening != nil {
		query = query.Set("continuous_screening", *updateFeatureAccess.ContinuousScreening)
		nbUpdated++
	}
	if updateFeatureAccess.AiRuleBuilding != nil {
		query = query.Set("ai_rule_building", *updateFeatureAccess.AiRuleBuilding)
		nbUpdated++
	}
	if updateFeatureAccess.LexisNexis != nil {
		query = query.Set("lexisnexis", *updateFeatureAccess.LexisNexis)
		nbUpdated++
	}
	if updateFeatureAccess.GraphExploration != nil {
		query = query.Set("graph_exploration", *updateFeatureAccess.GraphExploration)
		nbUpdated++
	}
	if updateFeatureAccess.UserScoring != nil {
		query = query.Set("user_scoring", *updateFeatureAccess.UserScoring)
		nbUpdated++
	}

	if nbUpdated == 0 {
		return nil
	}

	query.Set("updated_at", squirrel.Expr("NOW()"))

	err := ExecBuilder(ctx, exec, query)
	return err
}

func (repo *MarbleDbRepository) HasOrganizations(ctx context.Context, exec Executor) (bool, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return false, err
	}

	var exists bool
	err := exec.QueryRow(ctx, fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s LIMIT 1)",
		dbmodels.TABLE_ORGANIZATION)).Scan(&exists)
	if err != nil {
		return false, err
	}

	return exists, nil
}

func (repo *MarbleDbRepository) GetOrganizationAllowedNetworks(ctx context.Context, exec Executor, orgId uuid.UUID) ([]net.IPNet, error) {
	sql := NewQueryBuilder().
		Select("allowed_networks").
		From(dbmodels.TABLE_ORGANIZATION).
		Where("id = ?", orgId)

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptOrganizationWhitelistedSubnets)
}

func (repo *MarbleDbRepository) GetUserOrganizationAllowedNetworks(ctx context.Context, exec Executor, userID string) ([]net.IPNet, bool, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, false, err
	}

	query := NewQueryBuilder().
		Select("o.allowed_networks").
		From("active_grants g").
		Join("organizations o ON o.id = g.organization_id").
		Where(squirrel.Eq{
			"g.principal_type":      "user",
			"g.principal_id":        userID,
			"g.principal_authority": "marble",
		})
	networks, err := SqlToListOfModels(ctx, exec, query, dbmodels.AdaptOrganizationWhitelistedSubnets)
	if err != nil {
		return nil, false, err
	}

	subnets := []net.IPNet{}
	for _, organizationNetworks := range networks {
		if len(organizationNetworks) == 0 {
			return nil, true, nil
		}
		subnets = append(subnets, organizationNetworks...)
	}
	return subnets, false, nil
}

func (repo *MarbleDbRepository) UpdateOrganizationAllowedNetworks(ctx context.Context,
	exec Executor, orgId uuid.UUID, subnets []net.IPNet,
) ([]net.IPNet, error) {
	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_ORGANIZATION).
		Set("allowed_networks", subnets).
		Where("id = ?", orgId).
		Suffix("returning allowed_networks")

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptOrganizationWhitelistedSubnets)
}
