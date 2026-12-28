package models

import (
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var indexNameFormat = regexp.MustCompile(`^(idx|nav|obj|gca|gcs)_[A-Za-z0-9_]+_[0-9a-f]{16}$`)

func TestIndexNameIsStableAcrossInstances(t *testing.T) {
	first := ConcreteIndex{TableName: "transactions", Indexed: []string{"account_id", "created_at"}, Included: []string{"amount"}, Type: IndexTypeAggregation}
	second := ConcreteIndex{TableName: "transactions", Indexed: []string{"account_id", "created_at"}, Included: []string{"amount"}, Type: IndexTypeAggregation}

	require.Equal(t, first.Name(), second.Name(), "two instances of the same index must get the same name")
	require.Equal(t, first.Name(), first.Name(), "the name must not change between calls")
}

func TestIndexNameGoldenValue(t *testing.T) {
	index := ConcreteIndex{TableName: "transactions", Indexed: []string{"account_id", "created_at"}, Included: []string{"amount"}, Type: IndexTypeAggregation}
	assert.Equal(t, "idx_transactions_62a140a58d217a2d", index.Name())
}

func TestIndexNameDependsOnCanonicalSpecOnly(t *testing.T) {
	base := ConcreteIndex{TableName: "t", Indexed: []string{"a", "b"}, Included: []string{"x", "y"}, Type: IndexTypeAggregation}

	reorderedIncluded := base
	reorderedIncluded.Included = []string{"y", "x"}
	assert.Equal(t, base.Name(), reorderedIncluded.Name(), "included columns are a set")

	reorderedKeys := base
	reorderedKeys.Indexed = []string{"b", "a"}
	assert.NotEqual(t, base.Name(), reorderedKeys.Name(), "key order is significant")

	otherKind := base
	otherKind.Type = IndexTypeNavigation
	assert.NotEqual(t, base.Name(), otherKind.Name(), "the kind is part of the spec")
	assert.True(t, strings.HasPrefix(otherKind.Name(), "nav_"))

	otherTable := base
	otherTable.TableName = "u"
	assert.NotEqual(t, base.Name(), otherTable.Name(), "the table is part of the spec")
}

func TestIndexNameNilAndEmptyIncludedAreTheSame(t *testing.T) {
	withNil := ConcreteIndex{TableName: "t", Indexed: []string{"a"}, Included: nil, Type: IndexTypeAggregation}
	withEmpty := ConcreteIndex{TableName: "t", Indexed: []string{"a"}, Included: []string{}, Type: IndexTypeAggregation}
	assert.Equal(t, withNil.Name(), withEmpty.Name())
}

func TestIndexNameNeverExceedsPostgresLimit(t *testing.T) {
	longTable := strings.Repeat("t", 200)
	index := ConcreteIndex{TableName: longTable, Indexed: []string{"a", "b", "c"}, Included: []string{"d"}, Type: IndexTypeAggregation}
	name := index.Name()

	assert.Len(t, name, MAX_POSTGRES_INDEX_NAME_LENGTH, "a long name is truncated to exactly the limit")
	assert.True(t, strings.HasSuffix(name, "_"+index.Name()[len(name)-INDEX_NAME_HASH_LENGTH:]))
	assert.True(t, strings.HasPrefix(name, "idx_"+longTable[:10]), "the readable head is kept")

	other := index
	other.TableName = longTable + "x"
	assert.NotEqual(t, name, other.Name(), "tables differing only past the truncation point still get different names")
}

func TestIndexNameFormatOnRandomSpecs(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	kinds := []IndexType{IndexTypeAggregation, IndexTypeNavigation, IndexTypeIngestedObjectsSearch, IndexTypeLifecycleActive, IndexTypeLifecycleStale}
	columns := []string{"a", "b", "c", "d", "e"}

	seen := map[string]string{}
	for range 100_000 {
		indexed := make([]string, 0, 3)
		for _, i := range r.Perm(len(columns))[:1+r.Intn(3)] {
			indexed = append(indexed, columns[i])
		}
		included := slices.Clone(columns[:r.Intn(len(columns))])
		index := ConcreteIndex{TableName: "tbl", Indexed: indexed, Included: included, Type: kinds[r.Intn(len(kinds))]}

		name := index.Name()
		require.Regexp(t, indexNameFormat, name)
		require.Equal(t, name, index.Name(), "name must be stable")

		spec := string(index.CanonicalSpec())
		if previous, ok := seen[name]; ok {
			require.Equal(t, previous, spec, "two different specs must not share a name")
		}
		seen[name] = spec
	}
	assert.Positive(t, len(seen))
}

func TestCanonicalSpecSerialisationIsFixed(t *testing.T) {
	// The spec is serialised as JSON, which is the same bytes in every process.
	index := ConcreteIndex{TableName: "transactions", Indexed: []string{"account_id"}, Type: IndexTypeAggregation}
	assert.Equal(t, `{"kind":"idx","table":"transactions","access_method":"btree","keys":[{"column":"account_id","direction":"DESC","operator_class":""}],"included":[],"predicate":"valid_until='infinity'"}`,
		string(index.CanonicalSpec()))
}
