package dbmodels

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

const (
	TABLE_SAR_DECLARATIONS        = "sar_declarations"
	TABLE_SAR_ORG_FORMAT_SETTINGS = "sar_org_format_settings"
	TABLE_SAR_DECLARATION_EXPORTS = "sar_declaration_exports"
	TABLE_SAR_TABLE_MAPPINGS      = "sar_table_mappings"
	TABLE_SAR_FIELD_MAPPINGS      = "sar_field_mappings"
	TABLE_SAR_TRANSITIONS         = "sar_declaration_transitions"
)

type DBSarDeclaration struct {
	Id             uuid.UUID       `db:"id"`
	OrganizationId uuid.UUID       `db:"organization_id"`
	CaseId         uuid.UUID       `db:"case_id"`
	FormatKey      string          `db:"format_key"`
	Document       json.RawMessage `db:"document"`
	Version        int             `db:"version"`
	Analysis       string          `db:"analysis"`
	ExtraInfo      string          `db:"extra_info"`
	NarrativeDraft string          `db:"narrative_draft"`
	// NarrativeDraftedAt is null until the Case Agent drafted a narrative.
	NarrativeDraftedAt *time.Time `db:"narrative_drafted_at"`
	CreatedBy          *uuid.UUID `db:"created_by"`
	CreatedAt          time.Time  `db:"created_at"`
	UpdatedAt          time.Time  `db:"updated_at"`
	Status             string     `db:"status"`
	SubmittedAt        *time.Time `db:"submitted_at"`
	SubmittedBy        *uuid.UUID `db:"submitted_by"`
	CancelledAt        *time.Time `db:"cancelled_at"`
	CancelledBy        *uuid.UUID `db:"cancelled_by"`
	CancelReason       *string    `db:"cancel_reason"`
}

var SarDeclarationColumns = utils.ColumnList[DBSarDeclaration]()

func AdaptSarDeclaration(db DBSarDeclaration) (models.SarDeclaration, error) {
	return models.SarDeclaration{
		Id:             db.Id,
		OrganizationId: db.OrganizationId,
		CaseId:         db.CaseId,
		FormatKey:      db.FormatKey,
		Document:       db.Document,
		Version:        db.Version,
		Analysis:       db.Analysis,
		ExtraInfo:      db.ExtraInfo,
		NarrativeDraft: db.NarrativeDraft, NarrativeDraftedAt: db.NarrativeDraftedAt,
		CreatedBy:    db.CreatedBy,
		CreatedAt:    db.CreatedAt,
		UpdatedAt:    db.UpdatedAt,
		Status:       models.SarDeclarationStatus(db.Status),
		SubmittedAt:  db.SubmittedAt,
		SubmittedBy:  db.SubmittedBy,
		CancelledAt:  db.CancelledAt,
		CancelledBy:  db.CancelledBy,
		CancelReason: db.CancelReason,
	}, nil
}

type DBSarDeclarationTransition struct {
	Id            uuid.UUID  `db:"id"`
	DeclarationId uuid.UUID  `db:"declaration_id"`
	Action        string     `db:"action"`
	FromStatus    string     `db:"from_status"`
	ToStatus      string     `db:"to_status"`
	ActorId       *uuid.UUID `db:"actor_id"`
	Note          string     `db:"note"`
	ExportId      *uuid.UUID `db:"export_id"`
	CreatedAt     time.Time  `db:"created_at"`
}

var SarDeclarationTransitionColumns = utils.ColumnList[DBSarDeclarationTransition]()

func AdaptSarDeclarationTransition(db DBSarDeclarationTransition) (models.SarDeclarationTransition, error) {
	return models.SarDeclarationTransition{
		Id:            db.Id,
		DeclarationId: db.DeclarationId,
		Action:        models.SarDeclarationAction(db.Action),
		FromStatus:    models.SarDeclarationStatus(db.FromStatus),
		ToStatus:      models.SarDeclarationStatus(db.ToStatus),
		ActorId:       db.ActorId,
		Note:          db.Note,
		ExportId:      db.ExportId,
		CreatedAt:     db.CreatedAt,
	}, nil
}

type DBSarOrgFormatSettings struct {
	OrganizationId uuid.UUID       `db:"organization_id"`
	FormatFamily   string          `db:"format_family"`
	Values         json.RawMessage `db:"values"`
	UpdatedAt      time.Time       `db:"updated_at"`
}

// "values" is a SQL keyword: columns are escaped.
var SarOrgFormatSettingsColumns = utils.EscapedColumnList[DBSarOrgFormatSettings]()

func AdaptSarOrgFormatSettings(db DBSarOrgFormatSettings) (models.SarOrgFormatSettings, error) {
	values := map[string]string{}
	if err := json.Unmarshal(db.Values, &values); err != nil {
		return models.SarOrgFormatSettings{}, errors.Wrap(err, "invalid sar org format settings values")
	}
	return models.SarOrgFormatSettings{
		OrganizationId: db.OrganizationId,
		FormatFamily:   db.FormatFamily,
		Values:         values,
		UpdatedAt:      db.UpdatedAt,
	}, nil
}

type DBSarDeclarationExport struct {
	Id                 uuid.UUID       `db:"id"`
	DeclarationId      uuid.UUID       `db:"declaration_id"`
	DeclarationVersion int             `db:"declaration_version"`
	Document           json.RawMessage `db:"document"`
	FileReference      string          `db:"file_reference"`
	Sha256             string          `db:"sha256"`
	CreatedBy          *uuid.UUID      `db:"created_by"`
	CreatedAt          time.Time       `db:"created_at"`
}

var SarDeclarationExportColumns = utils.ColumnList[DBSarDeclarationExport]()

func AdaptSarDeclarationExport(db DBSarDeclarationExport) (models.SarDeclarationExport, error) {
	return models.SarDeclarationExport{
		Id:                 db.Id,
		DeclarationId:      db.DeclarationId,
		DeclarationVersion: db.DeclarationVersion,
		Document:           db.Document,
		FileReference:      db.FileReference,
		Sha256:             db.Sha256,
		CreatedBy:          db.CreatedBy,
		CreatedAt:          db.CreatedAt,
	}, nil
}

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
