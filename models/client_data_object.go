package models

import (
	"time"
)

type PivotObject struct {
	PivotObjectId     string
	PivotValue        string
	PivotId           string
	PivotType         PivotType
	PivotObjectName   string
	PivotFieldName    string
	IsIngested        bool
	PivotObjectData   ClientObjectDetail
	NumberOfDecisions int
}

// PivotType corresponds to the type of entity that is materialized by a pivot value.
// A pivot can be a concrete object if it identifies a unique ingested object:
//   - a pivot defined by a (seris of) link from the base table identifies the object at the end of the links
//   - a pivot defined as a unique field (object_id or other) on a table, identifies that object
//   - conversely, a pivot defined by a "grouping" field on a table where many rows may share that value (e.g. "transactions.account_id")
//     allows to group decisions, snooze rules etc, but does not identify a concrete object that can be ingested.
//
// Most pivot definitions should be of type "object", but we have to support the other case for backward compatibility.
type PivotType int

const (
	PivotTypeUnknown PivotType = iota
	PivotTypeObject
	PivotTypeField
)

func (p PivotType) String() string {
	switch p {
	case PivotTypeObject:
		return "object"
	case PivotTypeField:
		return "field"
	default:
		return "unknown"
	}
}

type ClientObjectDetail struct {
	Metadata       ClientObjectMetadata
	Data           map[string]any
	RelatedObjects []RelatedObject
	Annotations    GroupedEntityAnnotations
}

func (c ClientObjectDetail) CanBeAnnotated() bool {
	objectId, present := c.Data["object_id"]
	if !present {
		return false
	}
	_, isString := objectId.(string)
	return isString
}

type RelatedObject struct {
	LinkName string
	Detail   ClientObjectDetail
}

type ClientObjectMetadata struct {
	ValidFrom  *time.Time
	ObjectType string
}

type StringOrNumber struct {
	StringValue *string
	FloatValue  *float64
}

func NewStringOrNumberFromString(value string) StringOrNumber {
	return StringOrNumber{StringValue: &value}
}

func NewStringOrNumberFromFloat(value float64) StringOrNumber {
	return StringOrNumber{FloatValue: &value}
}

type ClientDataListPagination struct {
	NextCursorId *string
	HasNextPage  bool
}

type ClientDataListRequestBody struct {
	ExplorationOptions ExplorationOptions
	CursorId           *string
	Limit              int
}

type ExplorationOptions struct {
	SourceTableName   string
	FilterFieldName   string
	FilterFieldValue  StringOrNumber
	OrderingFieldName string
	// Optional additional filters on the target table, all ANDed.
	Filters []ExplorationFilter
}

type ExplorationFilterOperator string

const (
	ExplorationFilterContains       ExplorationFilterOperator = "contains"
	ExplorationFilterIn             ExplorationFilterOperator = "in"
	ExplorationFilterGreaterOrEqual ExplorationFilterOperator = ">="
	ExplorationFilterLesserOrEqual  ExplorationFilterOperator = "<="
	ExplorationFilterLesser         ExplorationFilterOperator = "<"
)

type ExplorationFilter struct {
	FieldName string
	Operator  ExplorationFilterOperator
	// As received from the API, values are string or float64. Once validated by the usecase, they are typed
	// according to the field data type: string, int64, float64, bool or time.Time.
	Values []any
}

const (
	FieldStatisticTypeUuid = "uuid"
)

type FieldStatistics struct {
	FieldName string
	Histogram []string

	Type      DataType
	Format    string
	MaxLength int
}

// IngestedFieldValuesProbe checks which of the given values match at least one currently
// valid row of TableName.FieldName whose object_id is not in ExcludeObjectIds.
// Exactly one of StringValues, FloatValues or IntValues is populated.
type IngestedFieldValuesProbe struct {
	TableName        string
	FieldName        string
	StringValues     []string
	FloatValues      []float64
	IntValues        []int64
	ExcludeObjectIds []string
}

// IngestedFieldValuesMatch holds the subset of probed values that matched at least one row.
type IngestedFieldValuesMatch struct {
	StringValues map[string]bool
	FloatValues  map[float64]bool
	IntValues    map[int64]bool
}
