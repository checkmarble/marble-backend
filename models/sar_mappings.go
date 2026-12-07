package models

// SarFieldMapping maps a field of a data-model table to a fact of a SAR: the
// kind of item the fact belongs to and the chain of fact keys below it (see
// the fact catalogue of the sargen package).
type SarFieldMapping struct {
	FieldName string
	ItemKind  string
	FactPath  string
}

// SarTableMapping is an organization's mapping of one data-model table: the
// kind of item its objects are declared as, and the facts its fields feed.
type SarTableMapping struct {
	TableName string
	ItemKind  string
	Fields    []SarFieldMapping
}
