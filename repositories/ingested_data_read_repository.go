package repositories

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/jackc/pgx/v5"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/pure_utils"
)

var NAVIGATION_FIELD_STATS_CACHE = expirable.NewLRU[string, []models.FieldStatistics](100, nil, time.Hour)

type IngestedDataReadRepository interface {
	QueryIngestedObjectsByIds(context.Context, Executor, models.Table, []string, ...string) ([]models.DataModelObject, error)
	GetDbField(ctx context.Context, exec Executor, readParams models.DbFieldReadParams) (any, error)
	ListAllObjectIdsFromTable(
		ctx context.Context,
		exec Executor,
		tableName string,
		filters ...models.Filter,
	) ([]string, error)
	StreamAllObjectIdsFromTable(
		ctx context.Context,
		exec Executor,
		w io.Writer,
		tableName string,
		filters ...models.Filter,
	) (int64, error)
	QueryIngestedObjectByInternalId(
		ctx context.Context,
		exec Executor,
		table models.Table,
		internalObjectId uuid.UUID,
		metadataFields ...string,
	) (models.DataModelObject, error)
	QueryIngestedObjectByInternalIds(
		ctx context.Context,
		exec Executor,
		table models.Table,
		internalObjectIds []uuid.UUID,
		metadataFields ...string,
	) ([]models.DataModelObject, error)
	QueryIngestedObject(
		ctx context.Context,
		exec Executor,
		table models.Table,
		objectId string,
		metadataFields ...string,
	) ([]models.DataModelObject, error)
	QueryIngestedObjectByUniqueField(
		ctx context.Context,
		exec Executor,
		table models.Table,
		uniqueFieldValue string,
		uniqueFieldName string,
		metadataFields ...string,
	) ([]models.DataModelObject, error)
	QueryIngestedObjectsByUniqueFieldValues(
		ctx context.Context,
		exec Executor,
		table models.Table,
		uniqueFieldName string,
		uniqueFieldValues []string,
		metadataFields ...string,
	) ([]models.DataModelObject, error)
	QueryAggregatedValue(
		ctx context.Context,
		exec Executor,
		tableName string,
		fieldName string,
		fieldType models.DataType,
		aggregator ast.Aggregator,
		filters []models.FilterWithType,
		options map[string]any,
	) (any, error)
	ListIngestedObjects(
		ctx context.Context,
		exec Executor,
		table models.Table,
		params models.ExplorationOptions,
		cursorId *string,
		limit int,
		fieldsToRead ...string,
	) ([]models.DataModelObject, error)
	GatherFieldStatistics(ctx context.Context, exec Executor, table models.Table, orgId uuid.UUID) ([]models.FieldStatistics, error)

	SearchObjects(
		ctx context.Context,
		exec Executor,
		table models.Table,
		field string,
		terms string,
		pageSize uint64,
		offset uint64,
	) ([]models.DataModelObject, error)

	SampleObjectIds(
		ctx context.Context,
		exec Executor,
		recordType string,
		size int,
	) ([]string, error)

	GetObjectsFromInternalId(
		ctx context.Context,
		exec Executor,
		recordType string,
		from uuid.UUID,
		limit int,
	) ([]uuid.UUID, []string, error)

	FindMatchingFieldValues(
		ctx context.Context,
		exec Executor,
		table models.Table,
		probe models.IngestedFieldValuesProbe,
	) (models.IngestedFieldValuesMatch, error)
}

// Return active ingested objects by object ids.
// Use metadataFields to return internal fields in Metadata (e.g. valid_from, id).
func (repo *IngestedDataReadRepositoryImpl) QueryIngestedObjectsByIds(
	ctx context.Context,
	exec Executor,
	table models.Table,
	objectIds []string,
	metadataFields ...string,
) ([]models.DataModelObject, error) {
	return repo.QueryIngestedObjectsByUniqueFieldValues(ctx, exec, table, "object_id", objectIds, metadataFields...)
}

type IngestedDataReadRepositoryImpl struct{}

// "read db field" methods
func (repo *IngestedDataReadRepositoryImpl) GetDbField(ctx context.Context, exec Executor, readParams models.DbFieldReadParams) (any, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	if len(readParams.Path) == 0 {
		return nil, errors.Errorf("path is empty: %w", models.BadParameterError)
	}
	nullFilter, query, err := createQueryDbForField(exec, readParams)
	if err != nil {
		return nil, errors.Errorf("error while building SQL query: %w", err)
	}
	if nullFilter {
		return nil, nil
	}

	sql, args, err := query.ToSql()
	if err != nil {
		return nil, errors.Errorf("error while building SQL query: %w", err)
	}
	row := exec.QueryRow(ctx, sql, args...)

	var output any
	err = row.Scan(&output)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return output, nil
}

func createQueryDbForField(exec Executor, readParams models.DbFieldReadParams) (nullFilter bool, b squirrel.SelectBuilder, err error) {
	triggerTable, ok := readParams.DataModel.Tables[readParams.TriggerTableName]
	if !ok {
		return false, b, errors.Errorf("table %s not found in data model", readParams.TriggerTableName)
	}
	link, ok := triggerTable.LinksToSingle[readParams.Path[0]]
	if !ok {
		return false, b, errors.Errorf("no link with name %s: %w",
			readParams.Path[0], models.NotFoundError)
	}

	// First get the value of the foreign key in the payload, following the path. If it is null, then the query should return a null value.
	parentFieldItf := readParams.ClientObject.Data[link.ChildFieldName]
	if parentFieldItf == nil {
		return true, b, nil
	}
	firstTableLinkValue, ok := parentFieldItf.(string)
	if !ok {
		return false, b, errors.Errorf("%s in payload is not a string", link.ChildFieldName)
	}

	// "first table" is the first table reached starting from the trigger table and following the path
	firstTable, ok := readParams.DataModel.Tables[link.ParentTableName]
	if !ok {
		return false, b, errors.Errorf("no table with name %s: %w",
			link.ParentTableName, models.NotFoundError)
	}

	// We alias all tables in the successive joins as "table_i" where i is the index of the table in the path
	// This is because a given table can appear multiple times in the path, and we need to distinguish between them
	// or the generated SQL is ambiguous.
	// NB "table_0" would be the trigger table, but it's not used in the query
	firstTableName := pgIdentifierWithSchema(exec, firstTable.Name)
	firstTableAlias := "table_1"
	// "last table" is the last table reached starting from the trigger table and following the path, from which the field is selected.
	// Exactly which table this is is detedmined below
	lastTableAlias := fmt.Sprintf("table_%d", len(readParams.Path))

	// setup the end table we read the field from, the beginning table we join from, and relevant filters on the latter
	query := NewQueryBuilder().
		Select(fmt.Sprintf("%s.%s", lastTableAlias, pgx.Identifier.Sanitize([]string{readParams.FieldName}))).
		From(fmt.Sprintf("%s AS %s", firstTableName, firstTableAlias)).
		Where(squirrel.Eq{fmt.Sprintf("%s.%s", firstTableAlias, link.ParentFieldName): firstTableLinkValue}).
		Where(rowIsValid(firstTableAlias))

	b, err = addJoinsOnIntermediateTables(exec, query, readParams, firstTable)
	return false, b, err
}

func addJoinsOnIntermediateTables(
	exec Executor,
	query squirrel.SelectBuilder,
	readParams models.DbFieldReadParams,
	firstTable models.Table,
) (squirrel.SelectBuilder, error) {
	currentTable := firstTable
	// ignore the first element of the path, as it is the starting table of the query
	for i := 1; i < len(readParams.Path); i++ {
		linkName := readParams.Path[i]
		link, ok := currentTable.LinksToSingle[linkName]
		if !ok {
			return squirrel.SelectBuilder{}, errors.Errorf(
				"no link with name %s on table %s: %w", linkName, currentTable.Name, models.NotFoundError,
			)
		}
		nextTable, ok := readParams.DataModel.Tables[link.ParentTableName]
		if !ok {
			return squirrel.SelectBuilder{}, errors.Errorf("no table with name %s: %w",
				link.ParentTableName, models.NotFoundError)
		}

		aliasCurrentTable := fmt.Sprintf("table_%d", i)
		nextTableName := pgIdentifierWithSchema(exec, nextTable.Name)
		aliastNextTable := fmt.Sprintf("table_%d", i+1)

		joinClause := fmt.Sprintf(
			"%s AS %s ON %s.%s = %s.%s",
			nextTableName,
			aliastNextTable,
			aliasCurrentTable,
			link.ChildFieldName,
			aliastNextTable,
			link.ParentFieldName,
		)
		query = query.
			Join(joinClause).
			Where(rowIsValid(aliastNextTable))

		currentTable = nextTable
	}
	return query, nil
}

func rowIsValid(tableName string) squirrel.Eq {
	return squirrel.Eq{fmt.Sprintf("%s.valid_until", tableName): "Infinity"}
}

func (repo *IngestedDataReadRepositoryImpl) ListAllObjectIdsFromTable(
	ctx context.Context,
	exec Executor,
	tableName string,
	filters ...models.Filter,
) ([]string, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	qualifiedTableName := pgIdentifierWithSchema(exec, tableName)
	q := NewQueryBuilder().
		Select("object_id").
		From(qualifiedTableName).
		Where(rowIsValid(qualifiedTableName))
	for _, f := range filters {
		sql, args := f.ToSql()
		q = q.Where(sql, args...)
	}

	sql, args, err := q.ToSql()
	if err != nil {
		return nil, errors.Errorf("error while building SQL query: %w", err)
	}
	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, errors.Errorf("error while querying DB: %w", err)
	}
	defer rows.Close()

	output := make([]string, 0)
	var objectId string
	for rows.Next() {
		err = rows.Scan(&objectId)
		if err != nil {
			return nil, errors.Errorf("error while scanning row: %w", err)
		}

		output = append(output, objectId)
	}

	if err = rows.Err(); err != nil {
		return nil, errors.Errorf("error while iterating over rows: %w", err)
	}

	return output, nil
}

// StreamAllObjectIdsFromTable streams the matching object ids straight from the DB cursor
// into w, one id per line, instead of materializing them all in memory. It returns the
// number of ids written. Used to build the batch-execution manifest.
//
// Each id is written as a Go-quoted string (strconv.Quote) so that an id containing a newline
// or other control character cannot break the one-id-per-line framing the reader relies on.
func (repo *IngestedDataReadRepositoryImpl) StreamAllObjectIdsFromTable(
	ctx context.Context,
	exec Executor,
	w io.Writer,
	tableName string,
	filters ...models.Filter,
) (int64, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return 0, err
	}

	qualifiedTableName := pgIdentifierWithSchema(exec, tableName)
	q := NewQueryBuilder().
		Select("object_id").
		From(qualifiedTableName).
		Where(rowIsValid(qualifiedTableName))
	for _, f := range filters {
		sql, args := f.ToSql()
		q = q.Where(sql, args...)
	}

	sql, args, err := q.ToSql()
	if err != nil {
		return 0, errors.Errorf("error while building SQL query: %w", err)
	}
	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return 0, errors.Errorf("error while querying DB: %w", err)
	}
	defer rows.Close()

	buf := bufio.NewWriter(w)
	var count int64
	var objectId string
	for rows.Next() {
		if err = rows.Scan(&objectId); err != nil {
			return 0, errors.Errorf("error while scanning row: %w", err)
		}
		if _, err = buf.WriteString(strconv.Quote(objectId)); err != nil {
			return 0, errors.Errorf("error while writing object id to manifest: %w", err)
		}
		if err = buf.WriteByte('\n'); err != nil {
			return 0, errors.Errorf("error while writing object id to manifest: %w", err)
		}
		count++
	}

	if err = rows.Err(); err != nil {
		return 0, errors.Errorf("error while iterating over rows: %w", err)
	}

	if err = buf.Flush(); err != nil {
		return 0, errors.Errorf("error while flushing manifest writer: %w", err)
	}

	return count, nil
}

func (repo *IngestedDataReadRepositoryImpl) QueryIngestedObjectByInternalId(
	ctx context.Context,
	exec Executor,
	table models.Table,
	internalObjectId uuid.UUID,
	metadataFields ...string,
) (models.DataModelObject, error) {
	objects, err := repo.QueryIngestedObjectByInternalIds(
		ctx,
		exec,
		table,
		[]uuid.UUID{internalObjectId},
		metadataFields...,
	)
	if err != nil {
		return models.DataModelObject{}, err
	}
	if len(objects) == 0 {
		return models.DataModelObject{}, models.NotFoundError
	}
	return objects[0], nil
}

// Return the ingested object by internal object ids
// Use metadataFields to specify internal fields to return along with the data (Metadata field) (e.g. valid_from, id)
func (repo *IngestedDataReadRepositoryImpl) QueryIngestedObjectByInternalIds(
	ctx context.Context,
	exec Executor,
	table models.Table,
	internalObjectIds []uuid.UUID,
	metadataFields ...string,
) ([]models.DataModelObject, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	columnNames := models.ColumnNames(table)

	// id is mandatory for the query and to identify the object
	if !slices.Contains(metadataFields, "id") {
		metadataFields = append(metadataFields, "id")
	}

	qualifiedTableName := pgIdentifierWithSchema(exec, table.Name)
	objectsAsMap, err := queryWithDynamicColumnList(
		ctx,
		exec,
		qualifiedTableName,
		append(columnNames, metadataFields...),
		true,
		[]models.Filter{{
			LeftSql:    fmt.Sprintf("%s.id", qualifiedTableName),
			Operator:   ast.FUNC_IS_IN_LIST,
			RightValue: internalObjectIds,
		}}...,
	)
	if err != nil {
		return nil, err
	}

	ingestedObjects := make([]models.DataModelObject, len(objectsAsMap))
	for i, object := range objectsAsMap {
		ingestedObject := models.DataModelObject{Data: map[string]any{}, Metadata: map[string]any{}}
		for fieldName, fieldValue := range object {
			if slices.Contains(columnNames, fieldName) {
				ingestedObject.Data[fieldName] = fieldValue
			} else {
				ingestedObject.Metadata[fieldName] = fieldValue
			}
		}
		ingestedObjects[i] = ingestedObject
	}

	return ingestedObjects, nil
}

// Return the ingested object by object id
// Use metadataFields to specify internal fields to return along with the data (Metadata field) (e.g. valid_from, id)
func (repo *IngestedDataReadRepositoryImpl) QueryIngestedObject(
	ctx context.Context,
	exec Executor,
	table models.Table,
	objectId string,
	metadataFields ...string,
) ([]models.DataModelObject, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	columnNames := models.ColumnNames(table)

	qualifiedTableName := pgIdentifierWithSchema(exec, table.Name)
	objectsAsMap, err := queryWithDynamicColumnList(
		ctx,
		exec,
		qualifiedTableName,
		append(columnNames, metadataFields...),
		false,
		[]models.Filter{{
			LeftSql:    fmt.Sprintf("%s.object_id", qualifiedTableName),
			Operator:   ast.FUNC_EQUAL,
			RightValue: objectId,
		}}...,
	)
	if err != nil {
		return nil, err
	}

	ingestedObjects := make([]models.DataModelObject, len(objectsAsMap))
	for i, object := range objectsAsMap {
		ingestedObject := models.DataModelObject{Data: map[string]any{}, Metadata: map[string]any{}}
		for fieldName, fieldValue := range object {
			if slices.Contains(columnNames, fieldName) {
				ingestedObject.Data[fieldName] = fieldValue
			} else {
				ingestedObject.Metadata[fieldName] = fieldValue
			}
		}
		ingestedObjects[i] = ingestedObject
	}

	return ingestedObjects, nil
}

func (repo *IngestedDataReadRepositoryImpl) QueryIngestedObjectByUniqueField(
	ctx context.Context,
	exec Executor,
	table models.Table,
	uniqueFieldValue string,
	uniqueFieldName string,
	metadataFields ...string,
) ([]models.DataModelObject, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	columnNames := models.ColumnNames(table)

	qualifiedTableName := pgIdentifierWithSchema(exec, table.Name)
	objectsAsMap, err := queryWithDynamicColumnList(
		ctx,
		exec,
		qualifiedTableName,
		append(columnNames, metadataFields...),
		false,
		[]models.Filter{{
			LeftSql:    fmt.Sprintf("%s.%s", qualifiedTableName, uniqueFieldName),
			Operator:   ast.FUNC_EQUAL,
			RightValue: uniqueFieldValue,
		}}...,
	)
	if err != nil {
		return nil, err
	}

	ingestedObjects := make([]models.DataModelObject, len(objectsAsMap))
	for i, object := range objectsAsMap {
		ingestedObject := models.DataModelObject{Data: map[string]any{}, Metadata: map[string]any{}}
		for fieldName, fieldValue := range object {
			if slices.Contains(columnNames, fieldName) {
				ingestedObject.Data[fieldName] = fieldValue
			} else {
				ingestedObject.Metadata[fieldName] = fieldValue
			}
		}
		ingestedObjects[i] = ingestedObject
	}

	return ingestedObjects, nil
}

// Same as QueryIngestedObjectByUniqueField, for several values at once: reads in a single query the objects
// matching any of the values, e.g. the parent objects of a whole page of child objects.
func (repo *IngestedDataReadRepositoryImpl) QueryIngestedObjectsByUniqueFieldValues(
	ctx context.Context,
	exec Executor,
	table models.Table,
	uniqueFieldName string,
	uniqueFieldValues []string,
	metadataFields ...string,
) ([]models.DataModelObject, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}
	if len(uniqueFieldValues) == 0 {
		return []models.DataModelObject{}, nil
	}

	columnNames := models.ColumnNames(table)
	if !slices.Contains(columnNames, uniqueFieldName) {
		columnNames = append(columnNames, uniqueFieldName)
	}
	qualifiedTableName := pgIdentifierWithSchema(exec, table.Name)
	objectsAsMap, err := queryWithDynamicColumnList(
		ctx,
		exec,
		qualifiedTableName,
		append(columnNames, metadataFields...),
		false,
		models.Filter{
			LeftSql:    fmt.Sprintf("%s.%s", qualifiedTableName, uniqueFieldName),
			Operator:   ast.FUNC_IS_IN_LIST,
			RightValue: uniqueFieldValues,
		},
	)
	if err != nil {
		return nil, err
	}

	ingestedObjects := make([]models.DataModelObject, len(objectsAsMap))
	for i, object := range objectsAsMap {
		ingestedObject := models.DataModelObject{Data: map[string]any{}, Metadata: map[string]any{}}
		for fieldName, fieldValue := range object {
			if slices.Contains(columnNames, fieldName) {
				ingestedObject.Data[fieldName] = fieldValue
			} else {
				ingestedObject.Metadata[fieldName] = fieldValue
			}
		}
		ingestedObjects[i] = ingestedObject
	}

	return ingestedObjects, nil
}

const fieldValueProbeBatchSize = 1000

// FindMatchingFieldValues returns the subset of probed values that match at least one currently
// valid row of table whose object_id is not in probe.ExcludeObjectIds.
// Each value is looked up via a correlated LATERAL ... LIMIT 1 so high-fanout values stop at the
// first matching index entry rather than scanning all matching rows.
func (repo *IngestedDataReadRepositoryImpl) FindMatchingFieldValues(
	ctx context.Context,
	exec Executor,
	table models.Table,
	probe models.IngestedFieldValuesProbe,
) (models.IngestedFieldValuesMatch, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return models.IngestedFieldValuesMatch{}, err
	}
	qualifiedTable := pgIdentifierWithSchema(exec, table.Name)
	quotedField := pgx.Identifier.Sanitize([]string{probe.FieldName})

	buildSQL := func(pgArrayType string) string {
		excludeClause := ""
		if len(probe.ExcludeObjectIds) > 0 {
			excludeClause = " AND NOT (t.object_id = ANY($2::text[]))"
		}
		return fmt.Sprintf(`
			SELECT v.val
			FROM unnest($1::%s) AS v(val)
			CROSS JOIN LATERAL (
				SELECT 1
				FROM %s AS t
				WHERE t.%s = v.val AND t.valid_until = 'Infinity'%s
				LIMIT 1
			) AS probe`,
			pgArrayType, qualifiedTable, quotedField, excludeClause,
		)
	}

	var out models.IngestedFieldValuesMatch
	var err error
	switch {
	case len(probe.StringValues) > 0:
		out.StringValues, err = findMatchingTypedValues(ctx, exec, buildSQL("text[]"), probe.StringValues, probe.ExcludeObjectIds)
	case len(probe.FloatValues) > 0:
		out.FloatValues, err = findMatchingTypedValues(ctx, exec, buildSQL("double precision[]"), probe.FloatValues, probe.ExcludeObjectIds)
	case len(probe.IntValues) > 0:
		out.IntValues, err = findMatchingTypedValues(ctx, exec, buildSQL("bigint[]"), probe.IntValues, probe.ExcludeObjectIds)
	}
	if err != nil {
		return models.IngestedFieldValuesMatch{}, err
	}
	return out, nil
}

func findMatchingTypedValues[T comparable](
	ctx context.Context,
	exec Executor,
	sql string,
	values []T,
	excludeObjectIds []string,
) (map[T]bool, error) {
	matched := make(map[T]bool)
	for batch := range slices.Chunk(values, fieldValueProbeBatchSize) {
		var rows pgx.Rows
		var err error
		if len(excludeObjectIds) > 0 {
			rows, err = exec.Query(ctx, sql, batch, excludeObjectIds)
		} else {
			rows, err = exec.Query(ctx, sql, batch)
		}
		if err != nil {
			return nil, errors.Wrap(err, "error while probing matching field values")
		}
		for rows.Next() {
			var v T
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return nil, errors.Wrap(err, "error while scanning matched field value")
			}
			matched[v] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, errors.Wrap(err, "error while iterating matched field values")
		}
		rows.Close()
	}
	return matched, nil
}

func queryWithDynamicColumnList(
	ctx context.Context,
	exec Executor,
	qualifiedTableName string,
	columnNames []string,
	ignoreRowIsValid bool,
	filters ...models.Filter,
) ([]map[string]any, error) {
	q := NewQueryBuilder().
		Select(columnNames...).
		From(qualifiedTableName)
	if !ignoreRowIsValid {
		q = q.Where(rowIsValid(qualifiedTableName))
	}
	for _, f := range filters {
		sql, args := f.ToSql()
		q = q.Where(sql, args...)
	}

	sql, args, err := q.ToSql()
	if err != nil {
		return nil, errors.Errorf("error while building SQL query: %w", err)
	}
	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, errors.Errorf("error while querying DB: %w", err)
	}
	defer rows.Close()
	output := make([]map[string]any, 0)
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, errors.Errorf("error while fetching rows: %w", err)
		}

		objectAsMap := make(map[string]any)
		for i, columnName := range columnNames {
			objectAsMap[columnName] = values[i]
		}
		output = append(output, objectAsMap)
	}

	if err := rows.Err(); err != nil {
		return nil, errors.Errorf("error while iterating over rows: %w", err)
	}

	return output, nil
}

func createQueryAggregated(
	exec Executor,
	tableName string,
	fieldName string,
	fieldType models.DataType,
	aggregator ast.Aggregator,
	filters []models.FilterWithType,
	options map[string]any,
) (squirrel.SelectBuilder, error) {
	var selectExpression string
	if aggregator == ast.AGGREGATOR_COUNT_DISTINCT {
		// Instead of doing SELECT COUNT(DISTINCT), we will do a SELECT COUNT(*) FROM (SELECT DISTINCT), which
		// can use a better plan most of the times.
		selectExpression = fmt.Sprintf("distinct %s", fieldName)
	} else if aggregator == ast.AGGREGATOR_COUNT {
		// COUNT(*) is a special case, as it does not take a field name (we do not want to count only non-null
		// values of a field, but all rows in the table that match the filters)
		selectExpression = "COUNT(*)"
	} else if aggregator == ast.AGGREGATOR_STDDEV {
		selectExpression = fmt.Sprintf("stddev(%s)", fieldName)
	} else if aggregator == ast.AGGREGATOR_PERCENTILE {
		pct := 0.5
		if p, ok := options["percentile"].(float64); ok {
			pct = p
		}

		selectExpression = fmt.Sprintf("percentile_disc(%.2f) within group (order by %s)", pct, fieldName)
	} else if aggregator == ast.AGGREGATOR_MEDIAN {
		selectExpression = fmt.Sprintf("percentile_disc(0.5) within group (order by %s)", fieldName)
	} else if fieldType == models.Int {
		// pgx will build a math/big.Int if we sum postgresql "bigint" (int64) values - we'd rather have a float64.
		selectExpression = fmt.Sprintf("%s(%s)::float8", aggregator, fieldName)
	} else {
		selectExpression = fmt.Sprintf("%s(%s)", aggregator, fieldName)
	}

	qualifiedTableName := pgIdentifierWithSchema(exec, tableName)

	query := NewQueryBuilder().
		Select(selectExpression).
		From(qualifiedTableName).
		Where(rowIsValid(qualifiedTableName))

	var err error
	for _, filter := range filters {
		qualifiedFieldName := pgIdentifierWithSchema(exec, tableName, filter.Filter.FieldName)
		query, err = addConditionForOperator(query, qualifiedFieldName, filter.FieldType,
			filter.Filter.Operator, filter.Filter.Value)
		if err != nil {
			return squirrel.SelectBuilder{}, err
		}
	}

	if aggregator == ast.AGGREGATOR_COUNT_DISTINCT {
		return NewQueryBuilder().Select("count(*)").FromSelect(query, "q"), nil
	}

	return query, nil
}

func (repo *IngestedDataReadRepositoryImpl) QueryAggregatedValue(
	ctx context.Context,
	exec Executor,
	tableName string,
	fieldName string,
	fieldType models.DataType,
	aggregator ast.Aggregator,
	filters []models.FilterWithType,
	options map[string]any,
) (any, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	query, err := createQueryAggregated(exec, tableName, fieldName, fieldType, aggregator, filters, options)
	if err != nil {
		return nil, errors.Errorf("error while building SQL query: %w", err)
	}
	sql, args, err := query.ToSql()
	if err != nil {
		return nil, errors.Errorf("error while building SQL query: %w", err)
	}
	var result any
	err = exec.QueryRow(ctx, sql, args...).Scan(&result)
	if err != nil {
		return nil, errors.Errorf("error while querying DB: %w", err)
	}

	return result, nil
}

var comparisonOperators = []ast.FilterOperator{
	ast.FILTER_EQUAL,
	ast.FILTER_NOT_EQUAL,
	ast.FILTER_GREATER,
	ast.FILTER_GREATER_OR_EQUAL,
	ast.FILTER_LESSER,
	ast.FILTER_LESSER_OR_EQUAL,
}

func addConditionForOperator(query squirrel.SelectBuilder, fieldName string, fieldType models.DataType,
	operator ast.FilterOperator, value any,
) (squirrel.SelectBuilder, error) {
	if fieldType == models.Int && slices.Contains(comparisonOperators, operator) {
		// Without the cast, postgres gives the parameter the type of the column (INTEGER) and pgx fails to encode
		// the values that do not fit in it.
		cast := "bigint"
		if f, ok := value.(float64); ok && math.Abs(f) >= 1<<63 {
			// These values do not fit in a bigint either. The cast to float8 is only for them: it prevents postgres
			// from using an index on the column.
			cast = "float8"
		}
		return query.Where(fmt.Sprintf("%s %s ?::%s", fieldName, operator, cast), value), nil
	}

	switch operator {
	case ast.FILTER_EQUAL, ast.FILTER_IS_IN_LIST:
		return query.Where(squirrel.Eq{fieldName: value}), nil
	case ast.FILTER_NOT_EQUAL, ast.FILTER_IS_NOT_IN_LIST:
		return query.Where(squirrel.NotEq{fieldName: value}), nil
	case ast.FILTER_GREATER:
		return query.Where(squirrel.Gt{fieldName: value}), nil
	case ast.FILTER_GREATER_OR_EQUAL:
		return query.Where(squirrel.GtOrEq{fieldName: value}), nil
	case ast.FILTER_LESSER:
		return query.Where(squirrel.Lt{fieldName: value}), nil
	case ast.FILTER_LESSER_OR_EQUAL:
		return query.Where(squirrel.LtOrEq{fieldName: value}), nil
	case ast.FILTER_IS_EMPTY:
		orCondition := squirrel.Or{
			squirrel.Eq{fieldName: nil},
		}
		if fieldType == models.String {
			orCondition = append(orCondition, squirrel.Eq{
				fieldName: "",
			})
		}
		return query.Where(orCondition), nil
	case ast.FILTER_IS_NOT_EMPTY:
		andCondition := squirrel.And{
			squirrel.NotEq{fieldName: nil},
		}
		if fieldType == models.String {
			andCondition = append(
				andCondition,
				squirrel.NotEq{fieldName: ""},
			)
		}
		return query.Where(andCondition), nil
	case ast.FILTER_STARTS_WITH:
		return query.Where(squirrel.Like{fieldName: fmt.Sprintf("%s%%", value)}), nil
	case ast.FILTER_ENDS_WITH:
		return query.Where(squirrel.Like{fieldName: fmt.Sprintf("%%%s", value)}), nil
	case ast.FILTER_FUZZY_MATCH:
		fuzzyFilterOptions, ok := value.(ast.FuzzyMatchOptions)
		if !ok {
			return query, errors.Errorf("invalid value type for FuzzyMatchFilter")
		}
		value, threshold := fuzzyFilterOptions.Value, fuzzyFilterOptions.Threshold
		switch fuzzyFilterOptions.Algorithm {
		case "bag_of_words_similarity_db":
			// Basic word_similarity is not symmetric. Make it symmetric, checking if the shorter string is "mostly" included in the longer one.
			condition := fmt.Sprintf(
				`
			CASE
				WHEN length(%s) < length(?) THEN word_similarity(%s, ?)
				ELSE word_similarity(?, %s)
			END > ?`,
				fieldName, fieldName, fieldName,
			)
			query = query.Where(condition, value, value, value, threshold)
			return query, nil
		case "direct_string_similarity_db":
			// NB: Some tuning parameters are hard-coded in the query string below. This is because the query is hard enough to read as it is.
			// The parameters are:
			// - string length below which levenshtein distance is used instead of trigram similarity (because that breaks down for short strings): 6
			// - string length below which the trigram similarity is boosted by an arbitrary value: 11
			// - amount by which the trigram similarity is boosted: 0.05 times a factor, that is maximal when strings are the shortest (6 chars => 0.25 score bump)
			//   and maximal when strings are just below the boost threshold (10 chars => 0.05 score bump)
			condition := fmt.Sprintf(
				`
			CASE
				WHEN GREATEST(LENGTH(%s), LENGTH(?)) < 6 THEN 1.0 - (levenshtein(%s, ?)::float / GREATEST(LENGTH(%s), LENGTH(?)))
				WHEN GREATEST(LENGTH(%s), LENGTH(?)) < 11 THEN LEAST(1.0, SIMILARITY(%s, ?) + 0.05 * (11 - LEAST(1, LENGTH(%s), LENGTH(?))))
				ELSE SIMILARITY(%s, ?)
			END > ?`,
				fieldName, fieldName, fieldName, fieldName, fieldName, fieldName, fieldName,
			)
			query = query.Where(condition, value, value, value, value, value, value, value, threshold)
			return query, nil
		default:
			return query, errors.Errorf("unknown algorithm %s: %w",
				fuzzyFilterOptions.Algorithm, models.BadParameterError)
		}

	case ast.FILTER_IS_MULTIPLE_OF:
		if value == 0.0 || value == 0 {
			return query.Where(squirrel.Expr("false")), nil
		}

		condition := fmt.Sprintf(`%s::numeric %% ? = 0`, fieldName)

		return query.Where(condition, value), nil

	case ast.FILTER_TIMESTAMP_EXTRACT:
		opts, ok := value.(ast.TimestampExtractOptions)
		if !ok {
			return query, errors.Errorf("invalid value type for FuzzyMatchFilter")
		}

		dbPart := opts.Part

		switch opts.Part {
		case "day_of_month":
			dbPart = "day"
		case "day_of_week":
			dbPart = "isodow"
		}

		condition := pure_utils.Map(opts.Ranges, func(r [2]int) squirrel.Sqlizer {
			return squirrel.Expr(fmt.Sprintf(`extract(%s from %s at time zone ?) between ? and ?`, dbPart, fieldName), opts.Timezone, r[0], r[1])
		})

		return query.Where(squirrel.Or(condition), value), nil

	default:
		return query, errors.Errorf("unknown operator %s: %w", operator, models.BadParameterError)
	}
}

// likeEscaper escapes the LIKE wildcards and the default LIKE escape character (backslash)
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// searchSeparators are ignored by a "contains" filter on IBAN and phone number fields: the frontend displays IBANs in
// groups of 4 ("FR76 3000 6000 ...") and phone numbers in international format ("+33 6 12 34 56 78"), while the stored
// value usually has no separators, and a value copied from the screen must still match. '+' is meaningful in a phone
// number, so it is kept.
const searchSeparators = `[\t\n\v\f\r .()-]`

// createQueryListIngestedObjects builds the page query of ListIngestedObjects. cursorValues is either nil (first page)
// or the (ordering field value, object_id) of the cursor object. params.Filters must have been validated and typed
// by the caller: values are only ever passed as bound parameters.
func createQueryListIngestedObjects(
	exec Executor,
	table models.Table,
	params models.ExplorationOptions,
	columnNames []string,
	cursorValues []any,
	limit int,
) (squirrel.SelectBuilder, error) {
	qualifiedTableName := pgIdentifierWithSchema(exec, table.Name)
	filterFieldName := pgIdentifierWithSchema(exec, table.Name,
		params.FilterFieldName)
	qualifiedOrderingField := pgIdentifierWithSchema(exec, table.Name,
		params.OrderingFieldName)

	var filterFieldValue any
	if params.FilterFieldValue.StringValue != nil {
		filterFieldValue = *params.FilterFieldValue.StringValue
	} else if params.FilterFieldValue.FloatValue != nil {
		filterFieldValue = *params.FilterFieldValue.FloatValue
	} else {
		return squirrel.SelectBuilder{}, errors.New("invalid nil filter field value")
	}

	q := NewQueryBuilder().
		Select(columnNames...).
		From(qualifiedTableName).
		Where(squirrel.Eq{filterFieldName: filterFieldValue}).
		Where(rowIsValid(qualifiedTableName)).
		OrderBy(qualifiedOrderingField+" DESC", "object_id DESC").
		Limit(uint64(limit))
	if cursorValues != nil {
		q = q.Where(fmt.Sprintf("(%s, %s) < (?, ?)", qualifiedOrderingField, "object_id"), cursorValues...)
	}

	for _, f := range params.Filters {
		field, ok := table.Fields[f.FieldName]
		if !ok {
			return squirrel.SelectBuilder{}, errors.Newf("unknown filter field %s in ListIngestedObjects", f.FieldName)
		}
		if len(f.Values) == 0 {
			return squirrel.SelectBuilder{}, errors.Newf(
				"no value for filter on field %s in ListIngestedObjects", f.FieldName)
		}
		qualifiedFieldName := pgIdentifierWithSchema(exec, table.Name, f.FieldName)

		var err error
		switch f.Operator {
		case models.ExplorationFilterContains:
			value, ok := f.Values[0].(string)
			if !ok {
				return squirrel.SelectBuilder{}, errors.Newf(
					"invalid value for contains filter on field %s in ListIngestedObjects", f.FieldName)
			}
			pattern := "%" + likeEscaper.Replace(value) + "%"
			switch {
			case field.DataType == models.IpAddress:
				// The text of an inet includes its netmask ("10.0.0.1/32"): only search in the address
				q = q.Where(squirrel.ILike{fmt.Sprintf("host(%s)", qualifiedFieldName): pattern})
			case field.SemanticType == models.FieldSemanticTypeIban || field.SemanticType == models.FieldSemanticTypePhoneNumber:
				// Postgres strips both sides, so they lose exactly the same characters (the LIKE wildcards and escapes
				// are not separators). A value made only of separators matches every non null value: the frontend
				// sends the filter as it is typed, and a value started with "(" must not fail the request.
				q = q.Where(fmt.Sprintf("regexp_replace(%[1]s, '%[2]s', '', 'g') ILIKE regexp_replace(?::text, '%[2]s', '', 'g')",
					qualifiedFieldName, searchSeparators), pattern)
			default:
				q = q.Where(squirrel.ILike{qualifiedFieldName: pattern})
			}
		case models.ExplorationFilterIn:
			q, err = addConditionForOperator(q, qualifiedFieldName, field.DataType, ast.FILTER_IS_IN_LIST, f.Values)
		case models.ExplorationFilterGreaterOrEqual:
			q, err = addConditionForOperator(q, qualifiedFieldName, field.DataType, ast.FILTER_GREATER_OR_EQUAL, f.Values[0])
		case models.ExplorationFilterLesserOrEqual:
			q, err = addConditionForOperator(q, qualifiedFieldName, field.DataType, ast.FILTER_LESSER_OR_EQUAL, f.Values[0])
		case models.ExplorationFilterLesser:
			q, err = addConditionForOperator(q, qualifiedFieldName, field.DataType, ast.FILTER_LESSER, f.Values[0])
		default:
			err = errors.Newf("unknown filter operator %s in ListIngestedObjects", f.Operator)
		}
		if err != nil {
			return squirrel.SelectBuilder{}, err
		}
	}

	return q, nil
}

func (repo *IngestedDataReadRepositoryImpl) ListIngestedObjects(
	ctx context.Context,
	exec Executor,
	table models.Table,
	params models.ExplorationOptions,
	cursorId *string,
	limit int,
	fieldsToRead ...string,
) ([]models.DataModelObject, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	tableColumnNames := models.ColumnNames(table)
	columnNames := make([]string, 0, len(tableColumnNames))
	if fieldsToRead != nil {
		columnNames = append(columnNames, fieldsToRead...)
		// object_id is always read, even if not explicitly requested, because it is needed in the reader usecase to build the model and the cursor
		if !slices.Contains(tableColumnNames, "object_id") {
			columnNames = append(columnNames, "object_id")
		}
	} else {
		columnNames = tableColumnNames
	}
	columnNames = append(columnNames, "valid_from")

	var cursorValues []any
	if cursorId != nil {
		cursorObjects, err := repo.QueryIngestedObject(ctx, exec, table, *cursorId)
		if err != nil {
			return nil, errors.Wrap(err, "error while querying DB for cursor in ListIngestedObjects")
		}
		if len(cursorObjects) == 0 {
			return nil, errors.Wrap(models.NotFoundError, "cursor not found")
		}
		cursorObject := cursorObjects[0]
		orderFieldVal, ok := cursorObject.Data[params.OrderingFieldName]
		if !ok {
			return nil, errors.Newf("field %s not found in cursor object",
				params.OrderingFieldName)
		}
		cursorObjectId, ok := cursorObject.Data["object_id"]
		if !ok {
			return nil, errors.Newf("field %s not found in cursor object", "object_id")
		}
		cursorValues = []any{orderFieldVal, cursorObjectId}
	}

	q, err := createQueryListIngestedObjects(exec, table, params, columnNames, cursorValues, limit)
	if err != nil {
		return nil, err
	}

	sql, args, err := q.ToSql()
	if err != nil {
		return nil, errors.Wrap(err, "error while building SQL query in ListIngestedObjects")
	}

	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, errors.Wrap(err, "error while querying DB in ListIngestedObjects")
	}

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (models.DataModelObject, error) {
		values, err := row.Values()
		if err != nil {
			return models.DataModelObject{}, errors.Wrap(err,
				"error while fetching rows in ListIngestedObjects")
		}

		ingestedObject := models.DataModelObject{Data: map[string]any{}, Metadata: map[string]any{}}
		for i, columnName := range columnNames {
			if slices.Contains(tableColumnNames, columnName) {
				ingestedObject.Data[columnName] = values[i]
			} else {
				ingestedObject.Metadata[columnName] = values[i]
			}
		}

		return ingestedObject, nil
	})
}

func (repo *IngestedDataReadRepositoryImpl) GatherFieldStatistics(ctx context.Context,
	exec Executor, table models.Table, orgId uuid.UUID,
) ([]models.FieldStatistics, error) {
	fieldStatsCacheKey := fmt.Sprintf("%s-%s", orgId, table.Name)
	if cache, ok := NAVIGATION_FIELD_STATS_CACHE.Get(fieldStatsCacheKey); ok {
		return cache, nil
	}

	fieldStatsMap := pure_utils.MapKeyValue(table.Fields, func(f string, v models.Field) (string, *models.FieldStatistics) {
		return f, &models.FieldStatistics{
			FieldName: f,
			Type:      v.DataType,
		}
	})

	q := NewQueryBuilder().
		Select("attname", "most_common_vals", "histogram_bounds").
		From("pg_stats").
		Where(squirrel.And{
			squirrel.Eq{
				"schemaname": exec.DatabaseSchema().Schema,
				"tablename":  table.Name,
			},
			squirrel.NotEq{
				"attname": []string{"id", "valid_from", "valid_until"},
			},
		})

	err := ForEachRow(ctx, exec, q, func(row pgx.CollectableRow) error {
		var (
			colname      string
			commonValues []string
			histogram    []string
		)

		if err := row.Scan(&colname, &commonValues, &histogram); err != nil {
			return err
		}

		// Use most_common_vals if we don't have a histogram, which can happen on low-cardinality datasets
		values := histogram
		if histogram == nil {
			values = commonValues
		}

		if _, ok := fieldStatsMap[colname]; ok {
			fieldStatsMap[colname].Histogram = values
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	fieldStats := pure_utils.Map(slices.Collect(maps.Values(fieldStatsMap)), func(
		f *models.FieldStatistics,
	) models.FieldStatistics {
		// SAFETY: those are statically assign above, and cannot be nil
		return *f
	})

	for idx, fs := range fieldStats {
		switch fs.Type {
		case models.String, models.Int, models.Float:
			maxLength := 0
			isUuid := false

			for _, value := range fs.Histogram {
				length := len(value)
				maxLength = max(maxLength, length)

				switch length {
				case 0:
					// Do not try to determine format if empty

				case 36:
					if fs.Type == models.String && !isUuid {
						if _, err := uuid.Parse(value); err == nil {
							isUuid = true
						}
					}
				}
			}

			fieldStats[idx].MaxLength = maxLength

			if isUuid {
				fieldStats[idx].Format = models.FieldStatisticTypeUuid
			}
		}
	}

	NAVIGATION_FIELD_STATS_CACHE.Add(fieldStatsCacheKey, fieldStats)
	return fieldStats, nil
}

// Filters on "field_name" %> 'search term', which is equivalent to word_similarity('search term', "field_name") > threshold
// which means "look for rows where the search termis 'included' in the field".
// The <->> operator in the ordering orders by (ascending) distance using the same metric as in the filter.
func (repo *IngestedDataReadRepositoryImpl) SearchObjects(
	ctx context.Context,
	exec Executor,
	table models.Table,
	field string,
	terms string,
	pageSize uint64,
	offset uint64,
) ([]models.DataModelObject, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	tableName := pgIdentifierWithSchema(exec, table.Name)
	columnNames := models.ColumnNames(table)

	query := NewQueryBuilder().
		Select(columnNames...).
		From(tableName).
		Where(squirrel.And{
			squirrel.Eq{"valid_until": "infinity"},
			squirrel.Or{
				squirrel.Eq{"object_id": terms},
				squirrel.Expr(fmt.Sprintf("%s %%> ?", field), terms),
				// AKA "field" %> 'name input'
				// which is equivalent to 'name input' <% "field"
			},
		}).
		OrderByClause(squirrel.Expr(fmt.Sprintf("object_id = ? desc, %s <->> ? asc", field), terms, terms)).
		Limit(pageSize).
		Offset(offset)

	sql, args, err := query.ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ingestedObjects := make([]models.DataModelObject, 0)

	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, errors.Errorf("error while fetching rows: %w", err)
		}

		object := make(map[string]any)
		for i, columnName := range columnNames {
			object[columnName] = values[i]
		}

		ingestedObject := models.DataModelObject{Data: object, Metadata: map[string]any{}}
		ingestedObjects = append(ingestedObjects, ingestedObject)
	}

	if err := rows.Err(); err != nil {
		return nil, errors.Errorf("error while iterating over rows: %w", err)
	}

	return ingestedObjects, nil
}

func (repo *IngestedDataReadRepositoryImpl) SampleObjectIds(
	ctx context.Context,
	exec Executor,
	recordType string,
	size int,
) ([]string, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, err
	}

	tableName := pgIdentifierWithSchema(exec, recordType)

	query := NewQueryBuilder().
		Select("object_id").
		From(tableName).
		Where("valid_until = 'infinity'").
		OrderBy("random()").
		Limit(uint64(size))

	sql, args, err := query.ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	recordIds := make([]string, 0, size)

	var tmp string

	for rows.Next() {
		if err := rows.Scan(&tmp); err != nil {
			return nil, err
		}

		recordIds = append(recordIds, tmp)
	}

	if err := rows.Err(); err != nil {
		return nil, errors.Errorf("error while iterating over rows: %w", err)
	}

	return recordIds, nil
}

func (repo *IngestedDataReadRepositoryImpl) GetObjectsFromInternalId(
	ctx context.Context,
	exec Executor,
	recordType string,
	from uuid.UUID,
	limit int,
) ([]uuid.UUID, []string, error) {
	if err := validateClientDbExecutor(exec); err != nil {
		return nil, nil, err
	}

	tableName := pgIdentifierWithSchema(exec, recordType)

	query := NewQueryBuilder().
		Select("id", "object_id").
		From(tableName).
		Where("valid_until = 'infinity'").
		Where("id > ?", from).
		OrderBy("id asc").
		Limit(uint64(limit))

	sql, args, err := query.ToSql()
	if err != nil {
		return nil, nil, err
	}

	rows, err := exec.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	ids := make([]uuid.UUID, 0, limit)
	recordIds := make([]string, 0, limit)

	var (
		tmpId       uuid.UUID
		tmpObjectId string
	)

	for rows.Next() {
		if err := rows.Scan(&tmpId, &tmpObjectId); err != nil {
			return nil, nil, err
		}

		ids = append(ids, tmpId)
		recordIds = append(recordIds, tmpObjectId)
	}

	if err := rows.Err(); err != nil {
		return nil, nil, errors.Errorf("error while iterating over rows: %w", err)
	}

	return ids, recordIds, nil
}
