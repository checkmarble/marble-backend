package models

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SarErrorCode is the stable, machine-readable code of a refused SAR generation
// operation. The analyst front maps it to its own handling.
type SarErrorCode string

const (
	SarCodeInvalidSettings           SarErrorCode = "sar_invalid_settings"
	SarCodeGenerationPrecondition    SarErrorCode = "sar_generation_preconditions"
	SarCodeExportBlocked             SarErrorCode = "sar_export_blocked"
	SarCodeVersionConflict           SarErrorCode = "sar_version_conflict"
	SarCodeGenerationInProgress      SarErrorCode = "sar_generation_in_progress"
	SarCodeAlreadyGenerated          SarErrorCode = "sar_already_generated"
	SarCodeSelectionFrozen           SarErrorCode = "sar_selection_frozen"
	SarCodeInvalidField              SarErrorCode = "sar_invalid_field"
	SarCodeUnknownFormat             SarErrorCode = "sar_unknown_format"
	SarCodeFormatRetired             SarErrorCode = "sar_format_retired"
	SarCodeFormatNotActive           SarErrorCode = "sar_format_not_active"
	SarCodeNotFound                  SarErrorCode = "sar_not_found"
	SarCodeForbidden                 SarErrorCode = "sar_forbidden"
	SarCodeAiUnavailable             SarErrorCode = "sar_ai_unavailable"
	SarCodeAiNotConfigured           SarErrorCode = "sar_ai_not_configured"
	SarCodeInvalidRequest            SarErrorCode = "sar_invalid_request"
	SarCodeNotGenerated              SarErrorCode = "sar_not_generated"
	SarCodeQuestionClosed            SarErrorCode = "sar_question_closed"
	SarCodeQuestionBlocking          SarErrorCode = "sar_question_not_dismissable"
	SarCodeAlreadySelected           SarErrorCode = "sar_already_selected"
	SarCodeGenerationNotRelaunchable SarErrorCode = "sar_generation_not_relaunchable"
	SarCodeTransitionNotAllowed      SarErrorCode = "sar_transition_not_allowed"
	SarCodeLocked                    SarErrorCode = "sar_locked"
	SarCodeCurrentExists             SarErrorCode = "sar_current_exists"
	SarCodeDocumentsInvalid          SarErrorCode = "sar_documents_invalid"
	SarCodeRatingsIncomplete         SarErrorCode = "sar_ratings_incomplete"
	SarCodeAnalysisHumanWritten      SarErrorCode = "sar_analysis_human_written"
	SarCodeAnalysisOverwrite         SarErrorCode = "sar_analysis_overwrite_unconfirmed"
	// SarCodeExportOutdated: the export to file is not the latest one of the
	// current version.
	SarCodeExportOutdated SarErrorCode = "sar_export_outdated"
)

// SarError is a refusal of a SAR generation operation: a stable Code the front
// translates and a clean English Message. It wraps one of the generic
// sentinels (BadParameterError, ConflictError, ForbiddenError, NotFoundError),
// so errors.Is on the sentinel and the HTTP status mapping keep working, but
// its Error() text is the Message alone (no sentinel suffix, no wrapper).
type SarError struct {
	Code    SarErrorCode
	Message string
	kind    error
}

// NewSarError builds a refusal of the given kind (a generic sentinel).
func NewSarError(kind error, code SarErrorCode, message string) *SarError {
	return &SarError{Code: code, Message: message, kind: kind}
}

// NewSarErrorf is NewSarError with a formatted message.
func NewSarErrorf(kind error, code SarErrorCode, format string, args ...any) *SarError {
	return NewSarError(kind, code, fmt.Sprintf(format, args...))
}

func (e *SarError) Error() string { return e.Message }
func (e *SarError) Unwrap() error { return e.kind }

// ErrSarVersionConflict is returned when a declaration was modified since the
// version the caller based its update on.
var ErrSarVersionConflict = NewSarError(ConflictError, SarCodeVersionConflict,
	"the declaration was modified in the meantime")

// ErrSarCurrentExists is returned when a case already holds a current (Pending
// or In review) SAR: a new one can be created once it is filed or cancelled.
var ErrSarCurrentExists = NewSarError(ConflictError, SarCodeCurrentExists,
	"this case already has a SAR in progress: file or cancel it first")

type SarDeclaration struct {
	Id             uuid.UUID
	OrganizationId uuid.UUID
	CaseId         uuid.UUID
	FormatKey      string
	Document       []byte
	Version        int
	Analysis       string
	ExtraInfo      string
	// NarrativeDraft is the last analysis the Case Agent drafted from the case
	// (analysis job); NarrativeDraftedAt when it did.
	NarrativeDraft     string
	NarrativeDraftedAt *time.Time
	CreatedBy          *uuid.UUID
	CreatedAt          time.Time
	UpdatedAt          time.Time

	// Status is the life cycle state. SubmittedAt/By: the last send for review
	// (kept after a recall or a send back). CancelledAt/By and CancelReason are
	// set once the SAR is cancelled.
	Status       SarDeclarationStatus
	SubmittedAt  *time.Time
	SubmittedBy  *uuid.UUID
	CancelledAt  *time.Time
	CancelledBy  *uuid.UUID
	CancelReason *string

	// StructuredContext holds the two-section Analysis and Actions narrative.
	// Nil for legacy declarations until written through structured-context.
	StructuredContext *SarStructuredContext

	// ComplementOf links a complement SAR to the source Filed SAR on the same
	// case; ComplementOfReceiptReference snapshots the source SAR's receipt.
	ComplementOf                 *uuid.UUID
	ComplementOfReceiptReference *string

	// Filing is set once the SAR is marked as filed, nil before.
	Filing *SarFiling
}

// SarFiling records that an analyst filed an export of the SAR on the
// regulator's platform: Marble does not send the file. FiledAt is the date the
// regulator received it (a date, at midnight UTC); RecordedAt when it was
// marked as filed in Marble.
type SarFiling struct {
	ExportId         uuid.UUID
	ReceiptReference string
	FiledAt          time.Time
	FiledBy          *uuid.UUID
	RecordedAt       time.Time
	AcknowledgmentId uuid.UUID
}

// SarAcknowledgment is the acknowledgment of receipt the regulator sent back,
// uploaded before the SAR is marked as filed. FileReference is its key in the
// case manager bucket.
type SarAcknowledgment struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	FileName      string
	ContentType   string
	Size          int64
	FileReference string
	CreatedBy     *uuid.UUID
	CreatedAt     time.Time
}

// SarAcknowledgmentMaxBytes bounds the size of an acknowledgment of receipt.
const SarAcknowledgmentMaxBytes = 20 * 1024 * 1024

// SarReceiptReferenceMaxLength bounds the receipt reference, in characters.
const SarReceiptReferenceMaxLength = 200

// SarDeclarationStatus is the life cycle state of a SAR. Pending and In review
// are current; Filed and Cancelled are history. Only a Pending SAR can be
// edited.
type SarDeclarationStatus string

const (
	SarStatusPending   SarDeclarationStatus = "pending"
	SarStatusInReview  SarDeclarationStatus = "in_review"
	SarStatusFiled     SarDeclarationStatus = "filed"
	SarStatusCancelled SarDeclarationStatus = "cancelled"
)

// IsCurrent: a case holds at most one current SAR.
func (s SarDeclarationStatus) IsCurrent() bool {
	return s == SarStatusPending || s == SarStatusInReview
}

// SarDeclarationAction is a state change of a SAR.
type SarDeclarationAction string

const (
	SarActionSendForReview   SarDeclarationAction = "send_for_review"
	SarActionRecall          SarDeclarationAction = "recall"
	SarActionSendBack        SarDeclarationAction = "send_back"
	SarActionFile            SarDeclarationAction = "file"
	SarActionCancel          SarDeclarationAction = "cancel"
	SarActionDraftComplement SarDeclarationAction = "draft_complement"
)

// SarDeclarationTransition records one state change. Note is the note sent for
// review, the comment sent back or the cancel reason; ExportId the export filed.
type SarDeclarationTransition struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	Action        SarDeclarationAction
	FromStatus    SarDeclarationStatus
	ToStatus      SarDeclarationStatus
	ActorId       *uuid.UUID
	Note          string
	ExportId      *uuid.UUID
	CreatedAt     time.Time
}

// AnalystText is the text the generation reads as the analyst's analysis: what
// the analyst wrote (including structured Actions when Analysis is present),
// else the narrative the Case Agent drafted. An explicit manual clear of
// structured Analysis prevents falling back to an older NarrativeDraft.
func (d SarDeclaration) AnalystText() string {
	var analysis, actions string
	var explicitlyCleared bool
	if d.StructuredContext != nil {
		analysis = strings.TrimSpace(d.StructuredContext.Analysis.Text)
		actions = strings.TrimSpace(d.StructuredContext.Actions.Text)
		if analysis == "" && d.StructuredContext.Analysis.Origin == "manual" && d.StructuredContext.Analysis.Reviewed {
			// Only treat as explicitly cleared when no newer narrative draft
			// was generated after the clear.
			if d.NarrativeDraftedAt == nil ||
				(d.StructuredContext.Analysis.UpdatedAt != nil && !d.NarrativeDraftedAt.After(*d.StructuredContext.Analysis.UpdatedAt)) {
				explicitlyCleared = true
			}
		}
	}
	if !explicitlyCleared {
		analysis = cmp.Or(analysis, strings.TrimSpace(d.Analysis), strings.TrimSpace(d.NarrativeDraft))
	}
	if analysis != "" {
		if actions != "" {
			return analysis + "\n\n" + actions
		}
		return analysis
	}
	if explicitlyCleared {
		return actions
	}
	return ""
}

type SarOrgFormatSettings struct {
	OrganizationId uuid.UUID
	FormatFamily   string
	Values         map[string]string
	UpdatedAt      time.Time
}

type SarDeclarationExport struct {
	Id                 uuid.UUID
	DeclarationId      uuid.UUID
	DeclarationVersion int
	Document           []byte
	FileReference      string
	Sha256             string
	CreatedBy          *uuid.UUID
	CreatedAt          time.Time
	Documents          []SarExportDocument
	Artifacts          []SarExportArtifact
}

type SarStructuredContextSectionKey string

const (
	SarContextSectionAnalysis SarStructuredContextSectionKey = "analysis"
	SarContextSectionActions  SarStructuredContextSectionKey = "actions"
)

type SarStructuredContextSection struct {
	Text      string     `json:"text"`
	DraftText *string    `json:"draft_text,omitempty"`
	Origin    string     `json:"origin"` // "llm" | "manual"
	Reviewed  bool       `json:"reviewed"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type SarStructuredContext struct {
	Analysis SarStructuredContextSection `json:"analysis"`
	Actions  SarStructuredContextSection `json:"actions"`
}

type SarDocumentDeliveryMode string

const (
	SarDeliveryModeEmbeddedXML SarDocumentDeliveryMode = "embedded_xml"
	SarDeliveryModeZipPackage  SarDocumentDeliveryMode = "zip_package"
	SarDeliveryModeListedOnly  SarDocumentDeliveryMode = "listed_only"
)

type SarDocumentSource string

const (
	SarDocumentSourceCaseFile  SarDocumentSource = "case_file"
	SarDocumentSourceComment   SarDocumentSource = "comment"
	SarDocumentSourceScreening SarDocumentSource = "screening"
	SarDocumentSourceUploaded  SarDocumentSource = "uploaded"
)

type SarDocumentIdentityDetails struct {
	DocumentNumber   *string `json:"document_number,omitempty"`
	IssuingAuthority *string `json:"issuing_authority,omitempty"`
	IssuingCountry   *string `json:"issuing_country,omitempty"`
	IssueDate        *string `json:"issue_date,omitempty"`
	ExpiryDate       *string `json:"expiry_date,omitempty"`
}

type SarDeclarationDocument struct {
	DeclarationId   uuid.UUID
	CaseFileId      uuid.UUID
	MimeType        string
	Size            *int64
	Source          SarDocumentSource
	SourceLabel     *string
	DeliveryMode    *SarDocumentDeliveryMode
	AttachmentType  *string
	Label           *string
	IdentityDetails *SarDocumentIdentityDetails
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type SarExportDocument struct {
	CaseFileId     uuid.UUID                `json:"case_file_id"`
	FileName       string                   `json:"file_name"`
	MimeType       string                   `json:"mime_type"`
	Size           *int64                   `json:"size,omitempty"`
	AttachmentType *string                  `json:"attachment_type,omitempty"`
	Label          *string                  `json:"label,omitempty"`
	DeliveryMode   *SarDocumentDeliveryMode `json:"delivery_mode,omitempty"`
}

type SarExportArtifactKind string

const (
	SarExportArtifactXML      SarExportArtifactKind = "xml"
	SarExportArtifactPackage  SarExportArtifactKind = "package"
	SarExportArtifactManifest SarExportArtifactKind = "manifest"
)

type SarExportArtifact struct {
	Kind         SarExportArtifactKind `json:"kind"`
	FileName     string                `json:"file_name"`
	Size         *int64                `json:"size,omitempty"`
	DownloadPath *string               `json:"download_path,omitempty"`
}

type SarConfidenceLevel string

const (
	SarConfidenceHigh   SarConfidenceLevel = "high"
	SarConfidenceMedium SarConfidenceLevel = "medium"
	SarConfidenceLow    SarConfidenceLevel = "low"
)

func (l SarConfidenceLevel) Valid() bool {
	return l == SarConfidenceHigh || l == SarConfidenceMedium || l == SarConfidenceLow
}

type SarConfidenceRatingRole string

const (
	SarRatingRoleAnalyst   SarConfidenceRatingRole = "analyst"
	SarRatingRoleValidator SarConfidenceRatingRole = "validator"
)

type SarConfidenceRating struct {
	DeclarationId uuid.UUID
	SectionKey    string
	Role          SarConfidenceRatingRole
	UserId        *uuid.UUID
	Rating        SarConfidenceLevel
	Note          *string
	UpdatedAt     time.Time
	// ContentHash fingerprints the section as it was when rated
	// (core.SectionContentHash).
	ContentHash string
	// Outdated: the section changed since it was rated (computed on read, not
	// stored). An outdated rating does not count as a rating.
	Outdated bool
}

type SarRatingSection struct {
	Key   string
	Label string
}

// SarFieldMapping maps a field of a data-model table to a fact of a SAR: the
// kind of item the fact belongs to and the chain of fact keys below it.
type SarFieldMapping struct {
	FieldName string
	ItemKind  string
	FactPath  string
}

// SarTableMapping is an organization's mapping of one data-model table: the
// kind of item its objects are declared as (empty: context only), whether it
// was stored by the organization (false: default from semantic types), and the
// facts its fields feed.
type SarTableMapping struct {
	TableName  string
	ItemKind   string
	Customized bool
	Fields     []SarFieldMapping
}
