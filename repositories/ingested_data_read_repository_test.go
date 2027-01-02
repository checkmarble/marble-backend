package repositories

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/checkmarble/marble-backend/utils"
)

type TransactionTest struct{}

func (tx TransactionTest) DatabaseSchema() models.DatabaseSchema {
	return models.DatabaseSchema{
		SchemaType: models.DATABASE_SCHEMA_TYPE_CLIENT,
		Schema:     "test_schema",
	}
}

func (tx TransactionTest) QueryRow(ctx context.Context, query string, args ...interface{}) pgx.Row {
	return nil
}

func (tx TransactionTest) Query(ctx context.Context, query string, args ...interface{}) (pgx.Rows, error) {
	return nil, nil
}

func (tx TransactionTest) Exec(ctx context.Context, query string, args ...interface{}) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (tx TransactionTest) Begin(ctx context.Context) (Transaction, error) {
	return PgTx{}, nil
}

func (tx TransactionTest) Cache(ctx context.Context) *RedisExecutor {
	return nil
}

func TestIngestedDataGetDbFieldWithoutJoin(t *testing.T) {
	path := []string{utils.DummyTableNameSecond}

	nullFilter, query, err := createQueryDbForField(TransactionTest{}, models.DbFieldReadParams{
		TriggerTableName: utils.DummyTableNameFirst,
		Path:             path,
		FieldName:        utils.DummyFieldNameForInt,
		DataModel:        utils.GetDummyDataModel(),
		ClientObject: models.ClientObject{
			TableName: utils.DummyTableNameFirst,
			Data:      map[string]any{utils.DummyFieldNameId: utils.DummyFieldNameId},
		},
	})
	assert.False(t, nullFilter)
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 2) {
		assert.Equal(t, args[0], utils.DummyFieldNameId)
		assert.Equal(t, args[1], "Infinity")
	}
	expected := `
	SELECT table_1."int_var"
	FROM "test_schema"."second" AS table_1
	WHERE table_1.id = $1
	AND table_1.valid_until = $2
	`
	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataGetDbFieldWithJoin(t *testing.T) {
	path := []string{
		utils.DummyTableNameSecond,
		utils.DummyTableNameThird,
	}

	nullFilter, query, err := createQueryDbForField(TransactionTest{}, models.DbFieldReadParams{
		TriggerTableName: utils.DummyTableNameFirst,
		Path:             path,
		FieldName:        utils.DummyFieldNameForInt,
		DataModel:        utils.GetDummyDataModel(),
		ClientObject: models.ClientObject{
			TableName: utils.DummyTableNameFirst,
			Data:      map[string]any{utils.DummyFieldNameId: utils.DummyFieldNameId},
		},
	})
	assert.False(t, nullFilter)
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 3) {
		assert.Equal(t, args[0], utils.DummyFieldNameId)
		assert.Equal(t, args[1], "Infinity")
		assert.Equal(t, args[2], "Infinity")
	}
	expected := `
	SELECT table_2."int_var"
	FROM "test_schema"."second" AS table_1
	JOIN "test_schema"."third" AS table_2 ON table_1.id = table_2.id
	WHERE table_1.id = $1
	AND table_1.valid_until = $2
	AND table_2.valid_until = $3
	`
	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataQueryAggregatedValueWithoutFilter(t *testing.T) {
	query, err := createQueryAggregated(
		TransactionTest{},
		utils.DummyTableNameFirst,
		utils.DummyFieldNameForInt,
		models.Int,
		ast.AGGREGATOR_AVG,
		[]models.FilterWithType{},
		map[string]any{},
	)
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 1) {
		assert.Equal(t, args[0], "Infinity")
	}
	expected := `
	SELECT AVG(int_var)::float8
	FROM "test_schema"."first"
	WHERE "test_schema"."first".valid_until = $1
	`
	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataQueryCountWithoutFilter(t *testing.T) {
	query, err := createQueryAggregated(
		TransactionTest{},
		utils.DummyTableNameFirst,
		utils.DummyFieldNameForInt,
		models.Int,
		ast.AGGREGATOR_COUNT,
		[]models.FilterWithType{},
		map[string]any{})
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 1) {
		assert.Equal(t, args[0], "Infinity")
	}
	expected := `
	SELECT COUNT(*)
	FROM "test_schema"."first"
	WHERE "test_schema"."first".valid_until = $1
	`
	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataQueryAggregatedValueWithSimpleFilter(t *testing.T) {
	filters := []models.FilterWithType{
		{
			Filter: ast.Filter{
				TableName: utils.DummyTableNameFirst,
				FieldName: utils.DummyFieldNameForInt,
				Operator:  ast.FILTER_EQUAL,
				Value:     1,
			},
			FieldType: models.Int,
		},
		{
			Filter: ast.Filter{
				TableName: utils.DummyTableNameFirst,
				FieldName: utils.DummyFieldNameForBool,
				Operator:  ast.FILTER_NOT_EQUAL,
				Value:     true,
			},
			FieldType: models.Bool,
		},
	}

	query, err := createQueryAggregated(
		TransactionTest{},
		utils.DummyTableNameFirst,
		utils.DummyFieldNameForInt,
		models.Int,
		ast.AGGREGATOR_AVG,
		filters,
		map[string]any{})
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 3) {
		assert.Equal(t, args[0], "Infinity")
		assert.Equal(t, args[1], 1)
		assert.Equal(t, args[2], true)
	}
	expected := `
	SELECT AVG(int_var)::float8
	FROM "test_schema"."first"
	WHERE "test_schema"."first".valid_until = $1
	AND "test_schema"."first"."int_var" = $2::bigint
	AND "test_schema"."first"."bool_var" <> $3
	`
	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataQueryAggregatedValueWithFuzzyMatchFilter_1(t *testing.T) {
	threshold := 0.5
	stringValue := "test"
	filters := []models.FilterWithType{
		{
			Filter: ast.Filter{
				TableName: "tableName",
				FieldName: "stringFieldName",
				Operator:  ast.FILTER_FUZZY_MATCH,
				Value: ast.FuzzyMatchOptions{
					Algorithm: "bag_of_words_similarity_db",
					Threshold: threshold,
					Value:     stringValue,
				},
			},
			FieldType: models.String,
		},
	}

	query, err := createQueryAggregated(
		TransactionTest{},
		"tableName",
		"stringFieldName",
		models.Int,
		ast.AGGREGATOR_COUNT,
		filters,
		map[string]any{})
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 5) {
		assert.Equal(t, args[0], "Infinity")
		assert.Equal(t, args[1], stringValue)
		assert.Equal(t, args[2], stringValue)
		assert.Equal(t, args[3], stringValue)
		assert.Equal(t, args[4], threshold)
	}

	expected := `
SELECT COUNT(*)
FROM "test_schema"."tableName"
WHERE "test_schema"."tableName".valid_until = $1
AND CASE
	WHEN length("test_schema"."tableName"."stringFieldName") < length($2) THEN word_similarity("test_schema"."tableName"."stringFieldName", $3)
	ELSE word_similarity($4, "test_schema"."tableName"."stringFieldName")
	END > $5
`

	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataQueryAggregatedValueWithFuzzyMatchFilter_2(t *testing.T) {
	threshold := 0.5
	stringValue := "test"
	filters := []models.FilterWithType{
		{
			Filter: ast.Filter{
				TableName: "tableName",
				FieldName: "stringFieldName",
				Operator:  ast.FILTER_FUZZY_MATCH,
				Value: ast.FuzzyMatchOptions{
					Algorithm: "direct_string_similarity_db",
					Threshold: threshold,
					Value:     stringValue,
				},
			},
			FieldType: models.String,
		},
	}

	query, err := createQueryAggregated(
		TransactionTest{},
		"tableName",
		"stringFieldName",
		models.Int,
		ast.AGGREGATOR_COUNT,
		filters,
		map[string]any{})
	assert.Empty(t, err)
	sql, args, err := query.ToSql()
	assert.Empty(t, err)
	if assert.Len(t, args, 9) {
		assert.Equal(t, args[0], "Infinity")
		assert.Equal(t, args[1], stringValue)
		assert.Equal(t, args[2], stringValue)
		assert.Equal(t, args[3], stringValue)
		assert.Equal(t, args[4], stringValue)
		assert.Equal(t, args[5], stringValue)
		assert.Equal(t, args[6], stringValue)
		assert.Equal(t, args[7], stringValue)
		assert.Equal(t, args[8], threshold)
	}

	expected := `
SELECT COUNT(*)
FROM "test_schema"."tableName"
WHERE "test_schema"."tableName".valid_until = $1
AND CASE
	WHEN GREATEST(LENGTH("test_schema"."tableName"."stringFieldName"), LENGTH($2)) < 6
		THEN 1.0 - (levenshtein("test_schema"."tableName"."stringFieldName", $3)::float / GREATEST(LENGTH("test_schema"."tableName"."stringFieldName"), LENGTH($4)))
	WHEN GREATEST(LENGTH("test_schema"."tableName"."stringFieldName"), LENGTH($5)) < 11
		THEN LEAST(1.0, SIMILARITY("test_schema"."tableName"."stringFieldName", $6)
			+ 0.05 * (11 - LEAST(1, LENGTH("test_schema"."tableName"."stringFieldName"), LENGTH($7))))
	ELSE SIMILARITY("test_schema"."tableName"."stringFieldName", $8)
	END > $9
`

	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestIngestedDataQueryAggregatedValueWithIntOutOfInt4Range(t *testing.T) {
	value := int64(math.MaxInt32) + 1

	for _, operator := range []ast.FilterOperator{
		ast.FILTER_EQUAL,
		ast.FILTER_NOT_EQUAL,
		ast.FILTER_GREATER,
		ast.FILTER_GREATER_OR_EQUAL,
		ast.FILTER_LESSER,
		ast.FILTER_LESSER_OR_EQUAL,
	} {
		t.Run(string(operator), func(t *testing.T) {
			query, err := createQueryAggregated(
				TransactionTest{},
				utils.DummyTableNameFirst,
				utils.DummyFieldNameForInt,
				models.Int,
				ast.AGGREGATOR_COUNT,
				[]models.FilterWithType{{
					Filter: ast.Filter{
						TableName: utils.DummyTableNameFirst,
						FieldName: utils.DummyFieldNameForInt,
						Operator:  operator,
						Value:     value,
					},
					FieldType: models.Int,
				}},
				map[string]any{},
			)
			assert.NoError(t, err)

			sql, args, err := query.ToSql()
			assert.NoError(t, err)
			assert.Equal(t, []any{"Infinity", value}, args)
			expected := fmt.Sprintf(`
				SELECT COUNT(*)
				FROM "test_schema"."first"
				WHERE "test_schema"."first".valid_until = $1
				AND "test_schema"."first"."int_var" %s $2::bigint
			`, operator)
			assert.Equal(t, stripQuery(expected), stripQuery(sql))
		})
	}
}

func TestIngestedDataQueryAggregatedValueWithFloatOnIntField(t *testing.T) {
	tests := []struct {
		name  string
		value float64
		cast  string
	}{
		{"in the int4 range", 1000, "bigint"},
		{"largest value below 2^63", math.Nextafter(1<<63, 0), "bigint"},
		{"2^63", 1 << 63, "float8"},
		{"above 2^63", 1e20, "float8"},
		{"below -2^63", -1e20, "float8"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := addConditionForOperator(NewQueryBuilder().Select("*").From("t"),
				"amount", models.Int, ast.FILTER_GREATER_OR_EQUAL, tt.value)
			assert.NoError(t, err)

			sql, args, err := query.ToSql()
			assert.NoError(t, err)
			assert.Equal(t, []any{tt.value}, args)
			assert.Equal(t, "SELECT * FROM t WHERE amount >= $1::"+tt.cast, sql)
		})
	}
}

func TestIngestedDataQueryAggregatedValueWithIsMultipleOfFilter(t *testing.T) {
	tests := []struct {
		name         string
		value        any
		expectedSQL  string
		expectedArgs []any
	}{
		{
			name:  "non-zero divisor",
			value: 10,
			expectedSQL: `
				SELECT COUNT(*)
				FROM "test_schema"."first"
				WHERE "test_schema"."first".valid_until = $1
				AND "test_schema"."first"."int_var"::numeric % $2 = 0
			`,
			expectedArgs: []any{"Infinity", 10},
		},
		{
			name:  "zero integer divisor",
			value: 0,
			expectedSQL: `
				SELECT COUNT(*)
				FROM "test_schema"."first"
				WHERE "test_schema"."first".valid_until = $1
				AND false
			`,
			expectedArgs: []any{"Infinity"},
		},
		{
			name:  "zero floating-point divisor",
			value: 0.0,
			expectedSQL: `
				SELECT COUNT(*)
				FROM "test_schema"."first"
				WHERE "test_schema"."first".valid_until = $1
				AND false
			`,
			expectedArgs: []any{"Infinity"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := createQueryAggregated(
				TransactionTest{},
				utils.DummyTableNameFirst,
				utils.DummyFieldNameForInt,
				models.Int,
				ast.AGGREGATOR_COUNT,
				[]models.FilterWithType{{
					Filter: ast.Filter{
						TableName: utils.DummyTableNameFirst,
						FieldName: utils.DummyFieldNameForInt,
						Operator:  ast.FILTER_IS_MULTIPLE_OF,
						Value:     tt.value,
					},
					FieldType: models.Int,
				}},
				map[string]any{},
			)
			assert.NoError(t, err)

			sql, args, err := query.ToSql()
			assert.NoError(t, err)
			assert.Equal(t, tt.expectedArgs, args)
			assert.Equal(t, stripQuery(tt.expectedSQL), stripQuery(sql))
		})
	}
}

func TestIngestedDataQueryAggregatedValueWithTimestampExtractFilter(t *testing.T) {
	tests := []struct {
		name         string
		options      ast.TimestampExtractOptions
		expectedSQL  string
		expectedArgs []any
	}{
		{
			name: "day of month",
			options: ast.TimestampExtractOptions{
				Part:     "day_of_month",
				Ranges:   [][2]int{{1, 10}},
				Timezone: "Europe/Paris",
			},
			expectedSQL: `
				SELECT COUNT(*)
				FROM "test_schema"."first"
				WHERE "test_schema"."first".valid_until = $1
				AND (extract(day from "test_schema"."first"."time_var" at time zone $2) between $3 and $4)
			`,
			expectedArgs: []any{"Infinity", "Europe/Paris", 1, 10},
		},
		{
			name: "day of week with multiple ranges",
			options: ast.TimestampExtractOptions{
				Part:     "day_of_week",
				Ranges:   [][2]int{{1, 2}, {6, 7}},
				Timezone: "Europe/Paris",
			},
			expectedSQL: `
				SELECT COUNT(*)
				FROM "test_schema"."first"
				WHERE "test_schema"."first".valid_until = $1
				AND (extract(isodow from "test_schema"."first"."time_var" at time zone $2) between $3 and $4
					OR extract(isodow from "test_schema"."first"."time_var" at time zone $5) between $6 and $7)
			`,
			expectedArgs: []any{"Infinity", "Europe/Paris", 1, 2, "Europe/Paris", 6, 7},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := createQueryAggregated(
				TransactionTest{},
				utils.DummyTableNameFirst,
				utils.DummyFieldNameForInt,
				models.Int,
				ast.AGGREGATOR_COUNT,
				[]models.FilterWithType{{
					Filter: ast.Filter{
						TableName: utils.DummyTableNameFirst,
						FieldName: utils.DummyFieldNameForTimestamp,
						Operator:  ast.FILTER_TIMESTAMP_EXTRACT,
						Value:     tt.options,
					},
					FieldType: models.Timestamp,
				}},
				map[string]any{},
			)
			assert.NoError(t, err)

			sql, args, err := query.ToSql()
			assert.NoError(t, err)
			assert.Equal(t, tt.expectedArgs, args)
			assert.Equal(t, stripQuery(tt.expectedSQL), stripQuery(sql))
		})
	}
}

var normalizeWhitespaceRe = regexp.MustCompile(`\s+`)

func stripQuery(q string) (s string) {
	return strings.TrimSpace(normalizeWhitespaceRe.ReplaceAllString(q, " "))
}

func listIngestedObjectsTestTable() models.Table {
	return models.Table{
		Name: "transactions",
		Fields: map[string]models.Field{
			"object_id":  {Name: "object_id", DataType: models.String},
			"account_id": {Name: "account_id", DataType: models.String},
			"created_at": {Name: "created_at", DataType: models.Timestamp},
			"status":     {Name: "status", DataType: models.String},
			"label":      {Name: "label", DataType: models.String},
			"ip":         {Name: "ip", DataType: models.IpAddress},
			"amount":     {Name: "amount", DataType: models.Float},
			"count":      {Name: "count", DataType: models.Int},
			"is_fraud":   {Name: "is_fraud", DataType: models.Bool},
			"iban":       {Name: "iban", DataType: models.String, SemanticType: models.FieldSemanticTypeIban},
			"phone":      {Name: "phone", DataType: models.String, SemanticType: models.FieldSemanticTypePhoneNumber},
			"email":      {Name: "email", DataType: models.String, SemanticType: models.FieldSemanticTypeEmail},
		},
	}
}

func listIngestedObjectsTestParams(filters ...models.ExplorationFilter) models.ExplorationOptions {
	return models.ExplorationOptions{
		SourceTableName:   "accounts",
		FilterFieldName:   "account_id",
		FilterFieldValue:  models.NewStringOrNumberFromString("acc_1"),
		OrderingFieldName: "created_at",
		Filters:           filters,
	}
}

// Pins the query generated when no filters are passed (with a cursor): must not change with the addition of filters
func TestListIngestedObjectsQueryWithoutFilters(t *testing.T) {
	cursorTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	query, err := createQueryListIngestedObjects(TransactionTest{}, listIngestedObjectsTestTable(),
		listIngestedObjectsTestParams(), []string{"object_id", "valid_from"}, []any{cursorTime, "obj_1"}, 11)
	assert.NoError(t, err)
	sql, args, err := query.ToSql()
	assert.NoError(t, err)
	assert.Equal(t, []any{"acc_1", "Infinity", cursorTime, "obj_1"}, args)
	expected := `
	SELECT object_id, valid_from
	FROM "test_schema"."transactions"
	WHERE "test_schema"."transactions"."account_id" = $1
	AND "test_schema"."transactions".valid_until = $2
	AND ("test_schema"."transactions"."created_at", object_id) < ($3, $4)
	ORDER BY "test_schema"."transactions"."created_at" DESC, object_id DESC
	LIMIT 11
	`
	assert.Equal(t, stripQuery(expected), stripQuery(sql))
}

func TestListIngestedObjectsQueryWithFilters(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		filter   models.ExplorationFilter
		expected string
		args     []any
	}{
		{
			name: "in on strings",
			filter: models.ExplorationFilter{
				FieldName: "status",
				Operator:  models.ExplorationFilterIn, Values: []any{"VALIDATED", "PENDING"},
			},
			expected: `"test_schema"."transactions"."status" IN ($3,$4)`,
			args:     []any{"VALIDATED", "PENDING"},
		},
		{
			name: "in on ints",
			filter: models.ExplorationFilter{
				FieldName: "count",
				Operator:  models.ExplorationFilterIn, Values: []any{int64(1)},
			},
			expected: `"test_schema"."transactions"."count" IN ($3)`,
			args:     []any{int64(1)},
		},
		{
			name: "in on bools",
			filter: models.ExplorationFilter{
				FieldName: "is_fraud",
				Operator:  models.ExplorationFilterIn, Values: []any{true},
			},
			expected: `"test_schema"."transactions"."is_fraud" IN ($3)`,
			args:     []any{true},
		},
		{
			name: "contains",
			filter: models.ExplorationFilter{
				FieldName: "label",
				Operator:  models.ExplorationFilterContains, Values: []any{"foo"},
			},
			expected: `"test_schema"."transactions"."label" ILIKE $3`,
			args:     []any{"%foo%"},
		},
		{
			name: "contains escapes LIKE wildcards and the escape character",
			filter: models.ExplorationFilter{
				FieldName: "label",
				Operator:  models.ExplorationFilterContains, Values: []any{`100%_o\k`},
			},
			expected: `"test_schema"."transactions"."label" ILIKE $3`,
			args:     []any{`%100\%\_o\\k%`},
		},
		{
			name: "contains on ip address",
			filter: models.ExplorationFilter{
				FieldName: "ip",
				Operator:  models.ExplorationFilterContains, Values: []any{"192.168."},
			},
			expected: `host("test_schema"."transactions"."ip") ILIKE $3`,
			args:     []any{"%192.168.%"},
		},
		{
			name: "contains on IBAN ignores separators on both sides",
			filter: models.ExplorationFilter{
				FieldName: "iban",
				Operator:  models.ExplorationFilterContains, Values: []any{`FR76 3000.0001-(2)%`},
			},
			expected: `regexp_replace("test_schema"."transactions"."iban", '[\t\n\v\f\r .()-]', '', 'g') ILIKE regexp_replace($3::text, '[\t\n\v\f\r .()-]', '', 'g')`,
			args:     []any{`%FR76 3000.0001-(2)\%%`},
		},
		{
			name: "contains on phone number ignores separators on both sides",
			filter: models.ExplorationFilter{
				FieldName: "phone",
				Operator:  models.ExplorationFilterContains, Values: []any{"+33 6 12"},
			},
			expected: `regexp_replace("test_schema"."transactions"."phone", '[\t\n\v\f\r .()-]', '', 'g') ILIKE regexp_replace($3::text, '[\t\n\v\f\r .()-]', '', 'g')`,
			args:     []any{"%+33 6 12%"},
		},
		{
			name: "contains on a String field of another semantic type keeps separators",
			filter: models.ExplorationFilter{
				FieldName: "email",
				Operator:  models.ExplorationFilterContains, Values: []any{"jean-dupont.fr"},
			},
			expected: `"test_schema"."transactions"."email" ILIKE $3`,
			args:     []any{"%jean-dupont.fr%"},
		},
		{
			name: "greater or equal",
			filter: models.ExplorationFilter{
				FieldName: "amount",
				Operator:  models.ExplorationFilterGreaterOrEqual, Values: []any{100.0},
			},
			expected: `"test_schema"."transactions"."amount" >= $3`,
			args:     []any{100.0},
		},
		{
			name: "lesser or equal",
			filter: models.ExplorationFilter{
				FieldName: "amount",
				Operator:  models.ExplorationFilterLesserOrEqual, Values: []any{500.5},
			},
			expected: `"test_schema"."transactions"."amount" <= $3`,
			args:     []any{500.5},
		},
		{
			name: "lesser on timestamp",
			filter: models.ExplorationFilter{
				FieldName: "created_at",
				Operator:  models.ExplorationFilterLesser, Values: []any{to},
			},
			expected: `"test_schema"."transactions"."created_at" < $3`,
			args:     []any{to},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := createQueryListIngestedObjects(TransactionTest{}, listIngestedObjectsTestTable(),
				listIngestedObjectsTestParams(tt.filter), []string{"object_id"}, nil, 10)
			assert.NoError(t, err)
			sql, args, err := query.ToSql()
			assert.NoError(t, err)
			assert.Equal(t, append([]any{"acc_1", "Infinity"}, tt.args...), args)
			expected := `
			SELECT object_id
			FROM "test_schema"."transactions"
			WHERE "test_schema"."transactions"."account_id" = $1
			AND "test_schema"."transactions".valid_until = $2
			AND ` + tt.expected + `
			ORDER BY "test_schema"."transactions"."created_at" DESC, object_id DESC
			LIMIT 10
			`
			assert.Equal(t, stripQuery(expected), stripQuery(sql))
		})
	}

	t.Run("several filters with a cursor", func(t *testing.T) {
		query, err := createQueryListIngestedObjects(TransactionTest{}, listIngestedObjectsTestTable(),
			listIngestedObjectsTestParams(
				models.ExplorationFilter{
					FieldName: "created_at",
					Operator:  models.ExplorationFilterGreaterOrEqual, Values: []any{from},
				},
				models.ExplorationFilter{
					FieldName: "created_at",
					Operator:  models.ExplorationFilterLesser, Values: []any{to},
				},
			), []string{"object_id"}, []any{to, "obj_1"}, 10)
		assert.NoError(t, err)
		sql, args, err := query.ToSql()
		assert.NoError(t, err)
		assert.Equal(t, []any{"acc_1", "Infinity", to, "obj_1", from, to}, args)
		expected := `
		SELECT object_id
		FROM "test_schema"."transactions"
		WHERE "test_schema"."transactions"."account_id" = $1
		AND "test_schema"."transactions".valid_until = $2
		AND ("test_schema"."transactions"."created_at", object_id) < ($3, $4)
		AND "test_schema"."transactions"."created_at" >= $5
		AND "test_schema"."transactions"."created_at" < $6
		ORDER BY "test_schema"."transactions"."created_at" DESC, object_id DESC
		LIMIT 10
		`
		assert.Equal(t, stripQuery(expected), stripQuery(sql))
	})
}

func TestListIngestedObjectsQueryRejectsInvalidFilters(t *testing.T) {
	tests := []struct {
		name        string
		filter      models.ExplorationFilter
		errContains string
	}{
		{"unknown field", models.ExplorationFilter{
			FieldName: `x" = '' OR 1=1 --`,
			Operator:  models.ExplorationFilterIn, Values: []any{"a"},
		}, "unknown filter field"},
		{"no values", models.ExplorationFilter{
			FieldName: "status", Operator: models.ExplorationFilterIn,
		}, "no value for filter"},
		{"unknown operator", models.ExplorationFilter{
			FieldName: "status", Operator: "=", Values: []any{"a"},
		}, "unknown filter operator"},
		{"contains with non string value", models.ExplorationFilter{
			FieldName: "label",
			Operator:  models.ExplorationFilterContains, Values: []any{1.0},
		}, "invalid value for contains filter"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := createQueryListIngestedObjects(TransactionTest{}, listIngestedObjectsTestTable(),
				listIngestedObjectsTestParams(tt.filter), []string{"object_id"}, nil, 10)
			assert.ErrorContains(t, err, tt.errContains)
		})
	}
}

func TestQueryIngestedObjectsByUniqueFieldValues(t *testing.T) {
	table := models.Table{
		Name: "beneficiaries",
		Fields: map[string]models.Field{
			"object_id": {Name: "object_id", DataType: models.String},
			"name":      {Name: "name", DataType: models.String},
		},
	}
	validFrom := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("reads all the values in one query", func(t *testing.T) {
		exec := newGraphQueryExecutor(t)
		exec.pool.ExpectQuery(".*").
			WithArgs("Infinity", []string{"ben_1", "ben_2"}).
			WillReturnRows(pgxmock.NewRows([]string{"name", "object_id", "valid_from"}).
				AddRow("Alice", "ben_1", validFrom))

		objects, err := (&IngestedDataReadRepositoryImpl{}).QueryIngestedObjectsByUniqueFieldValues(
			context.Background(), exec, table, "object_id", []string{"ben_1", "ben_2"}, "valid_from")
		require.NoError(t, err)
		require.NoError(t, exec.pool.ExpectationsWereMet())

		require.Len(t, exec.queries, 1)
		expected := `
		SELECT name, object_id, valid_from
		FROM "org-test"."beneficiaries"
		WHERE "org-test"."beneficiaries".valid_until = $1
		AND "org-test"."beneficiaries".object_id = ANY($2)
		`
		assert.Equal(t, stripQuery(expected), stripQuery(exec.queries[0]))
		assert.Equal(t, []models.DataModelObject{{
			Data:     map[string]any{"name": "Alice", "object_id": "ben_1"},
			Metadata: map[string]any{"valid_from": validFrom},
		}}, objects)
	})

	t.Run("no value makes no query", func(t *testing.T) {
		exec := newGraphQueryExecutor(t)

		objects, err := (&IngestedDataReadRepositoryImpl{}).QueryIngestedObjectsByUniqueFieldValues(
			context.Background(), exec, table, "object_id", nil, "valid_from")
		require.NoError(t, err)
		assert.Empty(t, objects)
		assert.Empty(t, exec.queries)
	})
}

func TestFindMatchingFieldValues(t *testing.T) {
	table := models.Table{
		Name: "transactions",
		Fields: map[string]models.Field{
			"object_id":  {Name: "object_id", DataType: models.String},
			"account_id": {Name: "account_id", DataType: models.String},
			"ref_num":    {Name: "ref_num", DataType: models.Float},
			"seq":        {Name: "seq", DataType: models.Int},
		},
	}

	t.Run("probes string values with lateral limit 1 and no exclusion", func(t *testing.T) {
		exec := newGraphQueryExecutor(t)
		exec.pool.ExpectQuery(".*").
			WithArgs([]string{"acc_1", "acc_2"}).
			WillReturnRows(pgxmock.NewRows([]string{"val"}).AddRow("acc_1"))

		got, err := (&IngestedDataReadRepositoryImpl{}).FindMatchingFieldValues(
			context.Background(), exec, table, models.IngestedFieldValuesProbe{
				TableName:    "transactions",
				FieldName:    "account_id",
				StringValues: []string{"acc_1", "acc_2"},
			})
		require.NoError(t, err)
		require.NoError(t, exec.pool.ExpectationsWereMet())

		require.Len(t, exec.queries, 1)
		expected := `
		SELECT v.val
		FROM unnest($1::text[]) AS v(val)
		CROSS JOIN LATERAL (
			SELECT 1
			FROM "org-test"."transactions" AS t
			WHERE t."account_id" = v.val AND t.valid_until = 'Infinity'
			LIMIT 1
		) AS probe
		`
		assert.Equal(t, stripQuery(expected), stripQuery(exec.queries[0]))
		assert.Equal(t, map[string]bool{"acc_1": true}, got.StringValues)
	})

	t.Run("excludes declared object_ids when provided", func(t *testing.T) {
		exec := newGraphQueryExecutor(t)
		exec.pool.ExpectQuery(".*").
			WithArgs([]string{"acc_1", "acc_2"}, []string{"tx_1"}).
			WillReturnRows(pgxmock.NewRows([]string{"val"}).AddRow("acc_2"))

		got, err := (&IngestedDataReadRepositoryImpl{}).FindMatchingFieldValues(
			context.Background(), exec, table, models.IngestedFieldValuesProbe{
				TableName:        "transactions",
				FieldName:        "account_id",
				StringValues:     []string{"acc_1", "acc_2"},
				ExcludeObjectIds: []string{"tx_1"},
			})
		require.NoError(t, err)
		require.NoError(t, exec.pool.ExpectationsWereMet())

		require.Len(t, exec.queries, 1)
		expected := `
		SELECT v.val
		FROM unnest($1::text[]) AS v(val)
		CROSS JOIN LATERAL (
			SELECT 1
			FROM "org-test"."transactions" AS t
			WHERE t."account_id" = v.val AND t.valid_until = 'Infinity' AND NOT (t.object_id = ANY($2::text[]))
			LIMIT 1
		) AS probe
		`
		assert.Equal(t, stripQuery(expected), stripQuery(exec.queries[0]))
		assert.Equal(t, map[string]bool{"acc_2": true}, got.StringValues)
	})

	t.Run("probes float and int values with matching pg array types", func(t *testing.T) {
		exec := newGraphQueryExecutor(t)
		exec.pool.ExpectQuery(".*").
			WithArgs([]float64{42.5}).
			WillReturnRows(pgxmock.NewRows([]string{"val"}).AddRow(42.5))
		exec.pool.ExpectQuery(".*").
			WithArgs([]int64{7}).
			WillReturnRows(pgxmock.NewRows([]string{"val"}).AddRow(int64(7)))

		floatGot, err := (&IngestedDataReadRepositoryImpl{}).FindMatchingFieldValues(
			context.Background(), exec, table, models.IngestedFieldValuesProbe{
				TableName:   "transactions",
				FieldName:   "ref_num",
				FloatValues: []float64{42.5},
			})
		require.NoError(t, err)
		assert.Equal(t, map[float64]bool{42.5: true}, floatGot.FloatValues)

		intGot, err := (&IngestedDataReadRepositoryImpl{}).FindMatchingFieldValues(
			context.Background(), exec, table, models.IngestedFieldValuesProbe{
				TableName: "transactions",
				FieldName: "seq",
				IntValues: []int64{7},
			})
		require.NoError(t, err)
		assert.Equal(t, map[int64]bool{7: true}, intGot.IntValues)

		require.NoError(t, exec.pool.ExpectationsWereMet())
		assert.Contains(t, exec.queries[0], "unnest($1::double precision[])")
		assert.Contains(t, exec.queries[1], "unnest($1::bigint[])")
	})

	t.Run("empty probe makes no query", func(t *testing.T) {
		exec := newGraphQueryExecutor(t)

		got, err := (&IngestedDataReadRepositoryImpl{}).FindMatchingFieldValues(
			context.Background(), exec, table, models.IngestedFieldValuesProbe{
				TableName: "transactions",
				FieldName: "account_id",
			})
		require.NoError(t, err)
		assert.Empty(t, got.StringValues)
		assert.Empty(t, exec.queries)
	})
}
