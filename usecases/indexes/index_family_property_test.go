package indexes

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/hashicorp/go-set/v2"
	"github.com/stretchr/testify/assert"
)

var propertyTestColumns = []string{"a", "b", "c", "d", "e", "f"}

// pickColumns returns up to maxN distinct columns of avail, in random order.
func pickColumns(r *rand.Rand, avail []string, maxN int) []string {
	picked := make([]string, 0, maxN)
	for _, i := range r.Perm(len(avail))[:min(r.Intn(maxN+1), len(avail))] {
		picked = append(picked, avail[i])
	}
	return picked
}

func without(cols, excluded []string) []string {
	return slices.DeleteFunc(slices.Clone(cols), func(c string) bool { return slices.Contains(excluded, c) })
}

// randomQueryFamily draws a query on table "t": up to 3 equality, 2 inequality and 2 other columns, all distinct.
func randomQueryFamily(r *rand.Rand) models.AggregateQueryFamily {
	eq := pickColumns(r, propertyTestColumns, 3)
	ineq := pickColumns(r, without(propertyTestColumns, eq), 2)
	other := pickColumns(r, without(propertyTestColumns, slices.Concat(eq, ineq)), 2)

	family := models.NewAggregateQueryFamily("t")
	family.EqConditions.InsertSlice(eq)
	family.IneqConditions.InsertSlice(ineq)
	family.SelectOrOtherConditions.InsertSlice(other)
	return family
}

func concreteIndexOf(family models.IndexFamily) models.ConcreteIndex {
	return selectConcreteIndexesToCreate(set.HashSetFrom([]models.IndexFamily{family}), nil)[0]
}

func describeFamily(f models.IndexFamily) string {
	flex := f.Flex.Slice()
	slices.Sort(flex)
	incl := f.Included.Slice()
	slices.Sort(incl)
	return fmt.Sprintf("{fixed=%v flex=%v last=%q incl=%v}", f.Fixed, flex, f.Last, incl)
}

// Whenever two families are merged, the index built from the merged family must cover both of them.
func TestRefineIdxFamiliesProducesIndexCoveringBothInputs(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	randomFamily := func() (models.IndexFamily, bool) {
		families := randomQueryFamily(r).ToIndexFamilies().Slice()
		if len(families) == 0 {
			return models.IndexFamily{}, false
		}
		return families[r.Intn(len(families))], true
	}

	merged := 0
	for range 100_000 {
		a, okA := randomFamily()
		b, okB := randomFamily()
		if !okA || !okB {
			continue
		}
		refined, ok := refineIdxFamilies(a.Copy(), b.Copy())
		if !ok {
			continue
		}
		merged++

		index := concreteIndexOf(refined)
		if !index.Covers(a) || !index.Covers(b) {
			t.Fatalf("merge of %s and %s gives %s, whose index %v include %v does not cover both",
				describeFamily(a), describeFamily(b), describeFamily(refined), index.Indexed, index.Included)
		}
		assert.Len(t, slices.Compact(slices.Sorted(slices.Values(index.Indexed))), len(index.Indexed),
			"no column is indexed twice")
	}
	assert.Positive(t, merged, "the test must actually exercise merges")
}

// After the indexes of a set of queries have been created, nothing else must be required for those queries.
func TestIndexesToCreateFromQueryFamiliesCoverAllQueries(t *testing.T) {
	r := rand.New(rand.NewSource(42))
	for range 100_000 {
		queries := set.NewHashSet[models.AggregateQueryFamily](0)
		for range 1 + r.Intn(5) {
			queries.Insert(randomQueryFamily(r))
		}

		created := indexesToCreateFromQueryFamilies(queries, nil)
		remaining := indexesToCreateFromQueryFamilies(queries, created)
		if len(remaining) > 0 {
			for _, q := range queries.Slice() {
				t.Logf("query eq=%v ineq=%v other=%v", q.EqConditions.Slice(), q.IneqConditions.Slice(), q.SelectOrOtherConditions.Slice())
			}
			for _, i := range created {
				t.Logf("created %v include %v", i.Indexed, i.Included)
			}
			t.Fatalf("still to create after creating all indexes: %v include %v", remaining[0].Indexed, remaining[0].Included)
		}
	}
}
