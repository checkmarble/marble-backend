package models

import (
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

// ErrSarCurrentExists is returned when a case already holds a current (Pending)
// SAR: a new one can be created once it is filed or cancelled.
var ErrSarCurrentExists = NewSarError(ConflictError, SarCodeCurrentExists,
	"this case already has a SAR in progress: file or cancel it first")

type SarDeclaration struct {
	Id             uuid.UUID
	OrganizationId uuid.UUID
	CaseId         uuid.UUID
	FormatKey      string
	Document       []byte
	Version        int
	CreatedBy      *uuid.UUID
	CreatedAt      time.Time
	UpdatedAt      time.Time

	// Status is the life cycle state. CancelledAt and CancelReason are set once
	// the SAR is cancelled; who cancelled or filed it is in its transitions.
	Status       SarDeclarationStatus
	CancelledAt  *time.Time
	CancelReason *string

	// StructuredContext holds the analysis: the Analysis section (written by
	// the analyst or drafted by the Case Agent) and the Actions section of the
	// formats that have one. It is the only place the analysis is stored. Nil
	// until one of them is written.
	StructuredContext *SarStructuredContext

	// Filing is set once the SAR is marked as filed, nil before.
	Filing *SarFiling
}

// SarFiling records that an analyst filed an export of the SAR on the
// regulator's platform: Marble does not send the file. FiledAt is the date the
// regulator received it (a date, at midnight UTC).
type SarFiling struct {
	ExportId         uuid.UUID
	ReceiptReference string
	FiledAt          time.Time
	// AcknowledgmentId is the acknowledgment of receipt, when the analyst
	// uploaded one: it is optional.
	AcknowledgmentId *uuid.UUID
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

// SarDeclarationStatus is the life cycle state of a SAR. Pending is current and
// can be edited; Filed and Cancelled are history.
type SarDeclarationStatus string

const (
	SarStatusPending   SarDeclarationStatus = "pending"
	SarStatusFiled     SarDeclarationStatus = "filed"
	SarStatusCancelled SarDeclarationStatus = "cancelled"
)

// IsCurrent: a case holds at most one current SAR.
func (s SarDeclarationStatus) IsCurrent() bool {
	return s == SarStatusPending
}

// SarDeclarationAction is a state change of a SAR.
type SarDeclarationAction string

const (
	SarActionFile   SarDeclarationAction = "file"
	SarActionCancel SarDeclarationAction = "cancel"
)

// SarDeclarationTransition records one state change. Note is the cancel
// reason; ExportId the export filed.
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

// AnalystText is the text the generation reads as the analyst's analysis: the
// Analysis section, followed by the Actions section when it has text.
func (d SarDeclaration) AnalystText() string {
	if d.StructuredContext == nil {
		return ""
	}
	analysis := strings.TrimSpace(d.StructuredContext.Analysis.Text)
	actions := strings.TrimSpace(d.StructuredContext.Actions.Text)
	switch {
	case analysis != "" && actions != "":
		return analysis + "\n\n" + actions
	case analysis != "":
		return analysis
	default:
		return actions
	}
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
