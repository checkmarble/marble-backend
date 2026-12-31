package repositories

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (repo *MarbleDbRepository) GetContinuousScreeningConfig(ctx context.Context, exec Executor, Id uuid.UUID) (models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningConfig{}, err
	}

	sql := NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectContinuousScreeningConfigColumnList)...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS + " c").
		InnerJoin(dbmodels.TABLE_ORGANIZATION + " o on c.org_id = o.id and c.provider = coalesce(o.screening_providers->>'continuous_monitoring', 'opensanctions')").
		Where(squirrel.Eq{"c.id": Id})

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

// Get the latest continuous screening config by stable id
func (repo *MarbleDbRepository) GetContinuousScreeningConfigByStableId(ctx context.Context,
	exec Executor, stableId uuid.UUID,
) (models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningConfig{}, err
	}

	sql := NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectContinuousScreeningConfigColumnList)...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS + " c").
		Where(squirrel.Eq{"stable_id": stableId}).
		InnerJoin(dbmodels.TABLE_ORGANIZATION + " o on c.org_id = o.id and c.provider = coalesce(o.screening_providers->>'continuous_monitoring', 'opensanctions')").
		OrderBy("c.created_at DESC").
		Limit(1)

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

// Fetch enabled continuous screening configs for a given object type and org id
func (repo *MarbleDbRepository) ListContinuousScreeningConfigByObjectType(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	objectType string,
) ([]models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningConfigColumnList...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Expr("? = ANY(object_types)", objectType)).
		Where(squirrel.Eq{"provider": provider}).
		Where(squirrel.Eq{"enabled": true})

	return SqlToListOfModels(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

func (repo *MarbleDbRepository) ListContinuousScreeningConfigByStableIds(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	stableIds []uuid.UUID,
) ([]models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningConfigColumnList...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Expr("stable_id = ANY(?)", stableIds)).
		Where(squirrel.Eq{"provider": provider}).
		Where(squirrel.Eq{"enabled": true})

	return SqlToListOfModels(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

func (repo *MarbleDbRepository) GetContinuousScreeningConfigsByOrgId(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	provider models.ScreeningProvider,
) ([]models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	sql := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningConfigColumnList...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Eq{"provider": provider}).
		Where(squirrel.Eq{"enabled": true})

	return SqlToListOfModels(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

func (repo *MarbleDbRepository) ListContinuousScreeningConfigs(
	ctx context.Context,
	exec Executor,
) ([]models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(columnsNames("c", dbmodels.SelectContinuousScreeningConfigColumnList)...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS + " c").
		Where(squirrel.Eq{"enabled": true}).
		InnerJoin(dbmodels.TABLE_ORGANIZATION + " o on c.org_id = o.id and c.provider = coalesce(o.screening_providers->>'continuous_monitoring', 'opensanctions')").
		OrderBy("c.id")

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningConfig)
}

// `enabled` is set to true by default (see: `20251105100110_continuous_screening_config.sql` migration)
func (repo *MarbleDbRepository) CreateContinuousScreeningConfig(ctx context.Context, exec Executor,
	input models.CreateContinuousScreeningConfig,
) (models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningConfig{}, err
	}

	if input.Provider == models.ScreeningProviderOpenSanctions {
		if len(input.Filters.Resolve().ToLegacyDatasets()) == 0 {
			return models.ContinuousScreeningConfig{},
				errors.New("datasets are required for continuous screening config")
		}
	}

	sql := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningConfigColumnList, ","))).
		Columns(
			"id",
			"org_id",
			"stable_id",
			"inbox_id",
			"name",
			"description",
			"algorithm",
			"provider",
			"datasets",
			"filters",
			"match_threshold",
			"match_limit",
			"object_types",
			"weights",
		).
		Values(
			pure_utils.NewId(),
			input.OrgId,
			input.StableId,
			input.InboxId,
			input.Name,
			input.Description,
			input.Algorithm,
			input.Provider,
			input.Datasets,
			input.Filters,
			input.MatchThreshold,
			input.MatchLimit,
			input.ObjectTypes,
			input.Weights,
		)

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningConfig(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
	input models.UpdateContinuousScreeningConfig,
) (models.ContinuousScreeningConfig, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningConfig{}, err
	}

	countUpdate := 0

	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningConfigColumnList, ","))).
		Set("updated_at", squirrel.Expr("NOW()")).
		Where(squirrel.Eq{"id": id})

	if input.Name != nil {
		sql = sql.Set("name", *input.Name)
		countUpdate++
	}
	if input.Description != nil {
		sql = sql.Set("description", *input.Description)
		countUpdate++
	}
	if input.Algorithm != nil {
		sql = sql.Set("algorithm", *input.Algorithm)
		countUpdate++
	}
	if input.Datasets != nil {
		sql = sql.Set("datasets", *input.Datasets)
		countUpdate++
	}
	if input.Filters != nil {
		sql = sql.Set("filters", *input.Filters)
		countUpdate++
	}
	if input.MatchThreshold != nil {
		sql = sql.Set("match_threshold", *input.MatchThreshold)
		countUpdate++
	}
	if input.MatchLimit != nil {
		sql = sql.Set("match_limit", *input.MatchLimit)
		countUpdate++
	}
	if input.Enabled != nil {
		sql = sql.Set("enabled", *input.Enabled)
		countUpdate++
	}
	if input.ObjectTypes != nil {
		sql = sql.Set("object_types", *input.ObjectTypes)
		countUpdate++
	}
	if input.InboxId != nil {
		sql = sql.Set("inbox_id", *input.InboxId)
		countUpdate++
	}

	if countUpdate == 0 {
		config, err := repo.GetContinuousScreeningConfig(ctx, exec, id)
		if err != nil {
			return models.ContinuousScreeningConfig{}, err
		}
		return config, nil
	}

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptContinuousScreeningConfig)
}

// For this method, we use the ScreeningWithMatches struct to insert the continuous screening.
// The struct contains all information we need and we reuse the struct which is built from OpenSanction Search Response.
func (repo *MarbleDbRepository) InsertContinuousScreening(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreening,
) (models.ContinuousScreeningWithMatches, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	// The caller may pre-assign the id (so it can offload the entity payload to blob storage,
	// keyed by this id, before insert). Generate one when it isn't set.
	id := input.Id
	if id == uuid.Nil {
		id = pure_utils.NewId()
	}

	sql := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningColumn, ","))).
		Columns(
			"id",
			"org_id",
			"continuous_screening_config_id",
			"continuous_screening_config_stable_id",
			"provider",
			"object_type",
			"object_id",
			"object_internal_id",
			"opensanction_entity_id",
			"opensanction_entity_payload",
			"status",
			"trigger_type",
			"search_input",
			"is_partial",
			"number_of_matches",
		).
		Values(
			id,
			input.Config.OrgId,
			input.Config.Id,
			input.Config.StableId,
			input.Config.Provider,
			input.ObjectType,
			input.ObjectId,
			input.ObjectInternalId,
			input.OpenSanctionEntityId,
			input.OpenSanctionEntityPayload,
			input.Screening.Status.String(),
			input.TriggerType.String(),
			input.Screening.SearchInput,
			input.Screening.Partial,
			input.Screening.NumberOfMatches,
		)

	cs, err := SqlToModel(ctx, exec, sql, dbmodels.AdaptContinuousScreening)
	if err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	if len(input.Screening.Matches) == 0 {
		return models.ContinuousScreeningWithMatches{ContinuousScreening: cs}, nil
	}

	matchSql := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningMatchesColumn, ","))).
		Columns("id", "continuous_screening_id", "opensanction_entity_id", "payload")

	for _, match := range input.Screening.Matches {
		// Matches offloaded by the caller carry a pre-assigned id (their blob key); otherwise
		// generate one here.
		matchId := match.Id
		if matchId == "" {
			matchId = pure_utils.NewId().String()
		}

		matchSql = matchSql.Values(matchId, id, match.EntityId, match.Payload)
	}

	matches, err := SqlToListOfModels(ctx, exec, matchSql, dbmodels.AdaptContinuousScreeningMatch)
	if err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	return models.ContinuousScreeningWithMatches{ContinuousScreening: cs, Matches: matches}, nil
}

func (repo *MarbleDbRepository) InsertContinuousScreeningMatches(
	ctx context.Context,
	exec Executor,
	screeningId uuid.UUID,
	matches []models.ContinuousScreeningMatch,
) ([]models.ContinuousScreeningMatch, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	if len(matches) == 0 {
		return nil, nil
	}

	matchSql := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningMatchesColumn, ","))).
		Columns("id", "continuous_screening_id", "opensanction_entity_id", "payload")

	for _, match := range matches {
		// Matches offloaded by the caller carry a pre-assigned id (their blob key); otherwise
		// generate one here.
		matchId := match.Id
		if matchId == uuid.Nil {
			matchId = pure_utils.NewId()
		}

		matchSql = matchSql.Values(matchId, screeningId, match.OpenSanctionEntityId, match.Payload)
	}

	return SqlToListOfModels(ctx, exec, matchSql, dbmodels.AdaptContinuousScreeningMatch)
}

func (repo *MarbleDbRepository) GetContinuousScreeningById(ctx context.Context, exec Executor, id string) (models.ContinuousScreening, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreening{}, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreening)
}

func (repo *MarbleDbRepository) GetContinuousScreeningWithMatchesById(ctx context.Context,
	exec Executor, id uuid.UUID,
) (models.ContinuousScreeningWithMatches, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningWithMatches{}, err
	}

	query := selectContinuousScreeningWithMatches().
		Where(squirrel.Eq{"cs.id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningWithMatches)
}

func (repo *MarbleDbRepository) ListContinuousScreeningsWithMatchesByCaseId(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	caseId string,
) ([]models.ContinuousScreeningWithMatches, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := selectContinuousScreeningWithMatches().
		Where(squirrel.Eq{"cs.org_id": orgId, "cs.case_id": caseId})

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningWithMatches)
}

// AreContinuousScreeningsOfCaseAllNoHit tells whether no screening of the case is in another status than no_hit.
func (repo *MarbleDbRepository) AreContinuousScreeningsOfCaseAllNoHit(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	caseId string,
) (bool, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return false, err
	}

	query := NewQueryBuilder().
		Select("1").
		Prefix("SELECT NOT EXISTS (").
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"org_id": orgId, "case_id": caseId}).
		Where(squirrel.NotEq{"status": models.ScreeningStatusNoHit.String()}).
		Suffix(")")

	return SqlToRow(ctx, exec, query, pgx.RowTo[bool])
}

func (repo *MarbleDbRepository) ListContinuousScreeningsByIds(ctx context.Context, exec Executor, ids []uuid.UUID) ([]models.ContinuousScreening, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": ids})

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreening)
}

func (repo *MarbleDbRepository) ListContinuousScreeningsForOrg(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	paginationAndSorting models.PaginationAndSorting,
) ([]models.ContinuousScreeningWithMatches, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	if paginationAndSorting.Sorting != models.SortingFieldCreatedAt {
		return nil, errors.Wrapf(models.BadParameterError, "invalid sorting field: %s", paginationAndSorting.Sorting)
	}

	orderCond := fmt.Sprintf("cs.%s %s, cs.id %s", paginationAndSorting.Sorting,
		paginationAndSorting.Order, paginationAndSorting.Order)

	query := selectContinuousScreeningWithMatches().
		Where(squirrel.Eq{"cs.org_id": orgId}).
		OrderBy(orderCond).
		Limit(uint64(paginationAndSorting.Limit))

	var offset models.ContinuousScreening
	if paginationAndSorting.OffsetId != "" {
		var err error
		offset, err = repo.GetContinuousScreeningById(ctx, exec, paginationAndSorting.OffsetId)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.Wrap(models.NotFoundError,
				"No row found matching the provided offsetId")
		} else if err != nil {
			return nil, errors.Wrap(err,
				"failed to fetch continuous screening corresponding to the provided offsetId")
		}
	}
	var err error
	query, err = applyContinuousScreeningPaginationFilters(query, paginationAndSorting, offset)
	if err != nil {
		return nil, err
	}

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningWithMatches)
}

func selectContinuousScreeningWithMatches() squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select(columnsNames("cs", dbmodels.SelectContinuousScreeningColumn)...).
		Column(fmt.Sprintf("ARRAY_AGG(ROW(%s)) FILTER (WHERE csm.id IS NOT NULL) AS matches",
			strings.Join(columnsNames("csm", dbmodels.SelectContinuousScreeningMatchesColumn), ","))).
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS + " AS cs").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES +
			" AS csm ON (cs.id = csm.continuous_screening_id)").
		GroupBy(columnsNames("cs", dbmodels.SelectContinuousScreeningColumn)...)
}

func applyContinuousScreeningPaginationFilters(query squirrel.SelectBuilder, p models.PaginationAndSorting,
	offset models.ContinuousScreening,
) (squirrel.SelectBuilder, error) {
	if p.OffsetId == "" {
		return query, nil
	}

	var offsetValue any
	switch p.Sorting {
	case models.ContinuousScreeningSortingCreatedAt:
		offsetValue = offset.CreatedAt
	default:
		// only ordering and pagination by created_at is allowed for now
		return query, errors.Errorf("invalid sorting field: %w", models.BadParameterError)
	}

	args := []any{offsetValue, p.OffsetId}
	if p.Order == models.SortingOrderDesc {
		query = query.Where(fmt.Sprintf("(cs.%s, cs.id) < (?, ?)", p.Sorting), args...)
	} else {
		query = query.Where(fmt.Sprintf("(cs.%s, cs.id) > (?, ?)", p.Sorting), args...)
	}

	return query, nil
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningsCaseId(ctx context.Context, exec Executor, ids []uuid.UUID, caseId string) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": ids}).
		Set("case_id", caseId).
		Set("updated_at", squirrel.Expr("NOW()"))

	return ExecBuilder(ctx, exec, query)
}

// This function is used to check if the screening result is the same as the existing one (if exists)
// Get the latest screening result in review and attached to a case for a given object id and object type
func (repo *MarbleDbRepository) GetContinuousScreeningByObjectId(
	ctx context.Context,
	exec Executor,
	objectId string,
	objectType string,
	orgId uuid.UUID,
	status *models.ScreeningStatus,
	inCase bool,
) (*models.ContinuousScreeningWithMatches, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := selectContinuousScreeningWithMatches().
		Where(squirrel.Eq{"cs.org_id": orgId}).
		Where(squirrel.Eq{"cs.object_type": objectType}).
		Where(squirrel.Eq{"cs.object_id": objectId}).
		OrderBy("cs.created_at DESC").
		Limit(1)

	if status != nil {
		query = query.Where(squirrel.Eq{"cs.status": status.String()})
	}
	if inCase {
		query = query.Where("cs.case_id IS NOT NULL")
	}

	return SqlToOptionalModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningWithMatches)
}

// LockContinuousScreeningById locks the screening until the transaction ends. Every transaction that
// writes a screening's matches takes this lock first, so they always lock the screening before its matches
// and cannot deadlock each other.
//
// It takes FOR NO KEY UPDATE, the lock a plain UPDATE takes: it makes writers of the screening wait for
// each other, but does not block inserting rows that reference the screening, such as new matches.
func (repo *MarbleDbRepository) LockContinuousScreeningById(ctx context.Context, exec Executor, id uuid.UUID) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	return ExecBuilder(ctx, exec, lockContinuousScreeningByIdQuery(id))
}

func lockContinuousScreeningByIdQuery(id uuid.UUID) squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select("id").
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": id}).
		Suffix("FOR NO KEY UPDATE")
}

// LockContinuousScreeningByMatchId locks the screening that owns the match, like LockContinuousScreeningById.
// Reviews of the same screening then run one after another, and each one sees the matches the previous
// one reviewed: without it, two reviews of the last two pending matches each count the other as pending,
// and neither moves the screening out of review.
func (repo *MarbleDbRepository) LockContinuousScreeningByMatchId(ctx context.Context, exec Executor, matchId uuid.UUID) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	return ExecBuilder(ctx, exec, lockContinuousScreeningByMatchIdQuery(matchId))
}

func lockContinuousScreeningByMatchIdQuery(matchId uuid.UUID) squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select("cs.id").
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS + " AS cs").
		Join(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES + " AS csm ON csm.continuous_screening_id = cs.id").
		Where(squirrel.Eq{"csm.id": matchId}).
		Suffix("FOR NO KEY UPDATE OF cs")
}

func (repo *MarbleDbRepository) GetContinuousScreeningMatch(ctx context.Context, exec Executor, id uuid.UUID) (models.ContinuousScreeningMatch, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningMatch{}, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningMatchesColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Where(squirrel.Eq{"id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningMatch)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningMatchStatus(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
	newStatus models.ScreeningMatchStatus,
	reviewedBy *uuid.UUID,
) (models.ContinuousScreeningMatch, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningMatch{}, err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Where(squirrel.Eq{"id": id}).
		Set("status", newStatus.String()).
		Set("reviewed_by", reviewedBy).
		Set("updated_at", squirrel.Expr("NOW()")).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningMatchesColumn, ",")))

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningMatch)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningMatchStatusByBatch(
	ctx context.Context,
	exec Executor,
	ids []uuid.UUID,
	newStatus models.ScreeningMatchStatus,
	reviewedBy *uuid.UUID,
) ([]models.ContinuousScreeningMatch, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	if len(ids) == 0 {
		return nil, nil
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Where(squirrel.Eq{"id": ids}).
		Set("status", newStatus.String()).
		Set("reviewed_by", reviewedBy).
		Set("updated_at", squirrel.Expr("NOW()")).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningMatchesColumn, ",")))

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningMatch)
}

func (repo *MarbleDbRepository) ListContinuousScreeningMatchCommentsByMatchIds(
	ctx context.Context,
	exec Executor,
	ids []uuid.UUID,
) ([]models.ScreeningMatchComment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	query := NewQueryBuilder().
		Select(dbmodels.SelectScreeningMatchCommentsColumn...).
		From(dbmodels.TABLE_SCREENING_MATCH_COMMENTS).
		Where(squirrel.Eq{"continuous_screening_match_id": ids})

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptScreeningMatchComment)
}

func (repo *MarbleDbRepository) AddContinuousScreeningMatchComment(
	ctx context.Context,
	exec Executor,
	comment models.ScreeningMatchComment,
) (models.ScreeningMatchComment, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ScreeningMatchComment{}, err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SCREENING_MATCH_COMMENTS).
		Columns("id", "continuous_screening_match_id", "commented_by", "comment", "tentative_review").
		Values(pure_utils.NewId(), comment.MatchId, comment.CommenterId, comment.Comment, comment.TentativeReview).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectScreeningMatchCommentsColumn, ",")))

	return SqlToModel(ctx, exec, query, dbmodels.AdaptScreeningMatchComment)
}

func (repo *MarbleDbRepository) SetContinuousScreeningMatchTentativeReview(
	ctx context.Context,
	exec Executor,
	comment models.ScreeningMatchComment,
) (models.ScreeningMatchComment, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ScreeningMatchComment{}, err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_SCREENING_MATCH_COMMENTS).
		Set("superseded_at", squirrel.Expr("now()")).
		Where("continuous_screening_match_id = ?", comment.MatchId).
		Where("tentative_review is not null").
		Where("superseded_at is null")

	if err := ExecBuilder(ctx, exec, query); err != nil {
		return models.ScreeningMatchComment{}, err
	}

	return repo.AddContinuousScreeningMatchComment(ctx, exec, comment)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningStatus(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
	newStatus models.ScreeningStatus,
) (models.ContinuousScreening, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreening{}, err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": id}).
		Set("status", newStatus.String()).
		Set("updated_at", squirrel.Expr("NOW()")).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningColumn, ",")))

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreening)
}

func (repo *MarbleDbRepository) UpdateContinuousScreening(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
	input models.UpdateContinuousScreeningInput,
) (models.ContinuousScreening, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreening{}, err
	}

	updated := false
	sql := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": id}).
		Set("updated_at", squirrel.Expr("NOW()")).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningColumn, ",")))

	if input.Status != nil {
		sql = sql.Set("status", input.Status.String())
		updated = true
	}
	if input.IsPartial != nil {
		sql = sql.Set("is_partial", *input.IsPartial)
		updated = true
	}
	if input.NumberOfMatches != nil {
		sql = sql.Set("number_of_matches", *input.NumberOfMatches)
		updated = true
	}
	if input.CaseId != nil {
		sql = sql.Set("case_id", *input.CaseId)
		updated = true
	}

	if !updated {
		return repo.GetContinuousScreeningById(ctx, exec, id.String())
	}

	return SqlToModel(ctx, exec, sql, dbmodels.AdaptContinuousScreening)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningEntityEnrichedPayload(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
	enrichedPayload []byte,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": id}).
		Set("opensanction_entity_payload", enrichedPayload).
		Set("opensanction_entity_enriched", true).
		Set("updated_at", squirrel.Expr("NOW()"))

	return ExecBuilder(ctx, exec, query)
}

// SetContinuousScreeningEntityEnriched marks the entity as enriched without touching the payload
// column.
func (repo *MarbleDbRepository) SetContinuousScreeningEntityEnriched(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"id": id}).
		Set("opensanction_entity_enriched", true).
		Set("updated_at", squirrel.Expr("NOW()"))

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningMatchEnrichedPayload(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
	enrichedPayload []byte,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Where(squirrel.Eq{"id": id}).
		Set("payload", enrichedPayload).
		Set("enriched", true).
		Set("updated_at", squirrel.Expr("NOW()"))

	return ExecBuilder(ctx, exec, query)
}

// SetContinuousScreeningMatchEnriched marks a match as enriched without touching the payload
// column.
func (repo *MarbleDbRepository) SetContinuousScreeningMatchEnriched(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_MATCHES).
		Where(squirrel.Eq{"id": id}).
		Set("enriched", true).
		Set("updated_at", squirrel.Expr("NOW()"))

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetLastProcessedVersion(
	ctx context.Context,
	exec Executor,
	datasetName string,
) (models.ContinuousScreeningDatasetUpdate, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningDatasetUpdate{}, err
	}

	// Use order by version descending to get the latest version because the version from OpenSanctions use date based versioning
	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDatasetUpdateColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_UPDATES).
		Where(squirrel.Eq{"dataset_name": datasetName}).
		OrderBy("version DESC").
		Limit(1)

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetUpdate)
}

// ListContinuousScreeningDatasetUpdates returns the stored dataset-update history (paginated by
// created_at) completed with aggregated processing job status for the given org/provider. The
// caller overlays fresh catalog data (title, live version, freshness) on top of these rows.
//
// The job status is left-joined via a LATERAL aggregate scoped to the dataset update, org and
// provider: a dataset update may have several jobs (one per config), and a plain join would
// multiply rows and break the keyset pagination window.
func (repo *MarbleDbRepository) ListContinuousScreeningDatasetUpdates(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	pagination models.PaginationAndSorting,
) ([]models.ContinuousScreeningDatasetUpdateEnriched, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query, err := continuousScreeningDatasetUpdatesQuery(orgId, provider, pagination)
	if err != nil {
		return nil, err
	}

	offsetQuery := NewQueryBuilder().
		Select(fmt.Sprintf("%s AS offset_value", pagination.Sorting)).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_UPDATES).
		Where(squirrel.Eq{"id": pagination.OffsetId})

	query, err = repo.applyContinuousScreeningKeysetPagination(
		ctx, exec, query, offsetQuery, "ds", pagination)
	if err != nil {
		return nil, err
	}

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetUpdateEnriched)
}

func continuousScreeningDatasetUpdatesQuery(
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	pagination models.PaginationAndSorting,
) (squirrel.SelectBuilder, error) {
	// Only created_at sorting is supported (table has no updated_at column).
	if err := validateContinuousScreeningSorting(
		pagination, models.SortingFieldCreatedAt,
	); err != nil {
		return squirrel.SelectBuilder{}, err
	}

	jobAggregate := continuousScreeningUpdateJobsQuery(
		orgId,
		provider,
		"(COUNT(*) FILTER (WHERE ucs.status = 'completed'))::int AS completed_count",
		"(COUNT(*) FILTER (WHERE ucs.status = 'processing'))::int AS processing_count",
		"(COUNT(*) FILTER (WHERE ucs.status = 'pending'))::int AS pending_count",
		"(COUNT(*) FILTER (WHERE ucs.status = 'failed'))::int AS failed_count",
		"COUNT(ucs.id)::int AS total_jobs",
		`COALESCE(SUM(
			CASE
				WHEN ucs.status = 'completed' THEN ds.total_items
				ELSE COALESCE(off.items_processed, 0)
			END
		), 0)::int AS items_processed`,
		"(COUNT(ucs.id) * ds.total_items)::int AS items_total",
		`CASE
			WHEN COUNT(*) FILTER (WHERE ucs.status = 'failed') > 0 THEN 'failed'
			WHEN COUNT(*) FILTER (WHERE ucs.status = 'pending') > 0 THEN 'pending'
			WHEN COUNT(*) FILTER (WHERE ucs.status = 'processing') > 0 THEN 'processing'
			WHEN COUNT(*) FILTER (WHERE ucs.status = 'completed') > 0 THEN 'completed'
			WHEN COUNT(*) FILTER (WHERE ucs.status = 'skipped') > 0 THEN 'skipped'
			ELSE 'pending'
		END AS status`,
	).
		Where("ucs.continuous_screening_dataset_update_id = ds.id").
		// Keep nested placeholders unnumbered so the outer query can number all arguments once.
		PlaceholderFormat(squirrel.Question)

	return NewQueryBuilder().
		Select(columnsNames("ds", dbmodels.SelectContinuousScreeningDatasetUpdateColumn)...).
		Column("job.status AS status").
		Column("job.completed_count AS completed_count").
		Column("job.processing_count AS processing_count").
		Column("job.pending_count AS pending_count").
		Column("job.failed_count AS failed_count").
		Column("job.total_jobs AS total_jobs").
		Column("job.items_processed AS items_processed").
		Column("job.items_total AS items_total").
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_UPDATES + " AS ds").
		JoinClause(squirrel.Expr("LEFT JOIN LATERAL (?) job ON true", jobAggregate)).
		OrderBy(continuousScreeningKeysetOrder("ds", pagination)).
		Limit(uint64(pagination.Limit)), nil
}

func (repo *MarbleDbRepository) ListContinuousScreeningUpdateJobs(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	pagination models.PaginationAndSorting,
) ([]models.ContinuousScreeningUpdateJobSummary, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query, err := continuousScreeningUpdateJobDetailsQuery(orgId, provider, pagination)
	if err != nil {
		return nil, err
	}

	// Fetch the cursor row with the same org/provider scope as the result query.
	offsetQuery := continuousScreeningUpdateJobsQuery(
		orgId,
		provider,
		fmt.Sprintf("ucs.%s AS offset_value", pagination.Sorting),
	).Where(squirrel.Eq{"ucs.id": pagination.OffsetId})

	query, err = repo.applyContinuousScreeningKeysetPagination(
		ctx, exec, query, offsetQuery, "ucs", pagination)
	if err != nil {
		return nil, err
	}

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningUpdateJobSummary)
}

func continuousScreeningUpdateJobDetailsQuery(
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	pagination models.PaginationAndSorting,
) (squirrel.SelectBuilder, error) {
	// The update_jobs table has both created_at and updated_at columns.
	if err := validateContinuousScreeningSorting(
		pagination,
		models.SortingFieldCreatedAt,
		models.SortingFieldUpdatedAt,
	); err != nil {
		return squirrel.SelectBuilder{}, err
	}

	return continuousScreeningUpdateJobsQuery(
		orgId,
		provider,
		"ucs.id AS id",
		"ucs.status AS status",
		"ucs.started_at AS job_start",
		"ucs.finished_at AS job_end",
		"cs.name AS config_name",
		"cs.description AS description",
		"ds.total_items AS total_items",
		"ds.created_at AS reception_time",
		"ds.version AS version",
		"off.items_processed AS processed",
	).
		Column(fmt.Sprintf("ARRAY_AGG(ROW(%s)) FILTER (WHERE err.id IS NOT NULL) AS errors",
			strings.Join(columnsNames("err", dbmodels.SelectContinuousScreeningJobErrorColumn), ","))).
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS+
			" AS cs ON (ucs.continuous_screening_config_id = cs.id)").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_UPDATES+
			" AS ds ON (ucs.continuous_screening_dataset_update_id = ds.id)").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_JOB_ERRORS+
			" AS err ON (err.continuous_screening_update_job_id = ucs.id)").
		GroupBy("ucs.id", "ucs.status", "ucs.created_at", "ucs.updated_at",
			"ucs.started_at", "ucs.finished_at",
			"cs.name", "cs.description", "ds.total_items", "ds.created_at",
			"ds.version", "off.items_processed").
		OrderBy(continuousScreeningKeysetOrder("ucs", pagination)).
		Limit(uint64(pagination.Limit)), nil
}

func continuousScreeningUpdateJobsQuery(
	orgId uuid.UUID,
	provider models.ScreeningProvider,
	columns ...string,
) squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select(columns...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_UPDATE_JOBS + " AS ucs").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_JOB_OFFSETS +
			" AS off ON (off.continuous_screening_update_job_id = ucs.id)").
		Where(squirrel.Eq{
			"ucs.org_id":   orgId,
			"ucs.provider": provider,
		})
}

type continuousScreeningPaginationOffset struct {
	Value time.Time `db:"offset_value"`
}

func validateContinuousScreeningSorting(
	pagination models.PaginationAndSorting,
	allowed ...models.SortingField,
) error {
	for _, sorting := range allowed {
		if pagination.Sorting == sorting {
			return nil
		}
	}

	return errors.Wrapf(models.BadParameterError,
		"invalid sorting field: %s", pagination.Sorting)
}

func continuousScreeningKeysetOrder(
	tableAlias string,
	pagination models.PaginationAndSorting,
) string {
	return fmt.Sprintf("%s.%s %s, %s.id %s",
		tableAlias, pagination.Sorting, pagination.Order, tableAlias, pagination.Order)
}

func (repo *MarbleDbRepository) applyContinuousScreeningKeysetPagination(
	ctx context.Context,
	exec Executor,
	query squirrel.SelectBuilder,
	offsetQuery squirrel.SelectBuilder,
	tableAlias string,
	p models.PaginationAndSorting,
) (squirrel.SelectBuilder, error) {
	if p.OffsetId == "" {
		return query, nil
	}

	offset, err := SqlToModel(
		ctx, exec, offsetQuery, func(offset continuousScreeningPaginationOffset) (time.Time, error) {
			return offset.Value, nil
		})
	// SqlToModel already maps a missing row to NotFoundError; restate it against the offsetId.
	if errors.Is(err, models.NotFoundError) {
		return query, errors.Wrap(models.NotFoundError,
			"No row found matching the provided offsetId")
	} else if err != nil {
		return query, errors.Wrap(err,
			"failed to fetch row corresponding to the provided offsetId")
	}

	return applyContinuousScreeningKeysetCondition(query, tableAlias, p, offset), nil
}

func applyContinuousScreeningKeysetCondition(
	query squirrel.SelectBuilder,
	tableAlias string,
	p models.PaginationAndSorting,
	offset time.Time,
) squirrel.SelectBuilder {
	operator := ">"
	if p.Order == models.SortingOrderDesc {
		operator = "<"
	}

	return query.Where(
		fmt.Sprintf("(%s.%s, %s.id) %s (?, ?)",
			tableAlias, p.Sorting, tableAlias, operator),
		offset,
		p.OffsetId,
	)
}

func (repo *MarbleDbRepository) ListContinuousScreeningClientDataIndexing(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	indexVersion *string,
	pagination models.PaginationAndSorting,
) (models.ContinuousScreeningClientDataIndexing, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningClientDataIndexing{}, err
	}

	// The dataset files table only has created_at.
	if err := validateContinuousScreeningSorting(pagination, models.SortingFieldCreatedAt); err != nil {
		return models.ContinuousScreeningClientDataIndexing{}, err
	}

	pendingItems, err := repo.countPendingContinuousScreeningClientDataIndexing(
		ctx, exec, orgId, indexVersion)
	if err != nil {
		return models.ContinuousScreeningClientDataIndexing{}, err
	}

	query := continuousScreeningClientDataIndexingAggregateQuery(orgId, indexVersion).
		OrderBy(continuousScreeningKeysetOrder("df", pagination)).
		Limit(uint64(pagination.Limit))

	// Fetch the cursor row with the same org/file type/version scope as the result query, so an
	// id outside that scope is not accepted as a cursor.
	offsetQuery := continuousScreeningClientDataFilesQuery(orgId, indexVersion,
		fmt.Sprintf("df.%s AS offset_value", pagination.Sorting)).
		Where(squirrel.Eq{"df.id": pagination.OffsetId})

	query, err = repo.applyContinuousScreeningKeysetPagination(
		ctx, exec, query, offsetQuery, "df", pagination)
	if err != nil {
		return models.ContinuousScreeningClientDataIndexing{}, err
	}

	items, err := SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningClientDataIndexingSummary)
	if err != nil {
		return models.ContinuousScreeningClientDataIndexing{}, err
	}

	return models.ContinuousScreeningClientDataIndexing{
		PendingItems: pendingItems,
		Items: models.Paginated[models.ContinuousScreeningClientDataIndexingSummary]{
			Items: items,
		},
	}, nil
}

// continuousScreeningClientDataFilesQuery scopes the full dataset files an org has generated,
// capped at the version the screening provider has indexed when there is one. Shared by the
// listing and its cursor lookup so both see the same set of files.
func continuousScreeningClientDataFilesQuery(
	orgId uuid.UUID,
	indexVersion *string,
	columns ...string,
) squirrel.SelectBuilder {
	query := NewQueryBuilder().
		Select(columns...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES + " AS df").
		Where(squirrel.Eq{"df.org_id": orgId}).
		Where(squirrel.Eq{"df.file_type": models.ContinuousScreeningDatasetFileTypeFull.String()})

	if indexVersion == nil {
		return query
	}

	return query.Where(squirrel.LtOrEq{"df.version": *indexVersion})
}

func continuousScreeningClientDataIndexingAggregateQuery(
	orgId uuid.UUID,
	indexVersion *string,
) squirrel.SelectBuilder {
	// The dataset file is the entity being listed and paginated; delta tracks are only what we
	// count, so df.id is the row identity and no synthetic id is needed. Files with no delta
	// track are still listed, with a count of zero.
	return continuousScreeningClientDataFilesQuery(orgId, indexVersion,
		"df.id",
		"df.created_at AS job_date",
		"COUNT(dt.id) AS total_items",
		"df.version AS version",
		"df.indexed_at AS indexed_at",
	).
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_DELTA_TRACKS +
			" AS dt ON dt.dataset_file_id = df.id AND dt.org_id = df.org_id").
		GroupBy("df.id")
}

func (repo *MarbleDbRepository) countPendingContinuousScreeningClientDataIndexing(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	indexVersion *string,
) (int, error) {
	query := continuousScreeningClientDataIndexingPendingQuery(orgId, indexVersion)

	sql, args, err := query.ToSql()
	if err != nil {
		return 0, errors.Wrap(err, "error building pending client data indexing count query")
	}

	var count int
	if err := exec.QueryRow(ctx, sql, args...).Scan(&count); err != nil {
		return 0, errors.Wrap(err, "error counting pending client data indexing items")
	}

	return count, nil
}

// Cap pending-item counts so large orgs do not pay for a full table scan.
// Matches the capped COUNT(*) FROM (SELECT 1 … LIMIT N) pattern used elsewhere
// (e.g. inbox case counts).
const continuousScreeningClientDataIndexingPendingCountLimit = 1000

func continuousScreeningClientDataIndexingPendingQuery(
	orgId uuid.UUID,
	indexVersion *string,
) squirrel.SelectBuilder {
	// Inner query stops after N matching rows; outer COUNT(*) therefore returns at most N.
	inner := NewQueryBuilder().
		Select("1").
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DELTA_TRACKS+" AS dt").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES+
			" AS df ON df.id = dt.dataset_file_id AND df.org_id = dt.org_id"+
			" AND df.file_type = ?",
			models.ContinuousScreeningDatasetFileTypeFull.String()).
		Where(squirrel.Eq{"dt.org_id": orgId}).
		Limit(continuousScreeningClientDataIndexingPendingCountLimit)

	if indexVersion == nil {
		// No Motiva index yet: count delta tracks not assigned to a full dataset file.
		inner = inner.Where(squirrel.Eq{"df.id": nil})
	} else {
		// Count rows still unassigned, or assigned to a newer full-dataset version than Motiva.
		inner = inner.Where(squirrel.Or{
			squirrel.Eq{"df.id": nil},
			squirrel.Gt{"df.version": *indexVersion},
		})
	}

	return NewQueryBuilder().
		Select("COUNT(*)").
		FromSelect(inner, "pending")
}

func (repo *MarbleDbRepository) CreateContinuousScreeningDatasetUpdate(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreeningDatasetUpdate,
) (models.ContinuousScreeningDatasetUpdate, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningDatasetUpdate{}, err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_UPDATES).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningDatasetUpdateColumn, ","))).
		Columns(
			"dataset_name",
			"version",
			"delta_file_path",
			"total_items",
		).
		Values(
			input.DatasetName,
			input.Version,
			input.DeltaFilePath,
			input.TotalItems,
		)

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetUpdate)
}

func (repo *MarbleDbRepository) CreateContinuousScreeningUpdateJob(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreeningUpdateJob,
) (models.ContinuousScreeningUpdateJob, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningUpdateJob{}, err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_UPDATE_JOBS).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningUpdateJobColumn, ","))).
		Columns(
			"provider",
			"continuous_screening_dataset_update_id",
			"continuous_screening_config_id",
			"org_id",
			"status",
		).
		Values(
			input.Provider,
			input.DatasetUpdateId,
			input.ConfigId,
			input.OrgId,
			models.ContinuousScreeningUpdateJobStatusPending.String(),
		)

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningUpdateJob)
}

func (repo *MarbleDbRepository) GetEnrichedContinuousScreeningUpdateJob(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
) (models.EnrichedContinuousScreeningUpdateJob, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.EnrichedContinuousScreeningUpdateJob{}, err
	}

	query := NewQueryBuilder().
		Select(fmt.Sprintf("ROW(%s) AS update_job", strings.Join(
			columnsNames("ucs", dbmodels.SelectContinuousScreeningUpdateJobColumn), ","))).
		Column(fmt.Sprintf("ROW(%s) AS config", strings.Join(columnsNames("cs",
			dbmodels.SelectContinuousScreeningConfigColumnList), ","))).
		Column(fmt.Sprintf("ROW(%s) AS dataset_update", strings.Join(columnsNames("ds",
			dbmodels.SelectContinuousScreeningDatasetUpdateColumn), ","))).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_UPDATE_JOBS + " AS ucs").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS +
			" AS cs ON (ucs.continuous_screening_config_id = cs.id)").
		LeftJoin(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_UPDATES +
			" AS ds ON (ucs.continuous_screening_dataset_update_id = ds.id)").
		Where(squirrel.Eq{"ucs.id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptEnrichedContinuousScreeningUpdateJob)
}

func (repo *MarbleDbRepository) UpdateContinuousScreeningUpdateJob(
	ctx context.Context,
	exec Executor,
	updateId uuid.UUID,
	status models.ContinuousScreeningUpdateJobStatus,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	// Job timing columns are derived from the status being written: a job starts when it enters
	// `processing` and ends when it reaches a terminal status. Neither can be inferred from
	// created_at (enqueue time) or updated_at (bumped on every write).
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_UPDATE_JOBS).
		Where(squirrel.Eq{"id": updateId}).
		Set("status", status.String()).
		Set("updated_at", squirrel.Expr("NOW()"))

	switch status {
	case models.ContinuousScreeningUpdateJobStatusProcessing:
		// A re-run (manual single-job replay of a failed job) restarts the timing window: the pair
		// always describes the latest attempt, so clear the previous attempt's end. Otherwise the
		// row would report finished_at < started_at for the whole duration of the re-run.
		query = query.
			Set("started_at", squirrel.Expr("NOW()")).
			Set("finished_at", squirrel.Expr("NULL"))
	case models.ContinuousScreeningUpdateJobStatusCompleted,
		models.ContinuousScreeningUpdateJobStatusFailed,
		models.ContinuousScreeningUpdateJobStatusSkipped:
		// started_at is left alone: a job skipped by the kill switch, or rejected for feature
		// access, reaches a terminal status without ever having started.
		query = query.Set("finished_at", squirrel.Expr("NOW()"))
	}

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetContinuousScreeningJobOffset(
	ctx context.Context,
	exec Executor,
	updateJobId uuid.UUID,
) (*models.ContinuousScreeningJobOffset, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningJobOffsetColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_JOB_OFFSETS).
		Where(squirrel.Eq{"continuous_screening_update_job_id": updateJobId}).
		Limit(1)

	return SqlToOptionalModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningJobOffset)
}

func (repo *MarbleDbRepository) UpsertContinuousScreeningJobOffset(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreeningJobOffset,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_JOB_OFFSETS).
		Columns(
			"continuous_screening_update_job_id",
			"byte_offset",
			"items_processed",
		).
		Values(
			input.UpdateJobId,
			input.ByteOffset,
			input.ItemsProcessed,
		).
		Suffix(
			"ON CONFLICT (continuous_screening_update_job_id) DO UPDATE SET " +
				"byte_offset = EXCLUDED.byte_offset, " +
				"items_processed = EXCLUDED.items_processed, " +
				"updated_at = NOW()",
		)

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) CreateContinuousScreeningJobError(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreeningJobError,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_JOB_ERRORS).
		Columns(
			"continuous_screening_update_job_id",
			"details",
		).
		Values(
			input.UpdateJobId,
			input.Details,
		)

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) CreateContinuousScreeningDeltaTrack(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreeningDeltaTrack,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_DELTA_TRACKS).
		Columns(
			"id",
			"org_id",
			"object_type",
			"object_id",
			"object_internal_id",
			"entity_id",
			"operation",
		).
		Values(
			pure_utils.NewId(),
			input.OrgId,
			input.ObjectType,
			input.ObjectId,
			input.ObjectInternalId,
			input.EntityId,
			input.Operation.String(),
		).
		Suffix("ON CONFLICT DO NOTHING")

	return ExecBuilder(ctx, exec, query)
}

// Returns the most recent delta track for (orgId, objectType, objectId), or nil if none exists.
func (repo *MarbleDbRepository) GetLatestContinuousScreeningDeltaTrack(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	objectType, objectId string,
) (*models.ContinuousScreeningDeltaTrack, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDeltaTrackColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DELTA_TRACKS).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Eq{"object_type": objectType}).
		Where(squirrel.Eq{"object_id": objectId}).
		OrderBy("created_at DESC").
		Limit(1)

	return SqlToOptionalModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningDeltaTrack)
}

// Fetch entity IDs which have been changed and not processed yet.
// Only fetch the last change for each entity ID, and consider previous changes have been processed in the same version.
// CursorEntityId is the entity ID of the last change that has been processed.
func (repo *MarbleDbRepository) ListContinuousScreeningLastChangeByEntityIds(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	limit uint64,
	toDate time.Time,
	cursorEntityId string,
) ([]models.ContinuousScreeningDeltaTrack, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDeltaTrackColumn...).
		Options("DISTINCT ON (entity_id)").
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DELTA_TRACKS).
		Where(squirrel.Eq{"dataset_file_id": nil}).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Lt{"created_at": toDate})

	if cursorEntityId != "" {
		query = query.Where(squirrel.Gt{"entity_id": cursorEntityId})
	}

	query = query.OrderBy("entity_id", "created_at DESC").
		Limit(limit)

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningDeltaTrack)
}

func (repo *MarbleDbRepository) GetContinuousScreeningLatestDatasetFileByOrgId(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	fileType models.ContinuousScreeningDatasetFileType,
) (*models.ContinuousScreeningDatasetFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDatasetFileColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Eq{"file_type": fileType.String()}).
		OrderBy("version DESC").
		Limit(1)

	return SqlToOptionalModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetFile)
}

func (repo *MarbleDbRepository) ListContinuousScreeningLatestFullFiles(
	ctx context.Context,
	exec Executor,
) ([]models.ContinuousScreeningDatasetFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDatasetFileColumn...).
		Options("DISTINCT ON (org_id)").
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Where(squirrel.Eq{"file_type": models.ContinuousScreeningDatasetFileTypeFull.String()}).
		OrderBy("org_id", "version DESC")

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetFile)
}

// List the limit latest delta files by org
func (repo *MarbleDbRepository) ListContinuousScreeningLatestDeltaFiles(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	limit uint64,
) ([]models.ContinuousScreeningDatasetFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDatasetFileColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Eq{"file_type": models.ContinuousScreeningDatasetFileTypeDelta.String()}).
		OrderBy("version DESC").
		Limit(limit)

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetFile)
}

// ListContinuousScreeningNotIndexedFullFiles lists, for all orgs, the full dataset files not yet
// seen in the screening provider index.
func (repo *MarbleDbRepository) ListContinuousScreeningNotIndexedFullFiles(
	ctx context.Context,
	exec Executor,
) ([]models.ContinuousScreeningDatasetFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDatasetFileColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Where(squirrel.Eq{"file_type": models.ContinuousScreeningDatasetFileTypeFull.String()}).
		Where(squirrel.Eq{"indexed_at": nil}).
		OrderBy("org_id", "version")

	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetFile)
}

// MarkContinuousScreeningDatasetFilesIndexed sets indexed_at to now on the given files, keeping
// the first indexing time of a file that was already marked.
func (repo *MarbleDbRepository) MarkContinuousScreeningDatasetFilesIndexed(
	ctx context.Context,
	exec Executor,
	ids []uuid.UUID,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Set("indexed_at", squirrel.Expr("now()")).
		Set("updated_at", squirrel.Expr("now()")).
		Where("id = ANY(?)", ids).
		Where(squirrel.Eq{"indexed_at": nil})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetContinuousScreeningDatasetFileById(
	ctx context.Context,
	exec Executor,
	id uuid.UUID,
) (models.ContinuousScreeningDatasetFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningDatasetFile{}, err
	}

	query := NewQueryBuilder().
		Select(dbmodels.SelectContinuousScreeningDatasetFileColumn...).
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Where(squirrel.Eq{"id": id})

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetFile)
}

func (repo *MarbleDbRepository) CreateContinuousScreeningDatasetFile(
	ctx context.Context,
	exec Executor,
	input models.CreateContinuousScreeningDatasetFile,
) (models.ContinuousScreeningDatasetFile, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.ContinuousScreeningDatasetFile{}, err
	}

	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_CONTINUOUS_SCREENING_DATASET_FILES).
		Suffix(fmt.Sprintf("RETURNING %s", strings.Join(dbmodels.SelectContinuousScreeningDatasetFileColumn, ","))).
		Columns(
			"org_id",
			"file_type",
			"version",
			"file_path",
		).
		Values(
			input.OrgId,
			input.FileType.String(),
			input.Version,
			input.FilePath,
		)

	return SqlToModel(ctx, exec, query, dbmodels.AdaptContinuousScreeningDatasetFile)
}

func (repo *MarbleDbRepository) UpdateDeltaTracksDatasetFileId(
	ctx context.Context,
	exec Executor,
	orgId uuid.UUID,
	datasetFileId uuid.UUID,
	toDate time.Time,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}

	query := NewQueryBuilder().
		Update(dbmodels.TABLE_CONTINUOUS_SCREENING_DELTA_TRACKS).
		Set("dataset_file_id", datasetFileId).
		Set("updated_at", squirrel.Expr("NOW()")).
		Where(squirrel.Eq{"org_id": orgId}).
		Where(squirrel.Eq{"dataset_file_id": nil}).
		Where(squirrel.Lt{"created_at": toDate})

	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) GetEnabledConfigStableIdsByOrg(
	ctx context.Context,
	exec Executor,
	orgIds []string,
) (map[string][]uuid.UUID, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select("org_id", "ARRAY_AGG(stable_id) AS stable_ids").
		From(dbmodels.TABLE_CONTINUOUS_SCREENING_CONFIGS).
		Where(squirrel.Eq{"enabled": true}).
		GroupBy("org_id")

	if len(orgIds) > 0 {
		query = query.Where(squirrel.Eq{"org_id": orgIds})
	}

	type configRow struct {
		OrgId     string
		StableIds []uuid.UUID
	}

	configs, err := SqlToListOfRow(ctx, exec, query, func(row pgx.CollectableRow) (configRow, error) {
		var result configRow
		err := row.Scan(&result.OrgId, &result.StableIds)
		if err != nil {
			return configRow{}, err
		}
		return result, nil
	})
	if err != nil {
		return nil, err
	}

	result := make(map[string][]uuid.UUID, len(orgIds))
	for _, config := range configs {
		result[config.OrgId] = config.StableIds
	}

	// Initialize empty slices for orgs with no enabled configs
	for _, orgId := range orgIds {
		if _, exists := result[orgId]; !exists {
			result[orgId] = []uuid.UUID{}
		}
	}

	return result, nil
}

// Only counts continuous screening which have been triggered by object addition or update
// TODO: TBD should we count the number of screening triggered by dataset update? meaning query to organization dataset
func (repo *MarbleDbRepository) CountCSScreeningsByProvider(
	ctx context.Context,
	exec Executor,
	orgIds []string,
	providers []models.ScreeningProvider,
	from, to time.Time,
) (models.ByOrgByProviderCounter, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}

	query := NewQueryBuilder().
		Select("org_id, provider, count(*) as count").
		From(dbmodels.TABLE_CONTINUOUS_SCREENINGS).
		Where(squirrel.Eq{"org_id": orgIds}).
		// TODO: uncomment or replace by the right field to filter by provider
		// Where(squirrel.Eq{"provider": providers}).
		Where(squirrel.GtOrEq{"created_at": from}).
		Where(squirrel.Lt{"created_at": to}).
		Where(squirrel.Eq{"trigger_type": []string{models.ContinuousScreeningTriggerTypeObjectAdded.String(), models.ContinuousScreeningTriggerTypeObjectUpdated.String()}}).
		Where(squirrel.NotEq{"status": models.ScreeningStatusError.String()}).
		GroupBy("org_id", "provider")

	stringProviders := pure_utils.Map(providers, func(p models.ScreeningProvider) string { return string(p) })

	return countBy2Keys(ctx, exec, query, orgIds, stringProviders)
}
