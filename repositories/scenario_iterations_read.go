package repositories

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/google/uuid"
	"github.com/hashicorp/golang-lru/v2/expirable"

	"github.com/Masterminds/squirrel"
)

// Entries in this cache have a TTL of 5 minutes.
// Inside a scenario iteration, there are fields that can be mutated even after the scenario iteration
// has been committed (i.e. is no longer draft, i.e. has a non-nil Version field):
//   - the scenario's Archived state
//   - and in each one of the Rules:
//   - its AiDescription
//   - its SnoozeGroupId
//
// In our current use cases, it's ok if these fields are mutated while cached and if we miss the
// modifications that happened on them in the past few minutes
var scenarioIterationCache = expirable.NewLRU[string, models.ScenarioIteration](500, nil, 5*time.Minute)

func (repo *MarbleDbRepository) GetScenarioIteration(
	ctx context.Context,
	exec Executor,
	scenarioIterationId string,
) (models.ScenarioIteration, error) {
	_, isTransaction := exec.(Transaction)

	if iteration, ok := scenarioIterationCache.Get(scenarioIterationId); ok {
		return withClonedRules(iteration), nil
	}

	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ScenarioIteration{}, err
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

	// If this iteration is not a draft and if we are not in a transaction, we cache the iteration in local LRU:
	if iteration.Version != nil && !isTransaction {
		scenarioIterationCache.Add(scenarioIterationId, withClonedRules(iteration))
	}

	return iteration, nil
}

// InvalidateScenarioIterationCache drops an iteration from the local cache. To be called once a transaction
// mutating one of the cached-but-mutable fields (see above) has committed, so that this process stops serving stale data.
func (repo *MarbleDbRepository) InvalidateScenarioIterationCache(scenarioIterationId string) {
	scenarioIterationCache.Remove(scenarioIterationId)
}

// withClonedRules gives the iteration its own Rules backing array. Cached iterations are shared between
// goroutines, and some callers set fields on Rules elements (e.g. SnoozeGroupId when snoozing a decision)
// before their transaction commits: without a copy, those writes would race with other readers and survive a rollback.
// A shallow clone is enough since callers replace fields rather than mutating through the pointers they hold.
func withClonedRules(iteration models.ScenarioIteration) models.ScenarioIteration {
	iteration.Rules = slices.Clone(iteration.Rules)
	return iteration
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
