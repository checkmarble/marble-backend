package dto

// ---- Data-model mappings (organization settings) ----

// SarMappingFieldDto maps a field of a table to a fact: item_kind and fact_path
// come from the format schema (mappable facts).
type SarMappingFieldDto struct {
	Field    string `json:"field" binding:"required"`
	ItemKind string `json:"item_kind" binding:"required"`
	FactPath string `json:"fact_path" binding:"required"`
}

// SarMappingTableDto: item_kind is the kind of item the table's objects are
// declared as (null or empty: the table is context only); customized is false
// for a default derived from the semantic types of the data model.
type SarMappingTableDto struct {
	Table      string               `json:"table" binding:"required"`
	ItemKind   *string              `json:"item_kind"`
	Customized bool                 `json:"customized"`
	Fields     []SarMappingFieldDto `json:"fields" binding:"max=500,dive"`
}

type SarMappingsDto struct {
	Tables []SarMappingTableDto `json:"tables" binding:"max=500,dive"`
}
