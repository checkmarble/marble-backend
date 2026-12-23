package usecases

import (
	"context"
	"fmt"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/analytics"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/checkmarble/marble-backend/usecases/executor_factory"
	"github.com/checkmarble/marble-backend/usecases/inboxes"
	"github.com/checkmarble/marble-backend/usecases/security"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type AnalyticsQueryUsecase struct {
	enforceSecurity security.EnforceSecurityScenario

	executorFactory  executor_factory.ExecutorFactory
	analyticsFactory executor_factory.AnalyticsExecutorFactory

	license            models.LicenseValidation
	scenarioRepository repositories.ScenarioUsecaseRepository
	inboxReader        inboxes.InboxReader
}

func (uc AnalyticsQueryUsecase) DecisionOutcomePerDay(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.DecisionOutcomePerDay, error) {
	scenario, exec, err := uc.getExecutor(ctx, filters.ScenarioId)
	if err != nil {
		return nil, err
	}

	target, err := uc.analyticsFactory.BuildTarget("decisions", scenario.OrganizationId, scenario.TriggerObjectType)
	if err != nil {
		return nil, err
	}

	_, tzOffset := filters.End.In(filters.Timezone).Zone()

	subquery := squirrel.Select(fmt.Sprintf("(created_at + interval %d seconds)::date as date, outcome, count() as decisions", tzOffset)).
		From(target).
		Where("created_at between ? and ?", filters.Start, filters.End).
		GroupBy("date", "outcome")

	subquery, err = uc.analyticsFactory.ApplyFilters(subquery, scenario, filters)
	if err != nil {
		return nil, err
	}

	sql, args, err := subquery.ToSql()
	if err != nil {
		return nil, err
	}

	// Note that the order of the outcomes in the PIVOT() must exacly match the order of the outcomes in the DecisionOutcomePerDay struct.
	query := fmt.Sprintf(`
		pivot (from (%s))
		on outcome in ('approve', 'review', 'block_and_review', 'decline')
		using coalesce(sum(decisions), 0)
		order by date`, sql)

	return repositories.AnalyticsRawScanStruct[analytics.DecisionOutcomePerDay](ctx, exec, query, args...)
}

func (uc AnalyticsQueryUsecase) DecisionsScoreDistribution(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.DecisionsScoreDistribution, error) {
	if !uc.license.Analytics {
		return []analytics.DecisionsScoreDistribution{}, nil
	}

	scenario, exec, err := uc.getExecutor(ctx, filters.ScenarioId)
	if err != nil {
		return nil, err
	}

	target, err := uc.analyticsFactory.BuildTarget("decisions", scenario.OrganizationId, scenario.TriggerObjectType)
	if err != nil {
		return nil, err
	}

	query := squirrel.Select("score, count() as decisions").
		From(target).
		Where("created_at between ? and ?", filters.Start, filters.End).
		GroupBy("score").
		OrderBy("score")

	query, err = uc.analyticsFactory.ApplyFilters(query, scenario, filters)
	if err != nil {
		return nil, err
	}

	return repositories.AnalyticsScanStruct[analytics.DecisionsScoreDistribution](ctx, exec, query)
}

func (uc AnalyticsQueryUsecase) RuleHitTable(ctx context.Context, filters dto.AnalyticsQueryFilters) ([]analytics.RuleHitTable, error) {
	if !uc.license.Analytics {
		return []analytics.RuleHitTable{}, nil
	}

	scenario, exec, err := uc.getExecutor(ctx, filters.ScenarioId)
	if err != nil {
		return nil, err
	}

	target, err := uc.analyticsFactory.BuildTarget("decision_rules", scenario.OrganizationId, scenario.TriggerObjectType)
	if err != nil {
		return nil, err
	}

	query := squirrel.
		Select(
			"stable_rule_id as rule_id",
			"max(rule_name) as rule_name", // Until any_value() is guaranteed to be here
			"count() filter (outcome = 'hit') as hit_count",
			"((count() filter (outcome = 'hit')) / count()) * 100 as hit_ratio",
			"0 as false_positive_ratio", // Determined in a separate query below
			"count(distinct pivot_value) filter (outcome = 'hit') as distinct_pivots",
			"IFNULL(100 - (count(distinct pivot_value) filter (outcome = 'hit') / NULLIF(count() filter (outcome = 'hit'), 0) ) * 100, 0) as repeat_ratio",
		).
		From(target).
		Where("created_at between ? and ?", filters.Start, filters.End).
		Where("rule_name is not null").
		GroupBy("stable_rule_id").
		OrderBy("hit_ratio desc")

	query, err = uc.analyticsFactory.ApplyFilters(query, scenario, filters)
	if err != nil {
		return nil, err
	}

	ruleHits, err := repositories.AnalyticsScanStruct[analytics.RuleHitTable](ctx, exec, query)
	if err != nil {
		return nil, err
	}

	// Fetch false positives from another query.
	//
	// In case of error (which could happen, for example, because of the
	// sepatate ingestion between decision rules and case events, return the
	// initial query, which will have a ratio of false positive of 0).
	{
		outcomesTarget, cteErr := uc.analyticsFactory.BuildTarget("rule_hit_outcomes",
			scenario.OrganizationId, scenario.TriggerObjectType)
		if cteErr != nil {
			return nil, cteErr
		}

		cte := repositories.WithCtes("data", func(b squirrel.StatementBuilderType) squirrel.SelectBuilder {
			q := b.Select("*").
				From(outcomesTarget).
				Suffix("qualify row_number() over (partition by case_id order by created_at desc) = 1")

			q, cteErr = uc.analyticsFactory.ApplyFilters(q, scenario, filters)

			return q
		})

		if cteErr != nil {
			utils.LoggerFromContext(ctx).WarnContext(ctx,
				"could not fetch false positive dataz for rule hit table", "error", cteErr.Error())
			return ruleHits, nil
		}

		query := squirrel.
			Select(
				"rule_id",
				"ifnull(count() filter (where outcome = 'false_positive') / nullif(count(), 0) * 100, 0) as false_positive_ratio",
			).
			PrefixExpr(cte).
			From("data").
			GroupBy("rule_id")

		falsePositives, err := repositories.AnalyticsScanStruct[analytics.FalsePositiveRatio](ctx, exec, query)
		if err != nil {
			return ruleHits, nil
		}

		for _, ratio := range falsePositives {
			for idx, rule := range ruleHits {
				if ratio.RuleId == rule.RuleId {
					ruleHits[idx].FalsePositiveRatio = ratio.FalsePositiveRatio
				}
			}
		}
	}

	return ruleHits, nil
}

// TODO: could maybe be optimized by storing (d.outcome) denormalized alongside the decision rule.
func (uc AnalyticsQueryUsecase) RuleVsDecisionOutcome(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.RuleVsDecisionOutcome, error) {
	if !uc.license.Analytics {
		return []analytics.RuleVsDecisionOutcome{}, nil
	}

	scenario, exec, err := uc.getExecutor(ctx, filters.ScenarioId)
	if err != nil {
		return nil, err
	}

	rulesTarget, err := uc.analyticsFactory.BuildTarget("decision_rules", scenario.OrganizationId, scenario.TriggerObjectType, "dr")
	if err != nil {
		return nil, err
	}

	decisionsTarget, err := uc.analyticsFactory.BuildTarget("decisions", scenario.OrganizationId, scenario.TriggerObjectType, "d")
	if err != nil {
		return nil, err
	}

	query := squirrel.
		Select(
			"max(rule_name) as rule_name", // Until any_value() is guaranteed to be here
			"d.outcome",
			"count() as decisions",
		).
		From(rulesTarget).
		InnerJoin(decisionsTarget+" on d.id = dr.decision_id").
		Where("dr.created_at between ? and ?", filters.Start, filters.End).
		Where("rule_name is not null and dr.outcome = 'hit'").
		GroupBy("stable_rule_id", "d.outcome")

	query, err = uc.analyticsFactory.ApplyFilters(query, scenario, filters, "dr")
	if err != nil {
		return nil, err
	}
	// Also add pushdown filters for decision table so reads can be optimized in the join
	query = uc.analyticsFactory.BuildPushdownFilter(query, scenario.OrganizationId,
		filters.Start, filters.End, scenario.TriggerObjectType, "d")

	return repositories.AnalyticsScanStruct[analytics.RuleVsDecisionOutcome](ctx, exec, query)
}

func (uc AnalyticsQueryUsecase) RuleCoOccurenceMatrix(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.RuleCoOccurence, error) {
	if !uc.license.Analytics {
		return []analytics.RuleCoOccurence{}, nil
	}

	scenario, exec, err := uc.getExecutor(ctx, filters.ScenarioId)
	if err != nil {
		return nil, err
	}

	leftTarget, err := uc.analyticsFactory.BuildTarget("decision_rules", scenario.OrganizationId, scenario.TriggerObjectType, "t1")
	if err != nil {
		return nil, err
	}

	rightTarget, err := uc.analyticsFactory.BuildTarget("decision_rules", scenario.OrganizationId, scenario.TriggerObjectType, "t2")
	if err != nil {
		return nil, err
	}

	query := squirrel.
		Select(
			"t1.rule_id as rule_x",
			"any_value(t1.rule_name) as rule_x_name",
			"t2.rule_id as rule_y",
			"any_value(t2.rule_name) as rule_y_name",
			"count() as decisions",
		).
		From(leftTarget).
		Join(rightTarget+" on t1.decision_id = t2.decision_id").
		Where("t1.created_at between ? and ?", filters.Start, filters.End).
		Where("t1.rule_id >= t2.rule_id").
		Where("t1.outcome = 'hit' and t2.outcome = 'hit'").
		GroupBy("rule_x", "rule_y")

	query, err = uc.analyticsFactory.ApplyFilters(query, scenario, filters, "t1")
	if err != nil {
		return nil, err
	}

	query, err = uc.analyticsFactory.ApplyFilters(query, scenario, filters, "t2")
	if err != nil {
		return nil, err
	}

	return repositories.AnalyticsScanStruct[analytics.RuleCoOccurence](ctx, exec, query)
}

func (uc AnalyticsQueryUsecase) ScreeningHits(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.ScreeningHits, error) {
	if !uc.license.Analytics {
		return []analytics.ScreeningHits{}, nil
	}

	scenario, exec, err := uc.getExecutor(ctx, filters.ScenarioId)
	if err != nil {
		return nil, err
	}

	target, err := uc.analyticsFactory.BuildTarget("screenings", scenario.OrganizationId, scenario.TriggerObjectType)
	if err != nil {
		return nil, err
	}

	query := squirrel.
		Select(
			"screening_config_id",
			"any_value(screening_name) as screening_name",
			"count() as execs",
			"count() filter (matches > 0) as hits",
			"coalesce((hits / execs) * 100, 0.0) as hit_ratio",
			"coalesce(avg(matches) filter (matches > 0), 0) as avg_hits",
		).
		From(target).
		Where("created_at between ? and ?", filters.Start, filters.End).
		GroupBy("screening_config_id")

	query, err = uc.analyticsFactory.ApplyFilters(query, scenario, filters)
	if err != nil {
		return nil, err
	}

	return repositories.AnalyticsScanStruct[analytics.ScreeningHits](ctx, exec, query)
}

// Todo: deprecated, have been merged into CaseAnalyticsUsecase. Should be removed after frontend migration.
func (uc AnalyticsQueryUsecase) CaseStatusByDate(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.CaseStatusByDate, error) {
	if !uc.license.Analytics {
		return []analytics.CaseStatusByDate{}, nil
	}

	_, tzOffset := filters.End.In(filters.Timezone).Zone()

	exec := uc.executorFactory.NewExecutor()

	inboxes, err := uc.getAvailableInboxIds(ctx, exec, filters.OrgId)
	if err != nil {
		return nil, err
	}

	cte := repositories.WithCtes("case_statuses", func(b squirrel.StatementBuilderType) squirrel.SelectBuilder {
		return b.Select(
			fmt.Sprintf("created_at + interval '%d s' as created_at", tzOffset),
			"status",
			"snoozed_until is not null and snoozed_until > now() as snoozed",
		).
			From(dbmodels.TABLE_CASES).
			Where("org_id = ?", filters.OrgId).
			Where(squirrel.Eq{"inbox_id": inboxes}).
			Where("created_at >= (now() - interval '10 days')::date")
	})

	cte = cte.With("data", func(b squirrel.StatementBuilderType) squirrel.SelectBuilder {
		return b.
			Select(
				"created_at::date as date",
				"count(*) filter (where snoozed) as snoozed",
				"count(*) filter (where not snoozed  and status = 'pending') as pending",
				"count(*) filter (where not snoozed and status = 'investigating') as investigating",
				"count(*) filter (where not snoozed  and status = 'closed') as closed",
			).
			From("case_statuses").
			GroupBy("created_at::date").
			OrderBy("created_at::date")
	})

	query := squirrel.
		Select(
			"days::date as date",
			"coalesce(data.snoozed, 0) as snoozed",
			"coalesce(data.pending, 0) as pending",
			"coalesce(data.investigating, 0) as investigating",
			"coalesce(data.closed, 0) as closed",
		).
		PrefixExpr(cte).
		From(fmt.Sprintf("generate_series(now() + interval '%[1]d s' - interval '10 days', now() + interval '%[1]d s', '1 day') as days", tzOffset)).
		LeftJoin("data on data.date = days::date").
		OrderBy("date").
		Offset(1)

	sql, args, err := query.ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}

	output, err := pgx.CollectRows[analytics.CaseStatusByDate](rows, pgx.RowToStructByName)
	if err != nil {
		return nil, err
	}

	return output, nil
}

// Todo: deprecated, have been merged into CaseAnalyticsUsecase. Should be removed after frontend migration.
func (uc AnalyticsQueryUsecase) CaseStatusByInbox(ctx context.Context,
	filters dto.AnalyticsQueryFilters,
) ([]analytics.CaseStatusByInbox, error) {
	if !uc.license.Analytics {
		return []analytics.CaseStatusByInbox{}, nil
	}

	exec := uc.executorFactory.NewExecutor()

	inboxes, err := uc.getAvailableInboxIds(ctx, exec, filters.OrgId)
	if err != nil {
		return nil, err
	}

	sql := `
		with case_statuses as (
			select
				i.id as inbox_id,
				c.status,
				snoozed_until is not null and snoozed_until > now() as snoozed
            from cases c
            inner join inboxes i on i.id = c.inbox_id
            where
            	org_id = $1
             	and i.id = any($2)
             	and c.created_at >= (now() - interval '10 days')::date
        )
        select
        	i.name as inbox,
	        count(*) filter (where snoozed) as snoozed,
	        count(*) filter (where not snoozed and cs.status = 'pending') as pending,
	        count(*) filter (where not snoozed and cs.status = 'investigating') as investigating,
	        count(*) filter (where not snoozed and cs.status = 'closed') as closed
		from case_statuses cs
		right join inboxes i on i.id = inbox_id
		where i.organization_id = $1 and i.id = any($2)
		group by i.name
		order by count(*) desc, i.name;
	`

	rows, err := exec.Query(ctx, sql, filters.OrgId, inboxes)
	if err != nil {
		return nil, err
	}

	output, err := pgx.CollectRows[analytics.CaseStatusByInbox](rows, pgx.RowToStructByName)
	if err != nil {
		return nil, err
	}

	return output, nil
}

func (uc AnalyticsQueryUsecase) getExecutor(ctx context.Context, scenarioId uuid.UUID) (models.Scenario, repositories.AnalyticsExecutor, error) {
	scenario, err := uc.scenarioRepository.GetScenarioById(ctx,
		uc.executorFactory.NewExecutor(), scenarioId.String(), "")
	if err != nil {
		return models.Scenario{}, nil, err
	}
	if err := uc.enforceSecurity.ReadScenario(scenario); err != nil {
		return models.Scenario{}, nil, err
	}

	exec, err := uc.analyticsFactory.GetExecutor(ctx)
	if err != nil {
		return models.Scenario{}, nil, err
	}

	return scenario, exec, nil
}

func (uc AnalyticsQueryUsecase) getAvailableInboxIds(ctx context.Context,
	exec repositories.Executor, organizationId uuid.UUID,
) ([]uuid.UUID, error) {
	inboxes, err := uc.inboxReader.ListInboxes(ctx, exec, organizationId, false)
	if err != nil {
		return []uuid.UUID{}, errors.Wrap(err, "failed to list available inboxes in usecase")
	}
	availableInboxIds := make([]uuid.UUID, len(inboxes))
	for i, inbox := range inboxes {
		availableInboxIds[i] = inbox.Id
	}
	return availableInboxIds, nil
}
