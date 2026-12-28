package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/hashicorp/go-set/v2"
)

const (
	MAX_POSTGRES_INDEX_NAME_LENGTH = 63
)

type UnicityIndex struct {
	TableName         string
	Fields            []string
	Included          []string
	CreationInProcess bool
}

type ConcreteIndex struct {
	TableName string
	name      string
	Indexed   []string
	Included  []string
	Type      IndexType
	Status    IndexStatus
}

func (i ConcreteIndex) IsSubset(rhs ConcreteIndex) bool {
	if i.TableName != rhs.TableName {
		return false
	}
	if len(i.Indexed) > len(rhs.Indexed) {
		return false
	}
	if !slices.Equal(i.Indexed, rhs.Indexed[:len(i.Indexed)]) {
		return false
	}
	for _, inc := range i.Included {
		if !slices.Contains(rhs.Included, inc) {
			return false
		}
	}

	return true
}

// Custom marshaller: stores the resolved name, so that a job carries the exact name it was queued with
func (i ConcreteIndex) MarshalJSON() ([]byte, error) {
	type concreteIndexJSON struct {
		TableName string   `json:"TableName"` //nolint:tagliatelle
		IndexName string   `json:"IndexName"` //nolint:tagliatelle
		Indexed   []string `json:"Indexed"`   //nolint:tagliatelle
		Included  []string `json:"Included"`  //nolint:tagliatelle
		Type      int      `json:"Type"`      //nolint:tagliatelle
	}
	return json.Marshal(concreteIndexJSON{
		TableName: i.TableName,
		IndexName: i.Name(),
		Indexed:   i.Indexed,
		Included:  i.Included,
		Type:      int(i.Type),
	})
}

// custom unmarshaller to avoid name mismatches
func (i *ConcreteIndex) UnmarshalJSON(data []byte) error {
	var rawData struct {
		TableName string   `json:"TableName"` //nolint:tagliatelle
		IndexName string   `json:"IndexName"` //nolint:tagliatelle
		Indexed   []string `json:"Indexed"`   //nolint:tagliatelle
		Included  []string `json:"Included"`  //nolint:tagliatelle
		Type      int      `json:"Type"`      //nolint:tagliatelle
	}
	if err := json.Unmarshal(data, &rawData); err != nil {
		return err
	}
	i.TableName = rawData.TableName
	i.name = rawData.IndexName
	i.Indexed = rawData.Indexed
	i.Included = rawData.Included
	i.Type = IndexType(rawData.Type)

	return nil
}

func (i ConcreteIndex) kindPrefix() string {
	switch i.Type {
	case IndexTypeNavigation:
		return "nav"
	case IndexTypeIngestedObjectsSearch:
		return "obj"
	case IndexTypeLifecycleActive:
		return "gca"
	case IndexTypeLifecycleStale:
		return "gcs"
	default:
		return "idx"
	}
}

// AccessMethod is the PostgreSQL index access method the index is built with.
func (i ConcreteIndex) AccessMethod() string {
	if i.Type == IndexTypeIngestedObjectsSearch {
		return "gin"
	}
	return "btree"
}

// KeyOperatorClass is the operator class of every key column, empty for the default one.
func (i ConcreteIndex) KeyOperatorClass() string {
	if i.Type == IndexTypeIngestedObjectsSearch {
		return "gin_trgm_ops"
	}
	return ""
}

// KeyDirection is the sort direction of every key column, empty for the default one.
func (i ConcreteIndex) KeyDirection() string {
	if i.Type == IndexTypeIngestedObjectsSearch {
		return ""
	}
	return "DESC"
}

// Predicate is the WHERE clause the index is restricted to, without the WHERE keyword.
func (i ConcreteIndex) Predicate() string {
	if i.Type == IndexTypeLifecycleStale {
		return "valid_until!='infinity'"
	}
	return "valid_until='infinity'"
}

type canonicalKey struct {
	Column        string `json:"column"`
	Direction     string `json:"direction"`
	OperatorClass string `json:"operator_class"`
}

type canonicalIndexSpec struct {
	Kind         string         `json:"kind"`
	Table        string         `json:"table"`
	AccessMethod string         `json:"access_method"`
	Keys         []canonicalKey `json:"keys"`
	Included     []string       `json:"included"`
	Predicate    string         `json:"predicate"`
}

// CanonicalSpec is the serialisation of everything that defines the index in PostgreSQL. Two indexes with the same
// canonical spec are the same index. Key order is significant, included columns are sorted.
// Slices are always built non-nil so that nil and empty inputs serialise identically.
func (i ConcreteIndex) CanonicalSpec() []byte {
	keys := make([]canonicalKey, 0, len(i.Indexed))
	for _, col := range i.Indexed {
		keys = append(keys, canonicalKey{
			Column:        col,
			Direction:     i.KeyDirection(),
			OperatorClass: i.KeyOperatorClass(),
		})
	}
	included := append([]string{}, i.Included...)
	slices.Sort(included)

	// Marshalling plain strings and slices of strings cannot fail
	data, _ := json.Marshal(canonicalIndexSpec{
		Kind:         i.kindPrefix(),
		Table:        i.TableName,
		AccessMethod: i.AccessMethod(),
		Keys:         keys,
		Included:     included,
		Predicate:    i.Predicate(),
	})
	return data
}

// Length of the hex digest suffix of index names: 64 bits, enough to tell apart the indexes of one table.
const INDEX_NAME_HASH_LENGTH = 16

// Returns the name of the index. An explicitly set name (from WithName or from a stored job) is returned as is.
// Otherwise the name is derived from the canonical spec of the index, so the same index always gets the same
// name, in any process. It is computed on each call and never cached, so that a copy of an index whose columns
// are changed cannot keep the name of the original.
// Truncated to 63 chars, the PostgreSQL identifier limit, so that PostgreSQL does not truncate it on its own.
func (i ConcreteIndex) Name() string {
	if i.name != "" {
		return i.name
	}

	digest := sha256.Sum256(i.CanonicalSpec())
	hash := hex.EncodeToString(digest[:])[:INDEX_NAME_HASH_LENGTH]

	// Only the readable head is truncated, so that the hash suffix is always complete and two specs
	// that differ only in a long table name still get different names.
	head := i.kindPrefix() + "_" + i.TableName
	maxHeadLength := MAX_POSTGRES_INDEX_NAME_LENGTH - len("_") - len(hash)
	head = head[:min(len(head), maxHeadLength)]
	return head + "_" + hash
}

func (i ConcreteIndex) WithName(name string) ConcreteIndex {
	i.name = name
	return i
}

func (i ConcreteIndex) Equal(other ConcreteIndex) bool {
	return i.TableName == other.TableName &&
		slices.Equal(i.Indexed, other.Indexed) &&
		set.From(i.Included).Equal(set.From(other.Included))
}

func (i ConcreteIndex) Covers(f IndexFamily) bool {
	// We need to make a copy of f because we are going to modify it
	// put all the identifiers to upper case, because postgres is not case sensitive as
	// far as identifiers are concerned (unless quoted)
	// and as such will return names will all lower case
	f = f.Copy()
	f.TableName = strings.ToUpper(f.TableName)
	f.Last = strings.ToUpper(f.Last)
	f.Fixed = pure_utils.Map(f.Fixed, strings.ToUpper)
	f.Flex = set.From(pure_utils.Map(f.Flex.Slice(), strings.ToUpper))
	f.Included = set.From(pure_utils.Map(f.Included.Slice(), strings.ToUpper))
	i = ConcreteIndex{
		TableName: strings.ToUpper(i.TableName),
		Indexed:   pure_utils.Map(i.Indexed, strings.ToUpper),
		Included:  pure_utils.Map(i.Included, strings.ToUpper),
		// variable is local to this function, no need to set the other fields
	}

	if i.TableName != f.TableName {
		return false
	}

	// index:        [x1, x2, x3, x4]
	// index family: [x1, x2, x3, x4, x5, x6, x7, x8, x9, x10] {...}
	// does not cover: some fields must be indexed in the index family but are not in the concrete index
	if len(i.Indexed) < len(f.Fixed) {
		return false
	}

	lastVisited := -1
	// N first items in i.Indexed must be equal to N first elements in f.Fixed (if not empty)
	// index:        [x1, x2, X3, x4, x5, x6, x7, x8, x9, x10]
	// index family: [x1, x2, Y3, x4] {...}
	//                        ^^
	// The 3rd element in the index family is not equal to the 3rd element in the concrete index
	for n := 0; n < len(f.Fixed) && n < len(i.Indexed); n += 1 {
		if i.Indexed[n] != f.Fixed[n] {
			return false
		}
		lastVisited = n
	}

	// If there are no more elements in f.Fixed but there are some left in f to check, then carry on with the next values in i.Indexed
	// index:        [x1, x2,  x3, x4, x5, x7, x8, x9] => no x6 between indexes 2 and 6
	// index family: [x1, x2] {x3, x6, x4, x5, x7}     "" {}
	//                             ^^
	// does not cover: no x6 between indexes 2 and 6
	lenFlex := f.Flex.Size()
	if lenFlex > 0 {
		start := lastVisited + 1
		if start+lenFlex > len(i.Indexed) {
			return false
		}
		cp := f.Flex.Copy()
		cp.RemoveSlice(i.Indexed[start : start+lenFlex])
		if cp.Size() > 0 {
			return false
		}
	}

	// index:         [x1, x2,  x3, x4, x5, x6, x7, x8, x9]
	// index family:  [x1, x2] {x3, x4, x5, x6, x7} x9
	//                                              ^^
	// does not cover: x8 is not in the index family but comes before x9 in the concrete index
	if f.Last != "" {
		if f.Size() > len(i.Indexed) || i.Indexed[f.Size()-1] != f.Last {
			return false
		}
		// then, the included columns must be in the concrete index: either in the INCLUDE clause, or indexed after
		// the family's last column (same rule as when the family has no last column, see below). Indexed columns
		// are as available as included ones for an index-only scan.
		if !set.From(i.Included).Union(set.From(i.Indexed[f.Size():])).Subset(f.Included) {
			return false
		}
	}

	// if there is no forced last column on the index family, the the next N elements in f.flex must be indexed in i, and the
	// included elements in f must also be present in i
	if f.Last == "" {
		if len(f.Fixed)+f.Flex.Size() > len(i.Indexed) {
			return false
		}
		nextNIndexed := i.Indexed[len(f.Fixed) : len(f.Fixed)+f.Flex.Size()]
		if !set.From(nextNIndexed).Equal(f.Flex) {
			return false
		}
		lastNIndexed := i.Indexed[len(f.Fixed)+f.Flex.Size():]
		if !set.From(i.Included).Union(set.From(lastNIndexed)).Subset(f.Included) {
			return false
		}
	}

	return true
}

type IndexStatus int

const (
	IndexStatusUnknown IndexStatus = iota
	IndexStatusPending
	IndexStatusValid
	IndexStatusInvalid
)

func (s IndexStatus) String() string {
	switch s {
	case IndexStatusPending:
		return "pending"
	case IndexStatusValid:
		return "valid"
	case IndexStatusInvalid:
		return "invalid"
	default:
		return "unknown"
	}
}

func IndexStatusFromString(s string) IndexStatus {
	switch s {
	case "pending":
		return IndexStatusPending
	case "valid":
		return IndexStatusValid
	case "invalid":
		return IndexStatusInvalid
	default:
		return IndexStatusUnknown
	}
}

type IndexType int

const (
	IndexTypeUnknown IndexType = iota
	IndexTypeNavigation
	IndexTypeAggregation
	IndexTypeIngestedObjectsSearch
	IndexTypeLifecycleActive
	IndexTypeLifecycleStale
)
