package repositories

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
)

// ListOrganizationCases lists cases for an organization.
// It expects a transaction as input, because (in the case a name filter is used) we need to SET LOCAL for the similarity threshold.
// If this ever becomes inconvenient, we could use the GetPinnedExecutor method to get a stable session instead.
func (repo *MarbleDbRepository) ListOrganizationCases(
	ctx context.Context,
	tx Transaction,
	filters models.CaseFilters,
	pagination models.PaginationAndSorting,
) ([]models.Case, error) {
	if err := validateMarbleDbExecutor(tx); err != nil {
		return nil, err
	}

	orderCondition := fmt.Sprintf("c.boost is null %[1]s, c.%[2]s %[1]s, c.id %[1]s", pagination.Order, pagination.Sorting)

	// In the public API, we simply sort by created date, we do not boost cases.
	if filters.UseLinearOrdering {
		orderCondition = fmt.Sprintf("c.%[1]s %[2]s, c.id %[2]s", pagination.Sorting, pagination.Order)
	}

	query := selectCasesWithJoinedFields().
		OrderBy(orderCondition).
		Limit(uint64(pagination.Limit))

		// Apply filters
	query = query.Where(squirrel.Eq{"c.org_id": filters.OrganizationId})

	if len(filters.Statuses) > 0 {
		query = query.Where(squirrel.Eq{"c.status": filters.Statuses})
	}
	if !filters.StartDate.IsZero() {
		query = query.Where(squirrel.GtOrEq{"c.created_at": filters.StartDate})
	}
	if !filters.EndDate.IsZero() {
		query = query.Where(squirrel.LtOrEq{"c.created_at": filters.EndDate})
	}
	if len(filters.InboxIds) > 0 {
		query = query.Where(squirrel.Eq{"c.inbox_id": filters.InboxIds})
	}
	if filters.Name != "" {
		_, err := tx.Exec(
			ctx,
			`SELECT set_config('pg_trgm.word_similarity_threshold', $1, true)`,
			strconv.FormatFloat(repo.similarityThreshold, 'f', -1, 64),
		)
		if err != nil {
			return nil, errors.Wrap(err, "failed to configure similarity threshold")
		}
		// word_similarity finds the greatest similarity between the search term and any continuous extent of the case name.
		// It is asymmetric, so the shorter search term must be the first argument.
		query = query.Where("? <% c.name", filters.Name)
	}
	if !filters.IncludeSnoozed {
		query = query.Where(squirrel.Or{
			squirrel.Eq{"c.snoozed_until": nil},
			squirrel.LtOrEq{"c.snoozed_until": time.Now()},
		})
	}
	if filters.ExcludeAssigned {
		query = query.Where(squirrel.Eq{"c.assigned_to": nil})
	}
	if filters.AssigneeId != "" {
		query = query.Where(squirrel.Eq{"c.assigned_to": filters.AssigneeId})
	}
	if filters.TagId != nil {
		query = query.
			InnerJoin(dbmodels.TABLE_CASE_TAGS + " ct on ct.case_id = c.id AND ct.deleted_at IS NULL").
			Where(squirrel.Eq{"ct.tag_id": filters.TagId})
	}
	if len(filters.ReviewLevels) > 0 {
		query = query.Where(squirrel.Eq{"c.review_level": filters.ReviewLevels})
	}
	if len(filters.Qualification) > 0 {
		query = query.Where(buildQualificationFilter(filters.Qualification))
	}
	if len(filters.Types) > 0 {
		query = query.Where(squirrel.Eq{"c.type": pure_utils.Map(filters.Types, models.CaseType.String)})
	}

	// Apply pagination, by fetching the offset case (error if not found)
	var offsetCase models.Case
	if pagination.OffsetId != "" {
		var err error
		offsetCase, err = repo.GetCaseById(ctx, tx, pagination.OffsetId)
		if errors.Is(err, pgx.ErrNoRows) {
			return []models.Case{}, errors.Wrap(models.NotFoundError,
				"No row found matching the provided offset case Id")
		} else if err != nil {
			return []models.Case{}, errors.Wrap(err, "Error fetching offset case")
		}
	}
	var err error
	query, err = applyCasesPagination(query, pagination, offsetCase, filters.UseLinearOrdering)
	if err != nil {
		return []models.Case{}, err
	}

	// Then, fetch the cases
	return SqlToListOfRow(ctx, tx, query, func(row pgx.CollectableRow) (models.Case, error) {
		db, err := pgx.RowToStructByPos[dbmodels.DBCaseWithContributorsAndTags](row)
		if err != nil {
			return models.Case{}, err
		}
		return dbmodels.AdaptCaseWithContributorsAndTags(db)
	})
}

func applyCasesPagination(query squirrel.SelectBuilder, p models.PaginationAndSorting,
	offsetCase models.Case, useLinearOrdering bool,
) (squirrel.SelectBuilder, error) {
	if p.OffsetId == "" {
		return query, nil
	}

	var offsetFieldVal any
	switch p.Sorting {
	case models.CasesSortingCreatedAt:
		offsetFieldVal = offsetCase.CreatedAt
	default:
		// only pagination by created_at is allowed for now
		return query, errors.Errorf("invalid sorting field: %w", models.BadParameterError)
	}

	queryConditionBefore := fmt.Sprintf("(c.boost IS NULL, c.%s, c.id) < (?, ?, ?)", p.Sorting)
	queryConditionAfter := fmt.Sprintf("(c.boost IS NULL, c.%s, c.id) > (?, ?, ?)", p.Sorting)
	args := []any{offsetCase.Boost == nil, offsetFieldVal, p.OffsetId}

	if useLinearOrdering {
		queryConditionBefore = fmt.Sprintf("(c.%s, c.id) < (?, ?)", p.Sorting)
		queryConditionAfter = fmt.Sprintf("(c.%s, c.id) > (?, ?)", p.Sorting)
		args = args[1:]
	}

	if p.Order == models.SortingOrderDesc {
		query = query.Where(queryConditionBefore, args...)
	} else {
		query = query.Where(queryConditionAfter, args...)
	}

	return query, nil
}

// buildQualificationFilter builds a SQL filter for case qualifications.
// Qualification mapping is mapped to the way they are displayed in the UI:
//   - red:    return outcome = 'confirmed_risk' OR (review_level = 'escalate' and outcome unset) (prioritizes the outcome if present)
//   - yellow: outcome = 'valuable_alert' OR (review_level = 'investigate' and outcome unset)
//   - green:  outcome = 'false_positive' OR (review_level = 'probable_false_positive' and outcome unset)
func buildQualificationFilter(qualification []models.CaseQualification) squirrel.Or {
	var conditions squirrel.Or
	for _, q := range qualification {
		switch q {
		case models.CaseQualificationRed:
			conditions = append(conditions, squirrel.Or{
				squirrel.Eq{"c.outcome": models.CaseConfirmedRisk},
				squirrel.Eq{
					"c.review_level": "escalate",
					"c.outcome":      models.CaseOutcomeUnset,
				},
			})
		case models.CaseQualificationYellow:
			conditions = append(conditions, squirrel.Or{
				squirrel.Eq{"c.outcome": models.CaseValuableAlert},
				squirrel.Eq{
					"c.review_level": "investigate",
					"c.outcome":      models.CaseOutcomeUnset,
				},
			})
		case models.CaseQualificationGreen:
			conditions = append(conditions, squirrel.Or{
				squirrel.Eq{"c.outcome": models.CaseFalsePositive},
				squirrel.Eq{
					"c.review_level": "probable_false_positive",
					"c.outcome":      models.CaseOutcomeUnset,
				},
			})
		}
	}
	return conditions
}

// selectCasesWithJoinedFields selects the cases as "c", with the columns that
// dbmodels.DBCaseWithContributorsAndTags reads, in its order.
func selectCasesWithJoinedFields() squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectCaseColumn)...).
		Column(
			fmt.Sprintf(
				"(SELECT array_agg(row(%s) ORDER BY cc.created_at) AS contributors FROM %s AS cc WHERE cc.case_id=c.id)",
				strings.Join(columnsNames("cc", dbmodels.SelectCaseContributorColumn), ","),
				dbmodels.TABLE_CASE_CONTRIBUTORS,
			),
		).
		Column(
			fmt.Sprintf(
				"(SELECT array_agg(row(%s) ORDER BY ct.created_at) AS tags FROM %s AS ct WHERE ct.case_id=c.id AND ct.deleted_at IS NULL)",
				strings.Join(columnsNames("ct", dbmodels.SelectCaseTagColumn), ","),
				dbmodels.TABLE_CASE_TAGS,
			),
		).
		Column(fmt.Sprintf("(SELECT count(distinct d.id) FROM %s AS d WHERE d.case_id = c.id AND d.org_id=c.org_id) AS decisions_count", dbmodels.TABLE_DECISIONS)).
		Column(caseSarStatusColumn()).
		From(dbmodels.TABLE_CASES + " AS c")
}

// caseSarStatusColumn sums up the SARs of case "c" as a models.CaseSarStatus,
// from the SAR declarations and from the suspicious activity reports that
// organizations without SAR generation use: a live report is pending or, once
// completed, filed.
func caseSarStatusColumn() string {
	return fmt.Sprintf(
		`(SELECT CASE
			WHEN bool_or(s.status = '%[1]s') THEN '%[1]s'
			WHEN bool_or(s.status = '%[2]s') THEN '%[2]s'
			WHEN bool_or(s.status = '%[3]s') THEN '%[3]s'
		END FROM (
			SELECT CASE
				WHEN sd.status IN ('%[5]s', '%[6]s') THEN '%[1]s'
				WHEN sd.status = '%[7]s' THEN '%[2]s'
				WHEN sd.status = '%[8]s' THEN '%[3]s'
			END AS status
			FROM %[4]s AS sd WHERE sd.case_id = c.id
			UNION ALL
			SELECT CASE
				WHEN sar.status = '%[10]s' THEN '%[1]s'
				WHEN sar.status = '%[11]s' THEN '%[2]s'
			END AS status
			FROM %[9]s AS sar WHERE sar.case_id = c.id AND sar.deleted_at IS NULL
		) AS s) AS sar_status`,
		models.CaseSarStatusPending, models.CaseSarStatusFiled, models.CaseSarStatusCancelled,
		dbmodels.TABLE_SAR_DECLARATIONS,
		models.SarStatusPending, models.SarStatusInReview, models.SarStatusFiled, models.SarStatusCancelled,
		dbmodels.TABLE_SUSPICIOUS_ACTIVITY_REPORTS,
		models.SarPending.String(), models.SarCompleted.String(),
	)
}

func (repo *MarbleDbRepository) GetCaseById(ctx context.Context, exec Executor, caseId string) (models.Case, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.Case{}, err
	}

	query := selectCasesWithJoinedFields().
		Where(squirrel.Eq{"c.id": caseId})

	return SqlToModel(
		ctx,
		exec,
		query,
		dbmodels.AdaptCaseWithContributorsAndTags,
	)
}

func (repo *MarbleDbRepository) GetCaseMetadataById(ctx context.Context, exec Executor, caseId string) (models.CaseMetadata, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.CaseMetadata{}, err
	}
	query := NewQueryBuilder().
		Select(dbmodels.SelectCaseColumn...).
		From(dbmodels.TABLE_CASES).
		Where(squirrel.Eq{"id": caseId})
	c, err := SqlToModel(
		ctx,
		exec,
		query,
		dbmodels.AdaptCase,
	)
	return c.GetMetadata(), err
}

func (repo *MarbleDbRepository) GetCaseByIdForUpdate(ctx context.Context, exec Executor, caseId string) (models.CaseMetadata, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.CaseMetadata{}, err
	}
	query := NewQueryBuilder().
		Select(dbmodels.SelectCaseColumn...).
		From(dbmodels.TABLE_CASES).
		Where(squirrel.Eq{"id": caseId}).
		Suffix("FOR UPDATE")
	c, err := SqlToModel(
		ctx,
		exec,
		query,
		dbmodels.AdaptCase,
	)
	return c.GetMetadata(), err
}

// LockCaseById locks the case until the transaction ends. Unlike GetCaseByIdForUpdate, it does not conflict with
// the foreign key locks that inserts of case events take, so concurrent transactions that already wrote events on the
// case wait for each other here instead of deadlocking.
func (repo *MarbleDbRepository) LockCaseById(ctx context.Context, exec Executor, caseId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Select("id").
		From(dbmodels.TABLE_CASES).
		Where(squirrel.Eq{"id": caseId}).
		Suffix("FOR NO KEY UPDATE"))
}

func (repo *MarbleDbRepository) GetCaseReferents(ctx context.Context, exec Executor, caseIds []string) ([]models.CaseReferents, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select("c.id as id").
		Column(fmt.Sprintf("case when c.assigned_to is null then null else row(%s) end as assignee",
			strings.Join(columnsNames("u", dbmodels.UserFields), ","))).
		Column(fmt.Sprintf("row(%s) as inbox", strings.Join(
			columnsNames("i", dbmodels.SelectInboxColumn), ",",
		))).
		From(dbmodels.TABLE_CASES + " c").
		LeftJoin(dbmodels.TABLE_USERS + " u on u.id = c.assigned_to").
		InnerJoin(dbmodels.TABLE_INBOXES + " i on i.id = c.inbox_id").
		Where(squirrel.Eq{"c.id": caseIds})

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptCaseReferents)
}

func (repo *MarbleDbRepository) CreateCase(ctx context.Context, exec Executor,
	createCaseAttributes models.CreateCaseAttributes, newCaseId string,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	err := ExecBuilder(
		ctx,
		exec,
		NewQueryBuilder().Insert(dbmodels.TABLE_CASES).
			Columns(
				"id",
				"inbox_id",
				"name",
				"org_id",
				"assigned_to",
				"type",
			).
			Values(
				newCaseId,
				createCaseAttributes.InboxId,
				createCaseAttributes.Name,
				createCaseAttributes.OrganizationId,
				createCaseAttributes.AssigneeId,
				createCaseAttributes.Type.String(),
			),
	)
	return err
}

func (repo *MarbleDbRepository) UpdateCase(ctx context.Context, exec Executor, updateCaseAttributes models.UpdateCaseAttributes) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().Update(dbmodels.TABLE_CASES).Where(squirrel.Eq{
		"id": updateCaseAttributes.Id,
	})

	if updateCaseAttributes.InboxId != nil {
		query = query.Set("inbox_id", *updateCaseAttributes.InboxId)
	}

	if updateCaseAttributes.Name != "" {
		query = query.Set("name", updateCaseAttributes.Name)
	}

	if updateCaseAttributes.Status != "" {
		query = query.Set("status", updateCaseAttributes.Status)
	}
	if updateCaseAttributes.Outcome != "" {
		query = query.Set("outcome", updateCaseAttributes.Outcome)
	}
	if updateCaseAttributes.Boost != models.BoostUnboost {
		query = query.Set("boost", updateCaseAttributes.Boost)
	}
	if updateCaseAttributes.Boost == models.BoostUnboost {
		query = query.Set("boost", nil)
	}
	if updateCaseAttributes.ReviewLevel != nil {
		query = query.Set("review_level", *updateCaseAttributes.ReviewLevel)
	}

	err := ExecBuilder(ctx, exec, query)
	return err
}

func (repo *MarbleDbRepository) UpdateCaseReviewLevel(ctx context.Context, exec Executor, caseId string, reviewLevel *string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CASES).
		Set("review_level", reviewLevel).
		Where(squirrel.Eq{"id": caseId})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) BoostCase(ctx context.Context, exec Executor, id string, reason models.BoostReason) error {
	return repo.UpdateCase(ctx, exec, models.UpdateCaseAttributes{Id: id, Boost: reason})
}

func (repo *MarbleDbRepository) UnboostCase(ctx context.Context, exec Executor, id string) error {
	return repo.UpdateCase(ctx, exec, models.UpdateCaseAttributes{Id: id, Boost: models.BoostUnboost})
}

func (repo *MarbleDbRepository) SnoozeCase(ctx context.Context, exec Executor, snoozeRequest models.CaseSnoozeRequest) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_CASES).
		Set("snoozed_until", snoozeRequest.Until).
		Where(squirrel.Eq{"id": snoozeRequest.CaseId})

	return ExecBuilder(ctx, exec, sql)
}

func (repo *MarbleDbRepository) UnsnoozeCase(ctx context.Context, exec Executor, caseId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_CASES).
		Set("snoozed_until", nil).
		Set("boost", nil).
		Where(squirrel.Eq{"id": caseId})

	return ExecBuilder(ctx, exec, sql)
}

func (repo *MarbleDbRepository) AssignCase(ctx context.Context, exec Executor, id string, userId *models.UserId) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CASES).
		Set("assigned_to", userId).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) UnassignCase(ctx context.Context, exec Executor, id string) error {
	return repo.AssignCase(ctx, exec, id, nil)
}

func (repo *MarbleDbRepository) CreateCaseTag(ctx context.Context, exec Executor, caseId, tagId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	err := ExecBuilder(
		ctx,
		exec,
		NewQueryBuilder().Insert(dbmodels.TABLE_CASE_TAGS).
			Columns(
				"case_id",
				"tag_id",
				"deleted_at",
			).
			Values(
				caseId,
				tagId,
				nil,
			).Suffix("ON CONFLICT DO NOTHING"),
	)
	return err
}

func (repo *MarbleDbRepository) ListCaseTagsByCaseId(ctx context.Context, exec Executor, caseId string) ([]models.CaseTag, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	return SqlToListOfModels(
		ctx, exec,
		NewQueryBuilder().
			Select(dbmodels.SelectCaseTagColumn...).
			From(dbmodels.TABLE_CASE_TAGS).
			Where(squirrel.Eq{"case_id": caseId}).
			Where(squirrel.Expr("deleted_at IS NULL")),
		dbmodels.AdaptCaseTag,
	)
}

func (repo *MarbleDbRepository) ListCaseTagsByTagId(ctx context.Context, exec Executor, tagId string) ([]models.CaseTag, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	return SqlToListOfModels(
		ctx, exec,
		NewQueryBuilder().
			Select(dbmodels.SelectCaseTagColumn...).
			From(dbmodels.TABLE_CASE_TAGS).
			Where(squirrel.Eq{"tag_id": tagId}).
			Where(squirrel.Expr("deleted_at IS NULL")),
		dbmodels.AdaptCaseTag,
	)
}

func (repo *MarbleDbRepository) SoftDeleteCaseTag(ctx context.Context, exec Executor, tagId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().Update(dbmodels.TABLE_CASE_TAGS).Where(squirrel.Eq{"id": tagId})
	query = query.Set("deleted_at", squirrel.Expr("NOW()"))

	err := ExecBuilder(ctx, exec, query)
	return err
}

func (repo *MarbleDbRepository) CreateDbCaseFile(ctx context.Context, exec Executor,
	createCaseFileAttributes models.CreateDbCaseFileInput,
) (models.CaseFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.CaseFile{}, err
	}

	query := NewQueryBuilder().Insert(dbmodels.TABLE_CASE_FILES).
		Columns(
			"id",
			"bucket_name",
			"case_id",
			"file_name",
			"file_reference",
		).
		Values(
			createCaseFileAttributes.Id,
			createCaseFileAttributes.BucketName,
			createCaseFileAttributes.CaseId,
			createCaseFileAttributes.FileName,
			createCaseFileAttributes.FileReference,
		).
		Suffix(fmt.Sprintf("returning %s", strings.Join(dbmodels.SelectCaseFileColumn, ", ")))

	return SqlToModel(ctx, exec, query, dbmodels.AdaptCaseFile)
}

func (repo *MarbleDbRepository) GetCaseFileById(ctx context.Context, exec Executor, caseFileId string) (models.CaseFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.CaseFile{}, err
	}

	return SqlToModel(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.SelectCaseFileColumn...).
			From(dbmodels.TABLE_CASE_FILES).
			Where(squirrel.Eq{"id": caseFileId}),
		dbmodels.AdaptCaseFile,
	)
}

func (repo *MarbleDbRepository) GetCasesFileByCaseId(ctx context.Context, exec Executor, caseId string) ([]models.CaseFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	return SqlToListOfModels(
		ctx,
		exec,
		NewQueryBuilder().
			Select(dbmodels.SelectCaseFileColumn...).
			From(dbmodels.TABLE_CASE_FILES).
			Where(squirrel.Eq{"case_id": caseId}).
			OrderBy("created_at DESC"),
		dbmodels.AdaptCaseFile,
	)
}

func (repo *MarbleDbRepository) GetCasesWithPivotValue(ctx context.Context, exec Executor,
	orgId uuid.UUID, pivotValue string,
) ([]models.Case, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectCaseColumn)...).
		Distinct().
		From(dbmodels.TABLE_DECISIONS + " d").
		InnerJoin("cases c on c.id = d.case_id").
		Where(squirrel.Eq{
			"d.org_id":      orgId,
			"d.pivot_value": pivotValue,
		}).
		OrderBy("c.created_at DESC").
		Limit(100)

	return SqlToListOfModels(ctx, exec, sql, dbmodels.AdaptCase)
}

func (repo *MarbleDbRepository) GetContinuousScreeningCasesWithObjectAttr(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	objectType, objectId string,
) ([]models.Case, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectCaseColumn)...).
		Distinct().
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS + " cs").
		InnerJoin(dbmodels.TABLE_CASES + " c on c.id = cs.case_id").
		Where(squirrel.Eq{
			"cs.org_id":      orgId,
			"cs.object_type": objectType,
			"cs.object_id":   objectId,
		}).
		OrderBy("c.created_at DESC").
		Limit(100)

	return SqlToListOfModels(ctx, exec, sql, dbmodels.AdaptCase)
}

// Define idx_cs_matches_screening_entity index for better performance
func (repo *MarbleDbRepository) GetContinuousScreeningCasesByEntityIdInMatches(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	entityId string,
) ([]models.Case, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectCaseColumn)...).
		Distinct().
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS + " cs").
		InnerJoin(dbmodels.TABLE_CASES + " c on c.id = cs.case_id").
		InnerJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES +
			" csm on csm.continuous_screening_id = cs.id").
		Where(squirrel.Eq{
			"cs.org_id":       orgId,
			"cs.trigger_type": "dataset_updated",
		}).
		Where(squirrel.Eq{
			"csm.opensanction_entity_id": entityId,
		}).
		OrderBy("c.created_at DESC").
		Limit(100)

	return SqlToListOfModels(ctx, exec, sql, dbmodels.AdaptCase)
}

func (repo *MarbleDbRepository) EscalateCase(ctx context.Context, exec Executor, id, inboxId string) error {
	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_CASES).
		SetMap(map[string]any{
			"inbox_id":      inboxId,
			"snoozed_until": nil,
			"assigned_to":   nil,
			"boost":         models.BoostEscalated,
		}).
		Where(squirrel.Eq{"id": id})

	return ExecBuilder(ctx, exec, sql)
}

func (repo *MarbleDbRepository) GetNextCase(ctx context.Context, exec Executor, c models.Case) (string, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return "", err
	}

	query := NewQueryBuilder().
		Select("id").
		From(dbmodels.TABLE_CASES).
		Where(squirrel.And{
			squirrel.Eq{
				"org_id":      c.OrganizationId,
				"inbox_id":    c.InboxId,
				"assigned_to": nil,
			},
			squirrel.NotEq{"status": "closed"},
		}).
		OrderBy("boost is null", "created_at", "id").
		Limit(1)

	sql, args, err := query.ToSql()
	if err != nil {
		return "", err
	}

	row := exec.QueryRow(ctx, sql, args...)

	var nextCaseId string

	if err := row.Scan(&nextCaseId); err != nil {
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return "", errors.Wrap(models.NotFoundError, "no next case")
		default:
			return "", err
		}
	}

	return nextCaseId, nil
}

// casesRelatedToObjectCTE defines the CTE prefix shared by queries that find cases
// related to an ingested object. The CTE chain:
//  1. Find all links where this table is the arrival table
//  2. Find all pivots whose path ends with one of those links, effectively finding the pivots to that table,
//     plus pivots defined directly on a field of that table (no belongs_to link, pivot uses field_id instead of a path)
//  3. Find all decisions whose pivot ID is one of those pivots, and whose pivot value is the record under evaluation
//  4. Include cases with an explicit manual link to that record
//
// Soft-deleted pivots are intentionally included: historical decisions keep referencing
// their pivot_id after the pivot is deleted, and must still surface related cases.
//
// Parameters: $1 = orgId, $2 = objectType (table name), $3 = objectId (pivot value).
// Exposes a `related_cases(case_id)` CTE for the caller to join against.
const casesRelatedToObjectCTE = `
	with
		target_table_id as (
			select id
			from data_model_tables
			where organization_id = $1 and name = $2
		),
		link_ids as (
			select id
			from data_model_links
			where parent_table_id = (select id from target_table_id)
		),
		pivot_ids as (
			select p.id
			from data_model_pivots p
			inner join link_ids l on p.path_link_ids[cardinality(p.path_link_ids)] = l.id
			where p.organization_id = $1
			union
			select p.id
			from data_model_pivots p
			where p.organization_id = $1
				and p.field_id is not null
				and p.base_table_id = (select id from target_table_id)
		),
		related_cases as (
			select case_id
			from decisions d
			inner join pivot_ids as p on d.pivot_id = p.id and d.pivot_value = $3
			where org_id = $1
			union
			select case_id
			from case_manual_entities
			where org_id = $1 and table_name = $2 and object_id = $3
		)
`

func (repo *MarbleDbRepository) GetCasesRelatedToObject(ctx context.Context, exec Executor, orgId uuid.UUID, objectType, objectId string) ([]models.Case, error) {
	sql := fmt.Sprintf(`
		%s
		select %s
		from cases c
		inner join related_cases on related_cases.case_id = c.id
		where c.org_id = $1
		order by c.created_at desc, c.id desc
		limit %d
	`, casesRelatedToObjectCTE, strings.Join(dbmodels.SelectCaseColumn, ","), 200)

	rows, err := exec.Query(
		ctx,
		sql,
		orgId,
		objectType,
		objectId,
	)
	if err != nil {
		return nil, err
	}

	cases, err := pgx.CollectRows(rows, pgx.RowToStructByName[dbmodels.DBCase])
	if err != nil {
		return nil, err
	}

	return pure_utils.MapErr(cases, dbmodels.AdaptCase)
}

func (repo *MarbleDbRepository) ObjectHasConfirmedRisks(ctx context.Context, exec Executor, orgId uuid.UUID, objectType, objectId string) (bool, error) {
	sql := casesRelatedToObjectCTE + `
		select exists(
			select 1
			from cases c
			inner join related_cases on c.id = related_cases.case_id
			where c.outcome = 'confirmed_risk'
		)
	`

	row := exec.QueryRow(
		ctx,
		sql,
		orgId,
		objectType,
		objectId,
	)

	var hasConfirmedRisks bool

	if err := row.Scan(&hasConfirmedRisks); err != nil {
		return false, err
	}

	return hasConfirmedRisks, nil
}

// Count the number of cases for each organization in the given time range, return a map of orgId to count
// From date is inclusive, to date is exclusive
func (repo *MarbleDbRepository) CountCasesByOrg(ctx context.Context, exec Executor,
	orgIds []string, from, to time.Time,
) (map[string]int, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select("org_id, count(*) as count").
		From(dbmodels.TABLE_CASES).
		Where(squirrel.Eq{"org_id": orgIds}).
		Where(squirrel.GtOrEq{"created_at": from}).
		Where(squirrel.Lt{"created_at": to}).
		GroupBy("org_id")

	return countByHelper(ctx, exec, query, orgIds)
}
