package repositories

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/jackc/pgx/v5"

	"github.com/Masterminds/squirrel"
)

// cachedScenarioIteration is what the LRU stores: a committed iteration without any field that keeps changing after
// commit (see models.ScenarioIterationMutableFields and models.RuleMutableFields). Those are read on every call.
type cachedScenarioIteration struct {
	models.ScenarioIterationImmutable
	Rules []models.RuleImmutable
}

func toCachedScenarioIteration(iteration models.ScenarioIteration) cachedScenarioIteration {
	return cachedScenarioIteration{
		ScenarioIterationImmutable: iteration.ScenarioIterationImmutable,
		Rules: pure_utils.Map(iteration.Rules, func(rule models.Rule) models.RuleImmutable {
			return rule.RuleImmutable
		}),
	}
}

// withMutableFields rebuilds a full iteration. It always builds a fresh Rules slice, so that callers never share
// the one held by the cache. A rule absent from ruleFields gets zero mutable fields.
func (cached cachedScenarioIteration) withMutableFields(
	iterationFields models.ScenarioIterationMutableFields,
	ruleFields map[string]models.RuleMutableFields,
) models.ScenarioIteration {
	return models.ScenarioIteration{
		ScenarioIterationImmutable:     cached.ScenarioIterationImmutable,
		ScenarioIterationMutableFields: iterationFields,
		Rules: pure_utils.Map(cached.Rules, func(rule models.RuleImmutable) models.Rule {
			return models.Rule{RuleImmutable: rule, RuleMutableFields: ruleFields[rule.Id]}
		}),
	}
}

var scenarioIterationCache = expirable.NewLRU[string, cachedScenarioIteration](50, nil, 24*time.Hour)

func (repo *MarbleDbRepository) GetScenarioIteration(
	ctx context.Context,
	exec Executor,
	scenarioIterationId string,
) (models.ScenarioIteration, error) {
	_, isTransaction := exec.(Transaction)

	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ScenarioIteration{}, err
	}

	if repo.withCache {
		if cached, ok := scenarioIterationCache.Get(scenarioIterationId); ok {
			iterationFields, ruleFields, err := repo.getScenarioIterationMutableFields(ctx, exec, scenarioIterationId)
			if err != nil {
				return models.ScenarioIteration{}, err
			}
			return cached.withMutableFields(iterationFields, ruleFields), nil
		}
	}

	iteration, err := SqlToModel(
		ctx,
		exec,
		selectScenarioIterations().Where(squirrel.Eq{"si.id": scenarioIterationId}),
		dbmodels.AdaptScenarioIterationWithRules,
	)
	if err != nil {
		return models.ScenarioIteration{}, err
	}

	// If this iteration is not a draft and if we are not in a transaction, we cache its immutable part in local LRU:
	if iteration.Version != nil && !isTransaction {
		scenarioIterationCache.Add(scenarioIterationId, toCachedScenarioIteration(iteration))
	}

	return iteration, nil
}

// getScenarioIterationMutableFields reads what keeps changing on an iteration after it is committed, and on its
// rules (keyed by rule id). It is never cached. Returns a NotFoundError if the iteration does not exist.
func (repo *MarbleDbRepository) getScenarioIterationMutableFields(
	ctx context.Context,
	exec Executor,
	scenarioIterationId string,
) (models.ScenarioIterationMutableFields, map[string]models.RuleMutableFields, error) {
	sql := NewQueryBuilder().
		Select(
			"si.archived",
			"sir.id AS rule_id",
			"sir.ai_description",
			"sir.snooze_group_id",
		).
		From(dbmodels.TABLE_SCENARIO_ITERATIONS + " AS si").
		LeftJoin(dbmodels.TABLE_RULES + " AS sir ON sir.scenario_iteration_id = si.id").
		Where(squirrel.Eq{"si.id": scenarioIterationId})

	rows, err := SqlToListOfRow(ctx, exec, sql,
		pgx.RowToStructByName[dbmodels.DBScenarioIterationMutableFieldsRow])
	if err != nil {
		return models.ScenarioIterationMutableFields{}, nil, err
	}
	if len(rows) == 0 {
		return models.ScenarioIterationMutableFields{}, nil, errors.Wrapf(models.NotFoundError,
			"scenario iteration %s not found", scenarioIterationId)
	}

	iterationFields, ruleFields := dbmodels.AdaptScenarioIterationMutableFields(rows)
	return iterationFields, ruleFields, nil
}

func (repo *MarbleDbRepository) ListScenarioIterations(
	ctx context.Context,
	exec Executor,
	organizationId uuid.UUID,
	filters models.GetScenarioIterationFilters,
) ([]models.ScenarioIteration, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := selectScenarioIterations().
		Where(squirrel.Eq{
			"si.org_id":      organizationId,
			"si.scenario_id": filters.ScenarioId,
		})

	return SqlToListOfModels(
		ctx,
		exec,
		sql,
		dbmodels.AdaptScenarioIterationWithRules,
	)
}

func (repo *MarbleDbRepository) ListScenarioIterationsMetadata(
	ctx context.Context,
	exec Executor,
	organizationId uuid.UUID,
	filters models.GetScenarioIterationFilters,
) ([]models.ScenarioIterationMetadata, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(dbmodels.SelectScenarioIterationMetadataColumn...).
		From(dbmodels.TABLE_SCENARIO_ITERATIONS).
		Where(squirrel.Eq{
			"org_id":      organizationId,
			"scenario_id": filters.ScenarioId,
		}).
		OrderBy("created_at DESC")

	return SqlToListOfModels(
		ctx,
		exec,
		sql,
		dbmodels.AdaptScenarioIterationMetadata,
	)
}

func selectScenarioIterations() squirrel.SelectBuilder {
	query := NewQueryBuilder().
		Select(columnsNames("si", dbmodels.SelectScenarioIterationColumn)...).
		Column(
			fmt.Sprintf(
				"array_agg(row(%s) ORDER BY sir.created_at) FILTER (WHERE sir.id IS NOT NULL) as rules",
				strings.Join(columnsNames("sir", dbmodels.SelectRulesColumn), ","),
			),
		).
		From(dbmodels.TABLE_SCENARIO_ITERATIONS + " AS si").
		LeftJoin(dbmodels.TABLE_RULES + " AS sir ON sir.scenario_iteration_id = si.id").
		GroupBy("si.id").
		OrderBy("si.created_at DESC")

	return query
}

func (repo *MarbleDbRepository) ListAllRulesAndScreenings(
	ctx context.Context,
	exec Executor,
	organizationId uuid.UUID,
) ([]models.RulesAndScreenings, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	rules := NewQueryBuilder().
		Select(
			"si.id", "si.scenario_id", "si.version", "si.trigger_condition_ast_expression as trigger_ast",
			"sir.id as rule_id",
			"sir.formula_ast_expression as rule_ast",
			"coalesce(sir.name, '') as name", "null as screening_trigger_ast", "null as screening_counterparty_ast", "null as screening_ast",
		).
		From(dbmodels.TABLE_SCENARIO_ITERATIONS+" si").
		LeftJoin(dbmodels.TABLE_RULES+" sir on si.id = sir.scenario_iteration_id").
		Where("si.org_id = ? and not si.archived", organizationId.String())

	screenings := NewQueryBuilder().
		Select(
			"si.id", "si.scenario_id", "si.version", "si.trigger_condition_ast_expression as trigger_ast",
			"sc.id as rule_id",
			"null as rule_ast",
			"coalesce(sc.name, '')", "sc.trigger_rule as screening_trigger_ast", "sc.counterparty_id_expression as screening_counterparty_ast", "sc.query as screening_ast",
		).
		From(dbmodels.TABLE_SCENARIO_ITERATIONS+" si").
		LeftJoin(dbmodels.TABLE_SCREENING_CONFIGS+" sc on si.id = sc.scenario_iteration_id").
		Where("si.org_id = ? and not si.archived", organizationId)

	sql := rules.SuffixExpr(screenings.Prefix(" UNION ALL "))

	return SqlToListOfModels(
		ctx,
		exec,
		sql,
		dbmodels.AdaptRulesAndScreenings,
	)
}
