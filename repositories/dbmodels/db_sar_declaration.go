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
	TABLE_SAR_TABLE_MAPPINGS      = "sar_table_mappings"
	TABLE_SAR_FIELD_MAPPINGS      = "sar_field_mappings"
	TABLE_SAR_TRANSITIONS         = "sar_declaration_transitions"
	TABLE_SAR_DOCUMENTS           = "sar_declaration_documents"
	TABLE_SAR_CONFIDENCE_RATINGS  = "sar_confidence_ratings"
	TABLE_SAR_ACKNOWLEDGMENTS     = "sar_declaration_acknowledgments"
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
	NarrativeDraftedAt           *time.Time      `db:"narrative_drafted_at"`
	CreatedBy                    *uuid.UUID      `db:"created_by"`
	CreatedAt                    time.Time       `db:"created_at"`
	UpdatedAt                    time.Time       `db:"updated_at"`
	Status                       string          `db:"status"`
	SubmittedAt                  *time.Time      `db:"submitted_at"`
	SubmittedBy                  *uuid.UUID      `db:"submitted_by"`
	CancelledAt                  *time.Time      `db:"cancelled_at"`
	CancelledBy                  *uuid.UUID      `db:"cancelled_by"`
	CancelReason                 *string         `db:"cancel_reason"`
	StructuredContext            json.RawMessage `db:"structured_context"`
	ComplementOf                 *uuid.UUID      `db:"complement_of"`
	ComplementOfReceiptReference *string         `db:"complement_of_receipt_reference"`
	// The filing columns are all set once the SAR is filed, all null before.
	FiledExportId    *uuid.UUID `db:"filed_export_id"`
	ReceiptReference *string    `db:"receipt_reference"`
	FiledAt          *time.Time `db:"filed_at"`
	FiledBy          *uuid.UUID `db:"filed_by"`
	FilingRecordedAt *time.Time `db:"filing_recorded_at"`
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
	if db.FiledExportId != nil && db.ReceiptReference != nil && db.FiledAt != nil &&
		db.FilingRecordedAt != nil && db.AcknowledgmentId != nil {
		filing = &models.SarFiling{
			ExportId:         *db.FiledExportId,
			ReceiptReference: *db.ReceiptReference,
			FiledAt:          *db.FiledAt,
			FiledBy:          db.FiledBy,
			RecordedAt:       *db.FilingRecordedAt,
			AcknowledgmentId: *db.AcknowledgmentId,
		}
	}
	return models.SarDeclaration{
		Id:                           db.Id,
		OrganizationId:               db.OrganizationId,
		CaseId:                       db.CaseId,
		FormatKey:                    db.FormatKey,
		Document:                     db.Document,
		Version:                      db.Version,
		Analysis:                     db.Analysis,
		ExtraInfo:                    db.ExtraInfo,
		NarrativeDraft:               db.NarrativeDraft,
		NarrativeDraftedAt:           db.NarrativeDraftedAt,
		CreatedBy:                    db.CreatedBy,
		CreatedAt:                    db.CreatedAt,
		UpdatedAt:                    db.UpdatedAt,
		Status:                       models.SarDeclarationStatus(db.Status),
		SubmittedAt:                  db.SubmittedAt,
		SubmittedBy:                  db.SubmittedBy,
		CancelledAt:                  db.CancelledAt,
		CancelledBy:                  db.CancelledBy,
		CancelReason:                 db.CancelReason,
		StructuredContext:            sc,
		ComplementOf:                 db.ComplementOf,
		ComplementOfReceiptReference: db.ComplementOfReceiptReference,
		Filing:                       filing,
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
	Documents          json.RawMessage `db:"documents"`
	Artifacts          json.RawMessage `db:"artifacts"`
}

var SarDeclarationExportColumns = utils.ColumnList[DBSarDeclarationExport]()

func AdaptSarDeclarationExport(db DBSarDeclarationExport) (models.SarDeclarationExport, error) {
	docs, err := unmarshalNullableJSON[[]models.SarExportDocument](db.Documents)
	if err != nil {
		return models.SarDeclarationExport{}, errors.Wrap(err, "invalid sar export documents")
	}
	artifacts, err := unmarshalNullableJSON[[]models.SarExportArtifact](db.Artifacts)
	if err != nil {
		return models.SarDeclarationExport{}, errors.Wrap(err, "invalid sar export artifacts")
	}
	return models.SarDeclarationExport{
		Id:                 db.Id,
		DeclarationId:      db.DeclarationId,
		DeclarationVersion: db.DeclarationVersion,
		Document:           db.Document,
		FileReference:      db.FileReference,
		Sha256:             db.Sha256,
		CreatedBy:          db.CreatedBy,
		CreatedAt:          db.CreatedAt,
		Documents:          pure_utils.PtrValueOrDefault(docs, nil),
		Artifacts:          pure_utils.PtrValueOrDefault(artifacts, nil),
	}, nil
}

type DBSarDeclarationExportMeta struct {
	Id                 uuid.UUID       `db:"id"`
	DeclarationId      uuid.UUID       `db:"declaration_id"`
	DeclarationVersion int             `db:"declaration_version"`
	Documents          json.RawMessage `db:"documents"`
	CreatedAt          time.Time       `db:"created_at"`
}

var SarDeclarationExportMetaColumns = utils.ColumnList[DBSarDeclarationExportMeta]()

func AdaptSarDeclarationExportMeta(db DBSarDeclarationExportMeta) (models.SarDeclarationExport, error) {
	docs, err := unmarshalNullableJSON[[]models.SarExportDocument](db.Documents)
	if err != nil {
		return models.SarDeclarationExport{}, errors.Wrap(err, "invalid sar export documents")
	}
	return models.SarDeclarationExport{
		Id:                 db.Id,
		DeclarationId:      db.DeclarationId,
		DeclarationVersion: db.DeclarationVersion,
		Documents:          pure_utils.PtrValueOrDefault(docs, nil),
		CreatedAt:          db.CreatedAt,
	}, nil
}

type DBSarDeclarationDocument struct {
	DeclarationId   uuid.UUID       `db:"declaration_id"`
	CaseFileId      uuid.UUID       `db:"case_file_id"`
	MimeType        string          `db:"mime_type"`
	Size            *int64          `db:"size"`
	Source          string          `db:"source"`
	SourceLabel     *string         `db:"source_label"`
	DeliveryMode    *string         `db:"delivery_mode"`
	AttachmentType  *string         `db:"attachment_type"`
	Label           *string         `db:"label"`
	IdentityDetails json.RawMessage `db:"identity_details"`
	CreatedAt       time.Time       `db:"created_at"`
	UpdatedAt       time.Time       `db:"updated_at"`
}

var SarDeclarationDocumentColumns = utils.ColumnList[DBSarDeclarationDocument]()

func AdaptSarDeclarationDocument(db DBSarDeclarationDocument) (models.SarDeclarationDocument, error) {
	idDetails, err := unmarshalNullableJSON[models.SarDocumentIdentityDetails](db.IdentityDetails)
	if err != nil {
		return models.SarDeclarationDocument{}, errors.Wrap(err, "invalid sar document identity_details")
	}
	var mode *models.SarDocumentDeliveryMode
	if db.DeliveryMode != nil {
		mode = utils.Ptr(models.SarDocumentDeliveryMode(*db.DeliveryMode))
	}
	return models.SarDeclarationDocument{
		DeclarationId:   db.DeclarationId,
		CaseFileId:      db.CaseFileId,
		MimeType:        db.MimeType,
		Size:            db.Size,
		Source:          models.SarDocumentSource(db.Source),
		SourceLabel:     db.SourceLabel,
		DeliveryMode:    mode,
		AttachmentType:  db.AttachmentType,
		Label:           db.Label,
		IdentityDetails: idDetails,
		CreatedAt:       db.CreatedAt,
		UpdatedAt:       db.UpdatedAt,
	}, nil
}

type DBSarConfidenceRating struct {
	DeclarationId uuid.UUID  `db:"declaration_id"`
	SectionKey    string     `db:"section_key"`
	Role          string     `db:"role"`
	UserId        *uuid.UUID `db:"user_id"`
	Rating        string     `db:"rating"`
	Note          *string    `db:"note"`
	UpdatedAt     time.Time  `db:"updated_at"`
	ContentHash   string     `db:"content_hash"`
}

var SarConfidenceRatingColumns = utils.ColumnList[DBSarConfidenceRating]()

func AdaptSarConfidenceRating(db DBSarConfidenceRating) (models.SarConfidenceRating, error) {
	return models.SarConfidenceRating{
		DeclarationId: db.DeclarationId,
		SectionKey:    db.SectionKey,
		Role:          models.SarConfidenceRatingRole(db.Role),
		UserId:        db.UserId,
		Rating:        models.SarConfidenceLevel(db.Rating),
		Note:          db.Note,
		UpdatedAt:     db.UpdatedAt,
		ContentHash:   db.ContentHash,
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
