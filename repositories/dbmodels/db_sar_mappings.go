package dbmodels

import (
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

const (
	TABLE_SAR_TABLE_MAPPINGS = "sar_table_mappings"
	TABLE_SAR_FIELD_MAPPINGS = "sar_field_mappings"
)

type DBSarTableMapping struct {
	OrganizationId uuid.UUID `db:"organization_id"`
	TableName      string    `db:"table_name"`
	ItemKind       string    `db:"item_kind"`
}

type DBSarFieldMapping struct {
	OrganizationId uuid.UUID `db:"organization_id"`
	TableName      string    `db:"table_name"`
	FieldName      string    `db:"field_name"`
	ItemKind       string    `db:"item_kind"`
	FactPath       string    `db:"fact_path"`
}

var (
	SarTableMappingColumns = utils.ColumnList[DBSarTableMapping]()
	SarFieldMappingColumns = utils.ColumnList[DBSarFieldMapping]()
)
