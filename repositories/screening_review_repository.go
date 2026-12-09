package repositories

import (
	"context"
	"strconv"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ListScreeningReviewCases lists continuous screening cases eligible for the screening review page
// without correlated subqueries for contributors, tags, or decisions_count.
// When params.Name is non-empty, exec must be a transaction so SET LOCAL scopes the trigram threshold.
func (repo *MarbleDbRepository) ListScreeningReviewCases(
	ctx context.Context,
	exec Executor,
	params models.ScreeningReviewCasesParams,
) ([]models.Case, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	if params.Name != "" {
		if _, isTransaction := exec.(Transaction); !isTransaction {
			return nil, errors.New("ListScreeningReviewCases with a name filter must run inside a transaction")
		}
		if _, err := exec.Exec(
			ctx,
			`SELECT set_config('pg_trgm.word_similarity_threshold', $1, true)`,
			strconv.FormatFloat(repo.similarityThreshold, 'f', -1, 64),
		); err != nil {
			return nil, errors.Wrap(err, "failed to configure similarity threshold")
		}
	}

	now := time.Now()

	if params.Filter == models.ScreeningReviewFilterToReview {
		query := buildScreeningReviewCasesBranch(NewQueryBuilder(), params, now, true)
		return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptCase)
	}

	// For all/validated, union the top-N open and top-N closed branches so both use ordered index
	// scans on idx_cases_cs_review_listing (((status = 'closed')::int) = 0 / 1) without scanning
	// or sorting all historical closed cases assigned to the user.
	openSQL, openArgs, err := buildScreeningReviewCasesBranch(
		squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		params,
		now,
		true,
	).ToSql()
	if err != nil {
		return nil, err
	}
	closedSQL, closedArgs, err := buildScreeningReviewCasesBranch(
		squirrel.StatementBuilder.PlaceholderFormat(squirrel.Question),
		params,
		now,
		false,
	).ToSql()
	if err != nil {
		return nil, err
	}

	combinedSQL := "SELECT * FROM ((" + openSQL + ") UNION ALL (" + closedSQL + ")) AS combined ORDER BY (combined.boost IS NULL) ASC, combined.created_at ASC, combined.id ASC LIMIT ?"
	combinedArgs := make([]any, 0, len(openArgs)+len(closedArgs)+1)
	combinedArgs = append(combinedArgs, openArgs...)
	combinedArgs = append(combinedArgs, closedArgs...)
	combinedArgs = append(combinedArgs, params.MaxCases)

	dollarSQL, err := squirrel.Dollar.ReplacePlaceholders(combinedSQL)
	if err != nil {
		return nil, err
	}

	return SqlToListOfModels(ctx, exec, rawSQLQuery{sql: dollarSQL, args: combinedArgs}, dbmodels.AdaptCase)
}

type rawSQLQuery struct {
	sql  string
	args []any
}

func (q rawSQLQuery) ToSql() (string, []any, error) {
	return q.sql, q.args, nil
}

func buildScreeningReviewCasesBranch(
	builder squirrel.StatementBuilderType,
	params models.ScreeningReviewCasesParams,
	now time.Time,
	openOnly bool,
) squirrel.SelectBuilder {
	query := builder.
		Select(columnsNames("c", dbmodels.SelectCaseColumn)...).
		From(dbmodels.TABLE_CASES + " AS c").
		Where(squirrel.Eq{
			"c.org_id":      params.OrganizationId,
			"c.type":        models.CaseTypeContinuousScreening.String(),
			"c.assigned_to": params.AssigneeId,
			"c.inbox_id":    params.InboxIds,
		}).
		Where(squirrel.Or{
			squirrel.Eq{"c.snoozed_until": nil},
			squirrel.LtOrEq{"c.snoozed_until": now},
		}).
		OrderBy("(c.boost IS NULL) ASC, c.created_at ASC, c.id ASC").
		Limit(uint64(params.MaxCases))

	if openOnly {
		query = query.Where("((c.status = 'closed')::int) = 0")
		if params.Filter == models.ScreeningReviewFilterToReview {
			// Include open cases with at least one in_review screening, or whose screenings all ended
			// at no_hit (so a failed false-positive closure can still be retried).
			query = query.Where(`EXISTS (
				SELECT 1
				FROM ` + dbmodels.TABLE_CONTINUOUS_SCREENINGS + ` cs
				WHERE cs.org_id = c.org_id AND cs.case_id = c.id
				HAVING COALESCE(bool_or(cs.status = 'in_review') OR bool_and(cs.status = 'no_hit'), false)
			)`)
		}
	} else {
		query = query.Where("((c.status = 'closed')::int) = 1")
	}

	if params.Name != "" {
		query = query.Where("? <% c.name", params.Name)
	}

	if params.Cursor != nil {
		query = query.Where(
			"((c.boost IS NULL), c.created_at, c.id) > (?, ?, ?)",
			params.Cursor.BoostIsNull,
			params.Cursor.CreatedAt,
			params.Cursor.Id,
		)
	}

	return query
}

type dbCaseMatchCounts struct {
	CaseId         string `db:"case_id"`
	TotalMatches   int    `db:"total_matches"`
	PendingMatches int    `db:"pending_matches"`
}

// CountContinuousScreeningMatchesByCaseIds returns total and pending match counts per case using
// covering indexes without reading match JSONB payloads.
func (repo *MarbleDbRepository) CountContinuousScreeningMatchesByCaseIds(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	caseIds []uuid.UUID,
) ([]models.ScreeningReviewCaseMatchCounts, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	if len(caseIds) == 0 {
		return nil, nil
	}

	query := NewQueryBuilder().
		Select(
			"cs.case_id::text AS case_id",
			"COUNT(csm.id) AS total_matches",
			"COUNT(csm.id) FILTER (WHERE cs.status = 'in_review' AND csm.status = 'pending') AS pending_matches",
		).
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS+" AS cs").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES+" AS csm ON csm.continuous_screening_id = cs.id").
		Where(squirrel.Eq{"cs.org_id": orgId}).
		Where("cs.case_id = ANY(?)", caseIds).
		GroupBy("cs.case_id")

	return SqlToListOfRow(ctx, exec, query, func(row pgx.CollectableRow) (models.ScreeningReviewCaseMatchCounts, error) {
		db, err := pgx.RowToStructByPos[dbCaseMatchCounts](row)
		if err != nil {
			return models.ScreeningReviewCaseMatchCounts{}, err
		}
		return models.ScreeningReviewCaseMatchCounts{
			CaseId:         db.CaseId,
			TotalMatches:   db.TotalMatches,
			PendingMatches: db.PendingMatches,
		}, nil
	})
}

// ListContinuousScreeningsWithMatchesByCaseIds batch-loads continuous screenings and their matches
// for a set of cases using two indexed queries (avoiding GROUP BY over JSONB columns).
func (repo *MarbleDbRepository) ListContinuousScreeningsWithMatchesByCaseIds(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	caseIds []uuid.UUID,
) ([]models.ContinuousScreeningWithMatches, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	if len(caseIds) == 0 {
		return nil, nil
	}

	screeningQuery := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"org_id": orgId}).
		Where("case_id = ANY(?)", caseIds).
		OrderBy("created_at ASC, id ASC")

	screenings, err := SqlToListOfModels(ctx, exec, screeningQuery, dbmodels.AdaptContinuousScreening)
	if err != nil {
		return nil, err
	}
	if len(screenings) == 0 {
		return nil, nil
	}

	result := make([]models.ContinuousScreeningWithMatches, len(screenings))
	screeningIds := make([]uuid.UUID, len(screenings))
	indexById := make(map[uuid.UUID]int, len(screenings))
	for i, s := range screenings {
		result[i] = models.ContinuousScreeningWithMatches{ContinuousScreening: s}
		screeningIds[i] = s.Id
		indexById[s.Id] = i
	}

	matchQuery := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningMatchesColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Where("continuous_screening_id = ANY(?)", screeningIds).
		OrderBy("created_at ASC, id ASC")

	matches, err := SqlToListOfModels(ctx, exec, matchQuery, dbmodels.AdaptContinuousScreeningMatch)
	if err != nil {
		return nil, err
	}

	for _, match := range matches {
		if idx, ok := indexById[match.ContinuousScreeningId]; ok {
			result[idx].Matches = append(result[idx].Matches, match)
		}
	}

	return result, nil
}
