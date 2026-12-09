package sargen

import (
	"context"
	"maps"
	"slices"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/usecases/sargen/formats"
)

// SarMappingsRepository is the subset of the repository used for the
// organization's data-model mappings.
type SarMappingsRepository interface {
	ListSarTableMappings(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID) ([]models.SarTableMapping, error)
	ReplaceSarTableMapping(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID, m models.SarTableMapping) error
	DeleteSarTableMapping(ctx context.Context, exec repositories.Executor, organizationId uuid.UUID, tableName string) error
}

// ----------------------------------------------------------------------------
// Data-model mappings (organization settings)
// ----------------------------------------------------------------------------

// MappingField maps one field of a table to a fact.
type MappingField struct {
	Field    string
	ItemKind string
	FactPath string
}

// MappingTable is the mapping of one table: the kind of item its objects are
// declared as (empty: context only) and the facts its fields feed.
type MappingTable struct {
	Table    string
	ItemKind string
	// Customized: stored by the organization; otherwise the default derived
	// from the semantic types of the data model.
	Customized bool
	Fields     []MappingField
}

// GetDataModelMappings returns the effective mapping of every table of the
// organization's data model, ordered by table name.
func (uc *Usecase) GetDataModelMappings(ctx context.Context) ([]MappingTable, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	exec := uc.executorFactory.NewExecutor()
	dm, err := uc.dataModelReader.GetDataModel(ctx, orgId, models.DataModelReadOptions{}, true)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read the data model")
	}
	stored, err := uc.mappingsRepo.ListSarTableMappings(ctx, exec, orgId)
	if err != nil {
		return nil, err
	}
	effective := core.EffectiveTableMappings(dm, stored)
	out := make([]MappingTable, 0, len(effective))
	for _, name := range slices.Sorted(maps.Keys(effective)) {
		t := effective[name]
		mt := MappingTable{Table: name, ItemKind: t.ItemKind, Customized: t.Customized, Fields: []MappingField{}}
		for _, field := range slices.Sorted(maps.Keys(t.Fields)) {
			mt.Fields = append(mt.Fields, MappingField{Field: field, ItemKind: t.Fields[field].ItemKind, FactPath: t.Fields[field].FactPath})
		}
		out = append(out, mt)
	}
	return out, nil
}

// PutDataModelMappings stores the mapping of the given tables (the other tables
// are left as they are), all or nothing. A mapping is valid when its table and
// fields exist, its item kind and each fact exist in at least one format, and
// no two fields feed the same fact.
func (uc *Usecase) PutDataModelMappings(ctx context.Context, tables []MappingTable) ([]MappingTable, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	dm, err := uc.dataModelReader.GetDataModel(ctx, orgId, models.DataModelReadOptions{}, true)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read the data model")
	}
	kinds, targets := formatTargets()
	seenTable := map[string]bool{}
	stored := make([]models.SarTableMapping, 0, len(tables))
	for _, t := range tables {
		table, ok := dm.Tables[t.Table]
		if !ok {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "unknown table %s", t.Table)
		}
		if seenTable[t.Table] {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "table %s given twice", t.Table)
		}
		seenTable[t.Table] = true
		if t.ItemKind != "" && !kinds[t.ItemKind] {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"table %s: %s is not a kind of item of any format", t.Table, t.ItemKind)
		}
		if t.ItemKind == "" && len(t.Fields) > 0 {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"table %s: a table that is context only maps no field", t.Table)
		}
		m := models.SarTableMapping{TableName: t.Table, ItemKind: t.ItemKind, Fields: make([]models.SarFieldMapping, 0, len(t.Fields))}
		seenField, seenTarget := map[string]bool{}, map[core.FactTarget]bool{}
		for _, f := range t.Fields {
			if fd, exists := table.Fields[f.Field]; !exists || fd.Archived {
				return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "unknown field %s.%s", t.Table, f.Field)
			}
			target := core.FactTarget{ItemKind: f.ItemKind, FactPath: f.FactPath}
			if !targets[target] {
				return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
					"field %s.%s: %s of %s is not a fact of any format", t.Table, f.Field, f.FactPath, f.ItemKind)
			}
			if seenField[f.Field] || seenTarget[target] {
				return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
					"table %s: field %s or fact %s given twice", t.Table, f.Field, f.FactPath)
			}
			seenField[f.Field], seenTarget[target] = true, true
			m.Fields = append(m.Fields, models.SarFieldMapping{FieldName: f.Field, ItemKind: f.ItemKind, FactPath: f.FactPath})
		}
		stored = append(stored, m)
	}
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		for _, m := range stored {
			if err := uc.mappingsRepo.ReplaceSarTableMapping(ctx, tx, orgId, m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return uc.GetDataModelMappings(ctx)
}

// DeleteDataModelMapping removes the customized mapping of a table: it uses the
// default again.
func (uc *Usecase) DeleteDataModelMapping(ctx context.Context, table string) ([]MappingTable, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	if err := uc.mappingsRepo.DeleteSarTableMapping(ctx, uc.executorFactory.NewExecutor(), orgId, table); err != nil {
		return nil, err
	}
	return uc.GetDataModelMappings(ctx)
}

// formatTargets returns the kinds of item and the facts the registered formats
// offer.
func formatTargets() (kinds map[string]bool, targets map[core.FactTarget]bool) {
	kinds, targets = map[string]bool{}, map[core.FactTarget]bool{}
	for _, f := range formats.List() {
		spec := f.Spec()
		for _, k := range spec.ObjectItemKinds() {
			kinds[k] = true
		}
		for _, t := range spec.MappableTargets() {
			targets[t.Target] = true
		}
	}
	return kinds, targets
}
