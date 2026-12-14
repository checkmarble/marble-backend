package repositories

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// sarOneCurrentPerCaseIndex keeps at most one Pending or In review SAR per case.
const sarOneCurrentPerCaseIndex = "sar_declarations_one_current_per_case"

// CreateSarDeclaration inserts a Pending declaration. A second current SAR on
// the case (the unique index) is models.SarCodeCurrentExists.
func (repo *MarbleDbRepository) CreateSarDeclaration(ctx context.Context, exec Executor, d models.SarDeclaration) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	status := d.Status
	if status == "" {
		status = models.SarStatusPending
	}
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_DECLARATIONS).
		Columns(
			"id", "organization_id", "case_id", "format_key",
			"document", "analysis", "extra_info", "created_by", "status",
		).
		Values(
			d.Id, d.OrganizationId, d.CaseId, d.FormatKey,
			json.RawMessage(d.Document), d.Analysis, d.ExtraInfo, d.CreatedBy, string(status),
		)
	err := ExecBuilder(ctx, exec, query)
	if IsUniqueViolationErrorOf(err, sarOneCurrentPerCaseIndex) {
		return models.ErrSarCurrentExists
	}
	return err
}

func selectSarDeclaration() squirrel.SelectBuilder {
	return NewQueryBuilder().
		Select(dbmodels.SarDeclarationColumns...).
		From(dbmodels.TABLE_SAR_DECLARATIONS)
}

func (repo *MarbleDbRepository) GetSarDeclaration(ctx context.Context, exec Executor, id uuid.UUID) (models.SarDeclaration, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.SarDeclaration{}, err
	}
	query := selectSarDeclaration().Where(squirrel.Eq{"id": id})
	return SqlToModel(ctx, exec, query, dbmodels.AdaptSarDeclaration)
}

func (repo *MarbleDbRepository) GetSarDeclarationForUpdate(ctx context.Context, exec Executor, id uuid.UUID) (models.SarDeclaration, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.SarDeclaration{}, err
	}
	query := selectSarDeclaration().Where(squirrel.Eq{"id": id}).Suffix("FOR UPDATE")
	return SqlToModel(ctx, exec, query, dbmodels.AdaptSarDeclaration)
}

func (repo *MarbleDbRepository) ListSarDeclarationsByCase(ctx context.Context, exec Executor, caseId uuid.UUID) ([]models.SarDeclaration, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	query := selectSarDeclaration().
		Where(squirrel.Eq{"case_id": caseId}).
		OrderBy("created_at ASC", "id ASC")
	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptSarDeclaration)
}

func updateSarDeclarationDocumentQuery(
	id uuid.UUID, expectedVersion int, document []byte, analysis, extraInfo string,
) squirrel.UpdateBuilder {
	return NewQueryBuilder().
		Update(dbmodels.TABLE_SAR_DECLARATIONS).
		Set("document", json.RawMessage(document)).
		Set("analysis", analysis).
		Set("extra_info", extraInfo).
		Set("version", squirrel.Expr("version + 1")).
		Set("updated_at", squirrel.Expr("now()")).
		Where("id = ?", id).
		Where("version = ?", expectedVersion).
		Suffix("RETURNING version")
}

// UpdateSarDeclarationDocument performs an optimistic-concurrency update: it
// only succeeds if the stored version equals expectedVersion, otherwise
// models.ErrSarVersionConflict is returned and nothing is written.
func (repo *MarbleDbRepository) UpdateSarDeclarationDocument(
	ctx context.Context, exec Executor, id uuid.UUID, expectedVersion int,
	document []byte, analysis, extraInfo string,
) (int, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return 0, err
	}
	query := updateSarDeclarationDocumentQuery(id, expectedVersion, document, analysis, extraInfo)
	newVersion, err := SqlToOptionalRow(ctx, exec, query, pgx.RowTo[int])
	if err != nil {
		return 0, err
	}
	if newVersion == nil {
		return 0, models.ErrSarVersionConflict
	}
	return *newVersion, nil
}

// UpdateSarDeclarationStatus moves a declaration to a new life cycle state and
// records the transition. It never changes the document version. A second
// current SAR on the case (the unique index) is
// models.SarCodeCurrentExists.
func (repo *MarbleDbRepository) UpdateSarDeclarationStatus(
	ctx context.Context, exec Executor, d models.SarDeclaration, t models.SarDeclarationTransition,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	err := ExecBuilder(ctx, exec, NewQueryBuilder().
		Update(dbmodels.TABLE_SAR_DECLARATIONS).
		Set("status", string(d.Status)).
		Set("submitted_at", d.SubmittedAt).
		Set("submitted_by", d.SubmittedBy).
		Set("cancelled_at", d.CancelledAt).
		Set("cancelled_by", d.CancelledBy).
		Set("cancel_reason", d.CancelReason).
		Set("updated_at", squirrel.Expr("now()")).
		Where(squirrel.Eq{"id": d.Id}))
	if err != nil {
		if IsUniqueViolationErrorOf(err, sarOneCurrentPerCaseIndex) {
			return models.ErrSarCurrentExists
		}
		return err
	}
	createdAt := t.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_TRANSITIONS).
		Columns("id", "declaration_id", "action", "from_status", "to_status", "actor_id", "note", "export_id", "created_at").
		Values(t.Id, t.DeclarationId, string(t.Action), string(t.FromStatus), string(t.ToStatus),
			t.ActorId, t.Note, t.ExportId, createdAt))
}

// ListSarDeclarationTransitions returns the state changes of a declaration,
// oldest first.
func (repo *MarbleDbRepository) ListSarDeclarationTransitions(
	ctx context.Context, exec Executor, declarationId uuid.UUID,
) ([]models.SarDeclarationTransition, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	return SqlToListOfModels(ctx, exec, NewQueryBuilder().
		Select(dbmodels.SarDeclarationTransitionColumns...).
		From(dbmodels.TABLE_SAR_TRANSITIONS).
		Where(squirrel.Eq{"declaration_id": declarationId}).
		OrderBy("created_at ASC", "id ASC"),
		dbmodels.AdaptSarDeclarationTransition)
}

// UpdateSarDeclarationNarrative stores the narrative the Case Agent drafted. It
// does not change the document version (the document write that goes with it
// does).
func (repo *MarbleDbRepository) UpdateSarDeclarationNarrative(
	ctx context.Context, exec Executor, id uuid.UUID, narrative string,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Update(dbmodels.TABLE_SAR_DECLARATIONS).
		Set("narrative_draft", narrative).
		Set("narrative_drafted_at", squirrel.Expr("now()")).
		Where("id = ?", id))
}

func (repo *MarbleDbRepository) GetSarOrgFormatSettings(
	ctx context.Context, exec Executor, orgId uuid.UUID, family string,
) (*models.SarOrgFormatSettings, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	query := NewQueryBuilder().
		Select(dbmodels.SarOrgFormatSettingsColumns...).
		From(dbmodels.TABLE_SAR_ORG_FORMAT_SETTINGS).
		Where(squirrel.Eq{"organization_id": orgId, "format_family": family})
	return SqlToOptionalModel(ctx, exec, query, dbmodels.AdaptSarOrgFormatSettings)
}

// UpsertSarOrgFormatSettings replaces the whole Values map for (org, family).
func (repo *MarbleDbRepository) UpsertSarOrgFormatSettings(ctx context.Context, exec Executor, s models.SarOrgFormatSettings) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	values := s.Values
	if values == nil {
		values = map[string]string{}
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return errors.Wrap(err, "cannot marshal sar org format settings")
	}
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_ORG_FORMAT_SETTINGS).
		Columns("organization_id", "format_family", `"values"`).
		Values(s.OrganizationId, s.FormatFamily, json.RawMessage(raw)).
		Suffix(`ON CONFLICT (organization_id, format_family) DO UPDATE SET "values" = EXCLUDED."values", updated_at = now()`)
	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) CreateSarDeclarationExport(ctx context.Context, exec Executor, e models.SarDeclarationExport) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, createSarDeclarationExportQuery(e))
}

// createSarDeclarationExportQuery inserts e with its own CreatedAt (now when
// zero), so that the export returned to the caller and the stored row share
// their date.
func createSarDeclarationExportQuery(e models.SarDeclarationExport) squirrel.InsertBuilder {
	createdAt := e.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_DECLARATION_EXPORTS).
		Columns(
			"id", "declaration_id", "declaration_version", "document",
			"file_reference", "sha256", "created_by", "created_at",
		).
		Values(
			e.Id, e.DeclarationId, e.DeclarationVersion, json.RawMessage(e.Document),
			e.FileReference, e.Sha256, e.CreatedBy, createdAt,
		)
}

func (repo *MarbleDbRepository) GetSarDeclarationExport(ctx context.Context, exec Executor, id uuid.UUID) (models.SarDeclarationExport, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.SarDeclarationExport{}, err
	}
	query := NewQueryBuilder().
		Select(dbmodels.SarDeclarationExportColumns...).
		From(dbmodels.TABLE_SAR_DECLARATION_EXPORTS).
		Where(squirrel.Eq{"id": id})
	return SqlToModel(ctx, exec, query, dbmodels.AdaptSarDeclarationExport)
}

func (repo *MarbleDbRepository) ListSarDeclarationExports(ctx context.Context, exec Executor, declarationId uuid.UUID) ([]models.SarDeclarationExport, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	query := NewQueryBuilder().
		Select(dbmodels.SarDeclarationExportColumns...).
		From(dbmodels.TABLE_SAR_DECLARATION_EXPORTS).
		Where(squirrel.Eq{"declaration_id": declarationId}).
		OrderBy("created_at DESC", "id DESC")
	return SqlToListOfModels(ctx, exec, query, dbmodels.AdaptSarDeclarationExport)
}

// GetSarDeclarationExportsSummary returns the number of exports of a
// declaration and the date of the latest one (nil when none), without loading
// any document.
func (repo *MarbleDbRepository) GetSarDeclarationExportsSummary(
	ctx context.Context, exec Executor, declarationId uuid.UUID,
) (int, *time.Time, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return 0, nil, err
	}
	query := NewQueryBuilder().
		Select("count(*)", "max(created_at)").
		From(dbmodels.TABLE_SAR_DECLARATION_EXPORTS).
		Where(squirrel.Eq{"declaration_id": declarationId})
	sql, args, err := query.ToSql()
	if err != nil {
		return 0, nil, errors.Wrap(err, "cannot build sar export summary query")
	}
	var count int
	var lastAt *time.Time
	if err := exec.QueryRow(ctx, sql, args...).Scan(&count, &lastAt); err != nil {
		return 0, nil, errors.Wrap(err, "cannot read sar export summary")
	}
	return count, lastAt, nil
}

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
			return models.SarTableMapping{TableName: db.TableName, ItemKind: db.ItemKind, Customized: true, Fields: []models.SarFieldMapping{}}, nil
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
