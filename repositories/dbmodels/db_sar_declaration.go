package dbmodels

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
)

const (
	TABLE_SAR_DECLARATIONS        = "sar_declarations"
	TABLE_SAR_ORG_FORMAT_SETTINGS = "sar_org_format_settings"
	TABLE_SAR_DECLARATION_EXPORTS = "sar_declaration_exports"
	TABLE_SAR_TRANSITIONS         = "sar_declaration_transitions"
	TABLE_SAR_ACKNOWLEDGMENTS     = "sar_declaration_acknowledgments"
)

type DBSarDeclaration struct {
	Id                uuid.UUID       `db:"id"`
	OrganizationId    uuid.UUID       `db:"organization_id"`
	CaseId            uuid.UUID       `db:"case_id"`
	FormatKey         string          `db:"format_key"`
	Document          json.RawMessage `db:"document"`
	Version           int             `db:"version"`
	CreatedBy         *uuid.UUID      `db:"created_by"`
	CreatedAt         time.Time       `db:"created_at"`
	UpdatedAt         time.Time       `db:"updated_at"`
	Status            string          `db:"status"`
	CancelledAt       *time.Time      `db:"cancelled_at"`
	CancelReason      *string         `db:"cancel_reason"`
	StructuredContext json.RawMessage `db:"structured_context"`
	// The filing columns are all set once the SAR is filed, all null before.
	FiledExportId    *uuid.UUID `db:"filed_export_id"`
	ReceiptReference *string    `db:"receipt_reference"`
	FiledAt          *time.Time `db:"filed_at"`
	AcknowledgmentId *uuid.UUID `db:"acknowledgment_id"`
}

var SarDeclarationColumns = utils.ColumnList[DBSarDeclaration]()

// unmarshalNullableJSON decodes a nullable JSON column: SQL or JSON null is nil.
func unmarshalNullableJSON[T any](raw json.RawMessage) (*T, error) {
	if pure_utils.NormalizeNullJSON(raw) == nil {
		return nil, nil
	}
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

func AdaptSarDeclaration(db DBSarDeclaration) (models.SarDeclaration, error) {
	sc, err := unmarshalNullableJSON[models.SarStructuredContext](db.StructuredContext)
	if err != nil {
		return models.SarDeclaration{}, errors.Wrap(err, "invalid sar structured_context")
	}
	var filing *models.SarFiling
	if db.FiledExportId != nil && db.ReceiptReference != nil && db.FiledAt != nil {
		filing = &models.SarFiling{
			ExportId:         *db.FiledExportId,
			ReceiptReference: *db.ReceiptReference,
			FiledAt:          *db.FiledAt,
			AcknowledgmentId: db.AcknowledgmentId,
		}
	}
	return models.SarDeclaration{
		Id:                db.Id,
		OrganizationId:    db.OrganizationId,
		CaseId:            db.CaseId,
		FormatKey:         db.FormatKey,
		Document:          db.Document,
		Version:           db.Version,
		CreatedBy:         db.CreatedBy,
		CreatedAt:         db.CreatedAt,
		UpdatedAt:         db.UpdatedAt,
		Status:            models.SarDeclarationStatus(db.Status),
		CancelledAt:       db.CancelledAt,
		CancelReason:      db.CancelReason,
		StructuredContext: sc,
		Filing:            filing,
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

type DBSarDeclarationExportMeta struct {
	Id                 uuid.UUID `db:"id"`
	DeclarationId      uuid.UUID `db:"declaration_id"`
	DeclarationVersion int       `db:"declaration_version"`
	CreatedAt          time.Time `db:"created_at"`
}

var SarDeclarationExportMetaColumns = utils.ColumnList[DBSarDeclarationExportMeta]()

func AdaptSarDeclarationExportMeta(db DBSarDeclarationExportMeta) (models.SarDeclarationExport, error) {
	return models.SarDeclarationExport{
		Id:                 db.Id,
		DeclarationId:      db.DeclarationId,
		DeclarationVersion: db.DeclarationVersion,
		CreatedAt:          db.CreatedAt,
	}, nil
}

type DBSarAcknowledgment struct {
	Id            uuid.UUID  `db:"id"`
	DeclarationId uuid.UUID  `db:"declaration_id"`
	FileName      string     `db:"file_name"`
	ContentType   string     `db:"content_type"`
	Size          int64      `db:"size"`
	FileReference string     `db:"file_reference"`
	CreatedBy     *uuid.UUID `db:"created_by"`
	CreatedAt     time.Time  `db:"created_at"`
}

var SarAcknowledgmentColumns = utils.ColumnList[DBSarAcknowledgment]()

func AdaptSarAcknowledgment(db DBSarAcknowledgment) (models.SarAcknowledgment, error) {
	return models.SarAcknowledgment(db), nil
}
