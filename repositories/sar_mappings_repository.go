package repositories

import (
	"context"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/google/uuid"
)

type sarFieldMappingRow struct {
	table string
	m     models.SarFieldMapping
}

// ListSarTableMappings returns the organization's customized mappings, by table.
func (repo *MarbleDbRepository) ListSarTableMappings(
	ctx context.Context, exec Executor, organizationId uuid.UUID,
) ([]models.SarTableMapping, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	tables, err := SqlToListOfModels(ctx, exec,
		NewQueryBuilder().
			Select(dbmodels.SarTableMappingColumns...).
			From(dbmodels.TABLE_SAR_TABLE_MAPPINGS).
			Where(squirrel.Eq{"organization_id": organizationId}).
			OrderBy("table_name ASC"),
		func(db dbmodels.DBSarTableMapping) (models.SarTableMapping, error) {
			return models.SarTableMapping{TableName: db.TableName, ItemKind: db.ItemKind, Fields: []models.SarFieldMapping{}}, nil
		})
	if err != nil {
		return nil, err
	}
	fields, err := SqlToListOfModels(ctx, exec,
		NewQueryBuilder().
			Select(dbmodels.SarFieldMappingColumns...).
			From(dbmodels.TABLE_SAR_FIELD_MAPPINGS).
			Where(squirrel.Eq{"organization_id": organizationId}).
			OrderBy("table_name ASC", "field_name ASC"),
		func(db dbmodels.DBSarFieldMapping) (sarFieldMappingRow, error) {
			return sarFieldMappingRow{db.TableName, models.SarFieldMapping{FieldName: db.FieldName, ItemKind: db.ItemKind, FactPath: db.FactPath}}, nil
		})
	if err != nil {
		return nil, err
	}
	byTable := make(map[string]int, len(tables))
	for i, t := range tables {
		byTable[t.TableName] = i
	}
	for _, f := range fields {
		if i, ok := byTable[f.table]; ok {
			tables[i].Fields = append(tables[i].Fields, f.m)
		}
	}
	return tables, nil
}

// ReplaceSarTableMapping stores the mapping of a table, replacing the previous
// one. Call it in a transaction.
func (repo *MarbleDbRepository) ReplaceSarTableMapping(
	ctx context.Context, exec Executor, organizationId uuid.UUID, m models.SarTableMapping,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	if err := repo.DeleteSarTableMapping(ctx, exec, organizationId, m.TableName); err != nil {
		return err
	}
	if err := ExecBuilder(ctx, exec, NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_TABLE_MAPPINGS).
		Columns("organization_id", "table_name", "item_kind").
		Values(organizationId, m.TableName, m.ItemKind)); err != nil {
		return err
	}
	if len(m.Fields) == 0 {
		return nil
	}
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_FIELD_MAPPINGS).
		Columns("organization_id", "table_name", "field_name", "item_kind", "fact_path")
	for _, f := range m.Fields {
		query = query.Values(organizationId, m.TableName, f.FieldName, f.ItemKind, f.FactPath)
	}
	return ExecBuilder(ctx, exec, query)
}

// DeleteSarTableMapping removes the customized mapping of a table (its field
// mappings go with it): the table uses the defaults again.
func (repo *MarbleDbRepository) DeleteSarTableMapping(
	ctx context.Context, exec Executor, organizationId uuid.UUID, tableName string,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Delete(dbmodels.TABLE_SAR_TABLE_MAPPINGS).
		Where(squirrel.Eq{"organization_id": organizationId, "table_name": tableName}))
}
