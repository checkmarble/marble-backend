package indexes

import (
	"math/rand"
	"slices"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/ast"
	"github.com/hashicorp/go-set/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aggregatedFieldForProperties = "f"

var filterOperatorsForProperties = []ast.FilterOperator{
	ast.FILTER_EQUAL,
	ast.FILTER_GREATER,
	ast.FILTER_GREATER_OR_EQUAL,
	ast.FILTER_LESSER,
	ast.FILTER_LESSER_OR_EQUAL,
	ast.FILTER_IS_IN_LIST,
	ast.FILTER_IS_NOT_IN_LIST,
	ast.FILTER_NOT_EQUAL,
	ast.FILTER_IS_EMPTY,
	ast.FILTER_STARTS_WITH,
}

type randomFilter struct {
	field string
	op    ast.FilterOperator
}

// randomAggregate draws 1 to 5 filters on the columns a to f, the aggregated column being f among them.
func randomAggregate(r *rand.Rand) (aggregator ast.Aggregator, filters []randomFilter) {
	aggregators := []ast.Aggregator{ast.AGGREGATOR_COUNT, ast.AGGREGATOR_SUM, ast.AGGREGATOR_MAX, ast.AGGREGATOR_COUNT_DISTINCT}
	aggregator = aggregators[r.Intn(len(aggregators))]
	columns := []string{"a", "b", "c", "d", "e", "f"}
	for range 1 + r.Intn(5) {
		filters = append(filters, randomFilter{
			field: columns[r.Intn(len(columns))],
			op:    filterOperatorsForProperties[r.Intn(len(filterOperatorsForProperties))],
		})
	}
	return aggregator, filters
}

func aggregateNodeOf(aggregator ast.Aggregator, filters []randomFilter) ast.Node {
	children := make([]ast.Node, 0, len(filters))
	for _, f := range filters {
		children = append(children, ast.Node{
			Function: ast.FUNC_FILTER,
			NamedChildren: map[string]ast.Node{
				"tableName": ast.NewNodeConstant("t"),
				"fieldName": ast.NewNodeConstant(f.field),
				"operator":  ast.NewNodeConstant(string(f.op)),
			},
		})
	}
	return ast.Node{
		Function: ast.FUNC_AGGREGATOR,
		NamedChildren: map[string]ast.Node{
			"tableName":  ast.NewNodeConstant("t"),
			"fieldName":  ast.NewNodeConstant(aggregatedFieldForProperties),
			"aggregator": ast.NewNodeConstant(string(aggregator)),
			"filters":    {Children: children},
		},
	}
}

// Classification written independently of the implementation: a column is an equality column if any of its
// filters is "=", otherwise a range column if any of its filters is a range, otherwise an "other" column.
// The aggregated column is an "other" column unless the aggregator is COUNT.
func expectedClassification(aggregator ast.Aggregator, filters []randomFilter) (eq, ineq, other []string) {
	hasEq, hasRange, hasOther := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range filters {
		switch f.op {
		case ast.FILTER_EQUAL:
			hasEq[f.field] = true
		case ast.FILTER_GREATER, ast.FILTER_GREATER_OR_EQUAL, ast.FILTER_LESSER, ast.FILTER_LESSER_OR_EQUAL:
			hasRange[f.field] = true
		default:
			hasOther[f.field] = true
		}
	}
	if aggregator != ast.AGGREGATOR_COUNT {
		hasOther[aggregatedFieldForProperties] = true
	}

	for c := range hasEq {
		eq = append(eq, c)
	}
	for c := range hasRange {
		if !hasEq[c] {
			ineq = append(ineq, c)
		}
	}
	for c := range hasOther {
		if !hasEq[c] && !hasRange[c] {
			other = append(other, c)
		}
	}
	slices.Sort(eq)
	slices.Sort(ineq)
	slices.Sort(other)
	return eq, ineq, other
}

func TestClassificationMatchesOracleOnRandomAggregates(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for range 100_000 {
		aggregator, filters := randomAggregate(r)
		family, err := aggregationNodeToQueryFamily(aggregateNodeOf(aggregator, filters))
		require.NoError(t, err)

		eq, ineq, other := expectedClassification(aggregator, filters)
		require.ElementsMatch(t, eq, family.EqConditions.Slice(), "equality columns of %v", filters)
		require.ElementsMatch(t, ineq, family.IneqConditions.Slice(), "range columns of %v", filters)
		require.ElementsMatch(t, other, family.SelectOrOtherConditions.Slice(), "other columns of %v", filters)
	}
}

func TestClassificationIsIndependentOfFilterOrder(t *testing.T) {
	r := rand.New(rand.NewSource(42))
	for range 100_000 {
		aggregator, filters := randomAggregate(r)
		original, err := aggregationNodeToQueryFamily(aggregateNodeOf(aggregator, filters))
		require.NoError(t, err)

		shuffled := slices.Clone(filters)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		permuted, err := aggregationNodeToQueryFamily(aggregateNodeOf(aggregator, shuffled))
		require.NoError(t, err)

		require.True(t, original.Equal(permuted),
			"filters %v and %v give different families", filters, shuffled)
	}
}

func TestEqualityWinsOverRangeWhateverTheOrder(t *testing.T) {
	// The example of the report (F8, E15): [f > 5, f = 3] must give the index (f), not (f, f).
	greaterThenEqual := []randomFilter{{field: "f", op: ast.FILTER_GREATER}, {field: "f", op: ast.FILTER_EQUAL}}
	equalThenGreater := []randomFilter{{field: "f", op: ast.FILTER_EQUAL}, {field: "f", op: ast.FILTER_GREATER}}

	for _, filters := range [][]randomFilter{greaterThenEqual, equalThenGreater} {
		family, err := aggregationNodeToQueryFamily(aggregateNodeOf(ast.AGGREGATOR_SUM, filters))
		require.NoError(t, err)
		indexes := indexesToCreateFromQueryFamilies(set.HashSetFrom([]models.AggregateQueryFamily{family}), nil)
		require.Len(t, indexes, 1)
		assert.Equal(t, []string{"f"}, indexes[0].Indexed, "filters %v", filters)
	}
}

func TestCountDoesNotIncludeAggregatedColumn(t *testing.T) {
	// COUNT(*) never reads the aggregated column, so an index for "a = ?" alone must not include f.
	filters := []randomFilter{{field: "a", op: ast.FILTER_EQUAL}}
	count, err := aggregationNodeToQueryFamily(aggregateNodeOf(ast.AGGREGATOR_COUNT, filters))
	require.NoError(t, err)
	sum, err := aggregationNodeToQueryFamily(aggregateNodeOf(ast.AGGREGATOR_SUM, filters))
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{"a"}, count.EqConditions.Slice())
	assert.Empty(t, count.SelectOrOtherConditions.Slice(), "COUNT reads no column besides the filters")
	assert.ElementsMatch(t, []string{"f"}, sum.SelectOrOtherConditions.Slice(), "SUM reads the aggregated column")
}

// Whatever the order of the input, the derived indexes have the same specs and the same names, and no index
// repeats a column.
func TestDerivedIndexesAreDeterministicAndRepeatNoColumn(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for range 100_000 {
		families := make([]models.AggregateQueryFamily, 0, 4)
		for range 1 + r.Intn(4) {
			aggregator, filters := randomAggregate(r)
			family, err := aggregationNodeToQueryFamily(aggregateNodeOf(aggregator, filters))
			require.NoError(t, err)
			families = append(families, family)
		}

		shuffled := slices.Clone(families)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

		first := indexesToCreateFromQueryFamilies(set.HashSetFrom(families), nil)
		second := indexesToCreateFromQueryFamilies(set.HashSetFrom(shuffled), nil)
		require.Equal(t, len(first), len(second))

		specs := make(map[string]string, len(first))
		for i := range first {
			require.Equal(t, string(first[i].CanonicalSpec()), string(second[i].CanonicalSpec()),
				"same input, different spec")
			require.Equal(t, first[i].Name(), second[i].Name(), "same input, different name")
			specs[first[i].Name()] = string(first[i].CanonicalSpec())

			require.Equal(t, len(first[i].Indexed), len(set.From(first[i].Indexed).Slice()),
				"no key column repeated in %v", first[i].Indexed)
			require.Empty(t, set.From(first[i].Indexed).Intersect(set.From(first[i].Included)).Slice(),
				"no column both key and included in %v include %v", first[i].Indexed, first[i].Included)
			require.True(t, slices.IsSorted(first[i].Included), "included columns are sorted")
		}
		require.Equal(t, len(first), len(specs), "distinct indexes must have distinct names")
	}
}
