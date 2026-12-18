package sargen

import (
	"context"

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

// GetDataModelMappings returns the effective mapping of every table of the
// organization's data model, ordered by table name.
func (uc *Usecase) GetDataModelMappings(ctx context.Context) ([]models.SarTableMapping, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	dm, err := uc.dataModelReader.GetDataModel(ctx, orgId, models.DataModelReadOptions{}, true)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read the data model")
	}
	return uc.effectiveMappings(ctx, orgId, dm)
}

// GetFieldSuggestions returns the values the organization's data-model mappings
// read, in the frozen snapshots of the selection, for the fields of the
// document's items (core.MappingSuggestions). The frontend offers them as
// possible answers; nothing is written.
func (uc *Usecase) GetFieldSuggestions(ctx context.Context, id uuid.UUID) ([]core.Suggestion, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return nil, err
	}
	format, err := uc.formatOf(d)
	if err != nil {
		return nil, err
	}
	doc, err := decodeDocument(d.Document)
	if err != nil {
		return nil, err
	}
	selection, err := uc.selectionRepo.ListSarSelection(ctx, exec, d.Id)
	if err != nil {
		return nil, err
	}
	dm, err := uc.dataModelReader.GetDataModel(ctx, d.OrganizationId, models.DataModelReadOptions{}, true)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read the data model")
	}
	tables, err := uc.effectiveMappings(ctx, d.OrganizationId, dm)
	if err != nil {
		return nil, err
	}
	snapshots := make(map[core.ObjectRef]map[string]any, len(selection))
	for _, o := range selection {
		snapshots[rowRef(o)] = o.Snapshot
	}
	return core.MappingSuggestions(format.Spec(), doc, snapshots, core.MappingsOf(tables)), nil
}

func (uc *Usecase) effectiveMappings(ctx context.Context, orgId uuid.UUID, dm models.DataModel) ([]models.SarTableMapping, error) {
	stored, err := uc.mappingsRepo.ListSarTableMappings(ctx, uc.executorFactory.NewExecutor(), orgId)
	if err != nil {
		return nil, err
	}
	return core.EffectiveTableMappings(dm, stored), nil
}

func (uc *Usecase) checkDataModelWrite(orgId uuid.UUID) error {
	if uc.enforceDataModelSecurity == nil {
		return models.NewSarError(models.ForbiddenError, models.SarCodeForbidden, "data model write permission check is not configured")
	}
	return uc.enforceDataModelSecurity.WriteDataModel(orgId)
}

// PutDataModelMappings stores the mapping of the given tables (the other tables
// are left as they are), all or nothing. A mapping is valid when its table and
// fields exist, its item kind and each fact exist in at least one format, and
// no two fields feed the same fact.
func (uc *Usecase) PutDataModelMappings(ctx context.Context, tables []models.SarTableMapping) ([]models.SarTableMapping, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	if err := uc.checkDataModelWrite(orgId); err != nil {
		return nil, err
	}
	dm, err := uc.dataModelReader.GetDataModel(ctx, orgId, models.DataModelReadOptions{}, true)
	if err != nil {
		return nil, errors.Wrap(err, "cannot read the data model")
	}
	kinds, targets := formatTargets()
	seenTable := map[string]bool{}
	for _, t := range tables {
		table, ok := dm.Tables[t.TableName]
		if !ok {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "unknown table %s", t.TableName)
		}
		if seenTable[t.TableName] {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "table %s given twice", t.TableName)
		}
		seenTable[t.TableName] = true
		if t.ItemKind != "" && !kinds[t.ItemKind] {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"table %s: %s is not a kind of item of any format", t.TableName, t.ItemKind)
		}
		if t.ItemKind == "" && len(t.Fields) > 0 {
			return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"table %s: a table that is context only maps no field", t.TableName)
		}
		seenField, seenTarget := map[string]bool{}, map[core.FactTarget]bool{}
		for _, f := range t.Fields {
			if fd, exists := table.Fields[f.FieldName]; !exists || fd.Archived {
				return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "unknown field %s.%s", t.TableName, f.FieldName)
			}
			target := core.FactTarget{ItemKind: f.ItemKind, FactPath: f.FactPath}
			if !targets[target] {
				return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
					"field %s.%s: %s of %s is not a fact of any format", t.TableName, f.FieldName, f.FactPath, f.ItemKind)
			}
			if seenField[f.FieldName] || seenTarget[target] {
				return nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
					"table %s: field %s or fact %s given twice", t.TableName, f.FieldName, f.FactPath)
			}
			seenField[f.FieldName], seenTarget[target] = true, true
		}
	}
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		for _, m := range tables {
			if err := uc.mappingsRepo.ReplaceSarTableMapping(ctx, tx, orgId, m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return uc.effectiveMappings(ctx, orgId, dm)
}

// DeleteDataModelMapping removes the customized mapping of a table: it uses the
// default again.
func (uc *Usecase) DeleteDataModelMapping(ctx context.Context, table string) ([]models.SarTableMapping, error) {
	orgId, err := credsOrg(ctx)
	if err != nil {
		return nil, err
	}
	if err := uc.checkDataModelWrite(orgId); err != nil {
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
