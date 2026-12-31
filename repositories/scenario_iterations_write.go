package repositories

import (
	"context"
	"fmt"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/google/uuid"

	"github.com/Masterminds/squirrel"
	"github.com/cockroachdb/errors"
)

func (repo *MarbleDbRepository) DeleteScenarioIteration(ctx context.Context, exec Executor, scenarioIterationId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	err := ExecBuilder(ctx, exec, NewQueryBuilder().Delete(dbmodels.TABLE_SCENARIO_ITERATIONS).Where("id = ?", scenarioIterationId))
	return err
}

func (repo *MarbleDbRepository) CreateScenarioIterationAndRules(
	ctx context.Context,
	exec Executor,
	organizationId uuid.UUID,
	scenarioIteration models.CreateScenarioIterationInput,
) (models.ScenarioIteration, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ScenarioIteration{}, err
	}

	var triggerCondition *[]byte
	if scenarioIteration.Body.TriggerConditionAstExpression != nil {
		var err error
		triggerCondition, err = dbmodels.SerializeFormulaAstExpression(
			scenarioIteration.Body.TriggerConditionAstExpression)
		if err != nil {
			return models.ScenarioIteration{}, errors.Errorf(
				"unable to marshal trigger condition ast expression: %w", err)
		}
	}

	query := NewQueryBuilder().Insert(dbmodels.TABLE_SCENARIO_ITERATIONS).
		Columns(
			"id",
			"org_id",
			"scenario_id",
			"score_review_threshold",
			"score_block_and_review_threshold",
			"score_reject_threshold",
			"trigger_condition_ast_expression",
			"schedule",
		).
		Values(
			pure_utils.NewId(),
			organizationId,
			scenarioIteration.ScenarioId,
			scenarioIteration.Body.ScoreReviewThreshold,
			scenarioIteration.Body.ScoreBlockAndReviewThreshold,
			scenarioIteration.Body.ScoreDeclineThreshold,
			triggerCondition,
			scenarioIteration.Body.Schedule,
		).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectScenarioIterationColumn, ",")))

	createdIteration, err := SqlToModel(
		ctx,
		exec,
		query,
		dbmodels.AdaptScenarioIteration,
	)
	if err != nil {
		return models.ScenarioIteration{}, err
	}

	if len(scenarioIteration.Body.Rules) > 0 {
		for i := range scenarioIteration.Body.Rules {
			scenarioIteration.Body.Rules[i].Id = pure_utils.NewId().String()
			scenarioIteration.Body.Rules[i].OrganizationId = organizationId
			scenarioIteration.Body.Rules[i].ScenarioIterationId = createdIteration.Id
		}
		createdRules, err := repo.CreateRules(ctx, exec, scenarioIteration.Body.Rules)
		if err != nil {
			return models.ScenarioIteration{}, errors.Errorf(
				"unable to create scenario iteration rules: %w", err)
		}
		createdIteration.Rules = createdRules
	}

	return createdIteration, nil
}

func (repo *MarbleDbRepository) UpdateScenarioIteration(ctx context.Context, exec Executor,
	scenarioIteration models.UpdateScenarioIterationInput,
) (models.ScenarioIteration, error) {
	countUpdate := 0

	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ScenarioIteration{}, err
	}

	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_SCENARIO_ITERATIONS).
		Set("updated_at", squirrel.Expr("NOW()")).
		Where("id = ?", scenarioIteration.Id).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectScenarioIterationColumn, ",")))
	if scenarioIteration.Body.ScoreReviewThreshold != nil {
		sql = sql.Set("score_review_threshold", scenarioIteration.Body.ScoreReviewThreshold)
		countUpdate++
	}
	if scenarioIteration.Body.ScoreBlockAndReviewThreshold != nil {
		sql = sql.Set("score_block_and_review_threshold",
			scenarioIteration.Body.ScoreBlockAndReviewThreshold)
		countUpdate++
	}
	if scenarioIteration.Body.ScoreDeclineThreshold != nil {
		sql = sql.Set("score_reject_threshold", scenarioIteration.Body.ScoreDeclineThreshold)
		countUpdate++
	}
	if scenarioIteration.Body.Schedule != nil {
		sql = sql.Set("schedule", scenarioIteration.Body.Schedule)
		countUpdate++
	}
	if scenarioIteration.Body.TriggerConditionAstExpression != nil {
		if scenarioIteration.Body.TriggerConditionAstExpression.Function != ast.FUNC_UNDEFINED {
			triggerCondition, err := dbmodels.SerializeFormulaAstExpression(
				scenarioIteration.Body.TriggerConditionAstExpression)
			if err != nil {
				return models.ScenarioIteration{}, errors.Errorf(
					"unable to marshal trigger condition ast expression: %w", err)
			}
			sql = sql.Set("trigger_condition_ast_expression", triggerCondition)
		} else {
			sql = sql.Set("trigger_condition_ast_expression", nil)
		}
		countUpdate++
	}
	if countUpdate == 0 {
		return repo.GetScenarioIteration(ctx, exec, scenarioIteration.Id)
	}

	updatedIteration, err := SqlToModel(ctx, exec, sql, dbmodels.AdaptScenarioIteration)
	if err != nil {
		return models.ScenarioIteration{}, err
	}
	return updatedIteration, nil
}

// CommitScenarioIterationVersion turns a draft into a version, recording the commit time and author.
// It only matches a draft, so that a concurrent commit of the same draft fails with
// ErrScenarioIterationNotDraft instead of overwriting the first commit's note and author.
func (repo *MarbleDbRepository) CommitScenarioIterationVersion(ctx context.Context, exec Executor,
	scenarioIterationId string, input models.CommitScenarioIterationInput,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	sql, args, err := NewQueryBuilder().Update(dbmodels.TABLE_SCENARIO_ITERATIONS).
		Set("version", input.Version).
		Set("version_note", input.VersionNote).
		Set("committed_at", squirrel.Expr("NOW()")).
		Set("committed_by", input.CommittedBy).
		Where(squirrel.Eq{"id": scenarioIterationId, "version": nil}).
		ToSql()
	if err != nil {
		return errors.Wrap(err, "can't build sql query")
	}

	tag, err := exec.Exec(ctx, sql, args...)
	if err != nil {
		return errors.Wrap(err, "could not commit scenario iteration")
	}
	if tag.RowsAffected() == 0 {
		return errors.Wrapf(models.ErrScenarioIterationNotDraft,
			"scenario iteration %s is not a draft", scenarioIterationId)
	}
	return nil
}

func (repo *MarbleDbRepository) ArchiveScenarioIteration(ctx context.Context, exec Executor, scenarioIterationId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	return ExecBuilder(
		ctx,
		exec,
		NewQueryBuilder().
			Update(dbmodels.TABLE_SCENARIO_ITERATIONS).
			Set("archived", true).
			Where(squirrel.Eq{"id": scenarioIterationId}),
	)
}
