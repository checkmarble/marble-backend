package repositories

import (
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories/dbmodels"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// sarOneCurrentPerCaseIndex keeps at most one Pending or In review SAR per case.
const sarOneCurrentPerCaseIndex = "sar_declarations_one_current_per_case"

func marshalNullableJSON[T any](v *T) (any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func marshalJSONSlice[T any](s []T) (json.RawMessage, error) {
	if s == nil {
		s = []T{}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func timeOrNow(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t
}

// CreateSarDeclaration inserts a Pending declaration. A second current SAR on
// the case (the unique index) is models.SarCodeCurrentExists.
func (repo *MarbleDbRepository) CreateSarDeclaration(ctx context.Context, exec Executor, d models.SarDeclaration) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	status := cmp.Or(d.Status, models.SarStatusPending)
	scVal, err := marshalNullableJSON(d.StructuredContext)
	if err != nil {
		return errors.Wrap(err, "cannot marshal sar structured_context")
	}
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_DECLARATIONS).
		Columns(
			"id", "organization_id", "case_id", "format_key",
			"document", "analysis", "extra_info", "created_by", "status",
			"structured_context", "complement_of", "complement_of_receipt_reference",
		).
		Values(
			d.Id, d.OrganizationId, d.CaseId, d.FormatKey,
			json.RawMessage(d.Document), d.Analysis, d.ExtraInfo, d.CreatedBy, string(status),
			scVal, d.ComplementOf, d.ComplementOfReceiptReference,
		)
	err = ExecBuilder(ctx, exec, query)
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

// versionedSarUpdateQuery bumps the version of a declaration, only if it is
// still at expectedVersion, and returns the new version.
func versionedSarUpdateQuery(id uuid.UUID, expectedVersion int) squirrel.UpdateBuilder {
	return NewQueryBuilder().
		Update(dbmodels.TABLE_SAR_DECLARATIONS).
		Set("version", squirrel.Expr("version + 1")).
		Set("updated_at", squirrel.Expr("now()")).
		Where("id = ?", id).
		Where("version = ?", expectedVersion).
		Suffix("RETURNING version")
}

// execVersionedSarUpdate runs a versionedSarUpdateQuery: no row returned means
// the version moved, models.ErrSarVersionConflict.
func execVersionedSarUpdate(ctx context.Context, exec Executor, query squirrel.UpdateBuilder) (int, error) {
	newVersion, err := SqlToOptionalRow(ctx, exec, query, pgx.RowTo[int])
	if err != nil {
		return 0, err
	}
	if newVersion == nil {
		return 0, models.ErrSarVersionConflict
	}
	return *newVersion, nil
}

func updateSarDeclarationDocumentQuery(
	id uuid.UUID, expectedVersion int, document []byte, analysis, extraInfo string,
) squirrel.UpdateBuilder {
	return versionedSarUpdateQuery(id, expectedVersion).
		Set("document", json.RawMessage(document)).
		Set("analysis", analysis).
		Set("extra_info", extraInfo)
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
	return execVersionedSarUpdate(ctx, exec, query)
}

// UpdateSarDeclarationStructuredContext updates the declaration document,
// analysis/extra_info and structured_context atomically under an optimistic
// version lock.
func (repo *MarbleDbRepository) UpdateSarDeclarationStructuredContext(
	ctx context.Context, exec Executor, id uuid.UUID, expectedVersion int,
	document []byte, analysis, extraInfo string, sc *models.SarStructuredContext,
) (int, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return 0, err
	}
	scVal, err := marshalNullableJSON(sc)
	if err != nil {
		return 0, errors.Wrap(err, "cannot marshal sar structured_context")
	}
	query := updateSarDeclarationDocumentQuery(id, expectedVersion, document, analysis, extraInfo).
		Set("structured_context", scVal)
	return execVersionedSarUpdate(ctx, exec, query)
}

// BumpSarDeclarationVersion increments the declaration version under an
// optimistic lock (used when linked documents change so existing exports are
// flagged as stale).
func (repo *MarbleDbRepository) BumpSarDeclarationVersion(
	ctx context.Context, exec Executor, id uuid.UUID, expectedVersion int,
) (int, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return 0, err
	}
	return execVersionedSarUpdate(ctx, exec, versionedSarUpdateQuery(id, expectedVersion))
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
	query := NewQueryBuilder().
		Update(dbmodels.TABLE_SAR_DECLARATIONS).
		Set("status", string(d.Status)).
		Set("submitted_at", d.SubmittedAt).
		Set("submitted_by", d.SubmittedBy).
		Set("cancelled_at", d.CancelledAt).
		Set("cancelled_by", d.CancelledBy).
		Set("cancel_reason", d.CancelReason).
		Set("updated_at", squirrel.Expr("now()")).
		Where(squirrel.Eq{"id": d.Id})
	if f := d.Filing; f != nil {
		query = query.
			Set("filed_export_id", f.ExportId).
			Set("receipt_reference", f.ReceiptReference).
			Set("filed_at", f.FiledAt).
			Set("filed_by", f.FiledBy).
			Set("filing_recorded_at", f.RecordedAt).
			Set("acknowledgment_id", f.AcknowledgmentId)
	}
	err := ExecBuilder(ctx, exec, query)
	if err != nil {
		if IsUniqueViolationErrorOf(err, sarOneCurrentPerCaseIndex) {
			return models.ErrSarCurrentExists
		}
		return err
	}
	createdAt := timeOrNow(t.CreatedAt)
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_TRANSITIONS).
		Columns("id", "declaration_id", "action", "from_status", "to_status", "actor_id", "note", "export_id", "created_at").
		Values(t.Id, t.DeclarationId, string(t.Action), string(t.FromStatus), string(t.ToStatus),
			t.ActorId, t.Note, t.ExportId, createdAt))
}

// CreateSarAcknowledgment records an uploaded acknowledgment of receipt.
func (repo *MarbleDbRepository) CreateSarAcknowledgment(ctx context.Context, exec Executor, a models.SarAcknowledgment) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_ACKNOWLEDGMENTS).
		Columns("id", "declaration_id", "file_name", "content_type", "size", "file_reference", "created_by", "created_at").
		Values(a.Id, a.DeclarationId, a.FileName, a.ContentType, a.Size, a.FileReference, a.CreatedBy,
			timeOrNow(a.CreatedAt)))
}

func (repo *MarbleDbRepository) GetSarAcknowledgment(ctx context.Context, exec Executor, id uuid.UUID) (models.SarAcknowledgment, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return models.SarAcknowledgment{}, err
	}
	return SqlToModel(ctx, exec, NewQueryBuilder().
		Select(dbmodels.SarAcknowledgmentColumns...).
		From(dbmodels.TABLE_SAR_ACKNOWLEDGMENTS).
		Where(squirrel.Eq{"id": id}),
		dbmodels.AdaptSarAcknowledgment)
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

// UpdateSarDeclarationNarrative stores the narrative the Case Agent drafted at
// the given time, with the structured context that holds it as its Analysis
// section. It does not change the document version (the document write that
// goes with it does).
func (repo *MarbleDbRepository) UpdateSarDeclarationNarrative(
	ctx context.Context, exec Executor, id uuid.UUID, narrative string,
	sc models.SarStructuredContext, at time.Time,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	scVal, err := marshalNullableJSON(&sc)
	if err != nil {
		return errors.Wrap(err, "cannot marshal sar structured_context")
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Update(dbmodels.TABLE_SAR_DECLARATIONS).
		Set("narrative_draft", narrative).
		Set("narrative_drafted_at", at).
		Set("structured_context", scVal).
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
	q, err := createSarDeclarationExportQuery(e)
	if err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, q)
}

// createSarDeclarationExportQuery inserts e with its own CreatedAt (now when
// zero), so that the export returned to the caller and the stored row share
// their date.
func createSarDeclarationExportQuery(e models.SarDeclarationExport) (squirrel.InsertBuilder, error) {
	createdAt := timeOrNow(e.CreatedAt)
	rawDocs, err := marshalJSONSlice(e.Documents)
	if err != nil {
		return squirrel.InsertBuilder{}, errors.Wrap(err, "cannot marshal sar export documents")
	}
	rawArtifacts, err := marshalJSONSlice(e.Artifacts)
	if err != nil {
		return squirrel.InsertBuilder{}, errors.Wrap(err, "cannot marshal sar export artifacts")
	}
	return NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_DECLARATION_EXPORTS).
		Columns(
			"id", "declaration_id", "declaration_version", "document",
			"file_reference", "sha256", "created_by", "created_at",
			"documents", "artifacts",
		).
		Values(
			e.Id, e.DeclarationId, e.DeclarationVersion, json.RawMessage(e.Document),
			e.FileReference, e.Sha256, e.CreatedBy, createdAt,
			rawDocs, rawArtifacts,
		), nil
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

// GetLatestSarDeclarationExportMeta returns the latest export's version and
// frozen document metadata without loading the full document JSONB snapshot.
func (repo *MarbleDbRepository) GetLatestSarDeclarationExportMeta(
	ctx context.Context, exec Executor, declarationId uuid.UUID,
) (*models.SarDeclarationExport, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	query := NewQueryBuilder().
		Select(dbmodels.SarDeclarationExportMetaColumns...).
		From(dbmodels.TABLE_SAR_DECLARATION_EXPORTS).
		Where(squirrel.Eq{"declaration_id": declarationId}).
		OrderBy("created_at DESC", "id DESC").
		Limit(1)
	return SqlToOptionalModel(ctx, exec, query, dbmodels.AdaptSarDeclarationExportMeta)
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

// ListSarTableMappings returns the organization's customized mappings, by table,
// read in one statement so table and field rows come from the same snapshot.
func (repo *MarbleDbRepository) ListSarTableMappings(
	ctx context.Context, exec Executor, organizationId uuid.UUID,
) ([]models.SarTableMapping, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	query := NewQueryBuilder().
		Select("t.table_name", "t.item_kind", "f.field_name", "f.item_kind", "f.fact_path").
		From(dbmodels.TABLE_SAR_TABLE_MAPPINGS+" t").
		LeftJoin(dbmodels.TABLE_SAR_FIELD_MAPPINGS+" f ON f.organization_id = t.organization_id AND f.table_name = t.table_name").
		Where(squirrel.Eq{"t.organization_id": organizationId}).
		OrderBy("t.table_name ASC", "f.field_name ASC")
	tables := make([]models.SarTableMapping, 0)
	byTable := make(map[string]int)
	err := ForEachRow(ctx, exec, query, func(row pgx.CollectableRow) error {
		var tableName, tableKind string
		var fieldName, fieldKind, factPath *string
		if err := row.Scan(&tableName, &tableKind, &fieldName, &fieldKind, &factPath); err != nil {
			return err
		}
		idx, ok := byTable[tableName]
		if !ok {
			idx = len(tables)
			byTable[tableName] = idx
			tables = append(tables, models.SarTableMapping{
				TableName:  tableName,
				ItemKind:   tableKind,
				Customized: true,
				Fields:     []models.SarFieldMapping{},
			})
		}
		if fieldName != nil && fieldKind != nil && factPath != nil {
			tables[idx].Fields = append(tables[idx].Fields, models.SarFieldMapping{
				FieldName: *fieldName,
				ItemKind:  *fieldKind,
				FactPath:  *factPath,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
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

func (repo *MarbleDbRepository) ListSarDeclarationDocuments(
	ctx context.Context, exec Executor, declarationId uuid.UUID,
) ([]models.SarDeclarationDocument, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	return SqlToListOfModels(ctx, exec, NewQueryBuilder().
		Select(dbmodels.SarDeclarationDocumentColumns...).
		From(dbmodels.TABLE_SAR_DOCUMENTS).
		Where(squirrel.Eq{"declaration_id": declarationId}).
		OrderBy("created_at ASC", "case_file_id ASC"),
		dbmodels.AdaptSarDeclarationDocument)
}

func (repo *MarbleDbRepository) CountSarDeclarationDocuments(
	ctx context.Context, exec Executor, declarationId uuid.UUID,
) (int, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return 0, err
	}
	query := NewQueryBuilder().
		Select("count(*)").
		From(dbmodels.TABLE_SAR_DOCUMENTS).
		Where(squirrel.Eq{"declaration_id": declarationId})
	return SqlToRow(ctx, exec, query, pgx.RowTo[int])
}

func (repo *MarbleDbRepository) UpsertSarDeclarationDocument(
	ctx context.Context, exec Executor, doc models.SarDeclarationDocument,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	idDetails, err := marshalNullableJSON(doc.IdentityDetails)
	if err != nil {
		return errors.Wrap(err, "cannot marshal sar document identity_details")
	}
	var mode *string
	if doc.DeliveryMode != nil {
		mode = utils.Ptr(string(*doc.DeliveryMode))
	}
	source := string(cmp.Or(doc.Source, models.SarDocumentSourceCaseFile))
	now := timeOrNow(doc.UpdatedAt)
	createdAt := doc.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	}
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_DOCUMENTS).
		Columns(
			"declaration_id", "case_file_id", "mime_type", "size",
			"source", "source_label", "delivery_mode", "attachment_type",
			"label", "identity_details", "created_at", "updated_at",
		).
		Values(
			doc.DeclarationId, doc.CaseFileId, doc.MimeType, doc.Size,
			source, doc.SourceLabel, mode, doc.AttachmentType,
			doc.Label, idDetails, createdAt, now,
		).
		Suffix(`ON CONFLICT (declaration_id, case_file_id) DO UPDATE SET
			mime_type = EXCLUDED.mime_type,
			size = EXCLUDED.size,
			source = EXCLUDED.source,
			source_label = EXCLUDED.source_label,
			delivery_mode = EXCLUDED.delivery_mode,
			attachment_type = EXCLUDED.attachment_type,
			label = EXCLUDED.label,
			identity_details = EXCLUDED.identity_details,
			updated_at = EXCLUDED.updated_at`)
	return ExecBuilder(ctx, exec, query)
}

func (repo *MarbleDbRepository) DeleteSarDeclarationDocument(
	ctx context.Context, exec Executor, declarationId, caseFileId uuid.UUID,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	return ExecBuilder(ctx, exec, NewQueryBuilder().
		Delete(dbmodels.TABLE_SAR_DOCUMENTS).
		Where(squirrel.Eq{"declaration_id": declarationId, "case_file_id": caseFileId}))
}

func (repo *MarbleDbRepository) ListSarConfidenceRatings(
	ctx context.Context, exec Executor, declarationId uuid.UUID,
) ([]models.SarConfidenceRating, error) {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return nil, err
	}
	return SqlToListOfModels(ctx, exec, NewQueryBuilder().
		Select(dbmodels.SarConfidenceRatingColumns...).
		From(dbmodels.TABLE_SAR_CONFIDENCE_RATINGS).
		Where(squirrel.Eq{"declaration_id": declarationId}).
		OrderBy("section_key ASC", "role ASC"),
		dbmodels.AdaptSarConfidenceRating)
}

func (repo *MarbleDbRepository) UpsertSarConfidenceRating(
	ctx context.Context, exec Executor, r models.SarConfidenceRating,
) error {
	if err := validateMarbleDbExecutor(exec); err != nil {
		return err
	}
	updatedAt := timeOrNow(r.UpdatedAt)
	query := NewQueryBuilder().
		Insert(dbmodels.TABLE_SAR_CONFIDENCE_RATINGS).
		Columns("declaration_id", "section_key", "role", "user_id", "rating", "note", "updated_at", "content_hash").
		Values(r.DeclarationId, r.SectionKey, string(r.Role), r.UserId, string(r.Rating), r.Note, updatedAt, r.ContentHash).
		Suffix(`ON CONFLICT (declaration_id, section_key, role) DO UPDATE SET
			user_id = EXCLUDED.user_id,
			rating = EXCLUDED.rating,
			note = EXCLUDED.note,
			updated_at = EXCLUDED.updated_at,
			content_hash = EXCLUDED.content_hash`)
	return ExecBuilder(ctx, exec, query)
}
