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
	// NarrativeDraft is the narrative the Case Agent drafted from the case when
	// the analyst wrote no analysis; NarrativeDraftedAt when it did.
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
}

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
	SarActionSendForReview SarDeclarationAction = "send_for_review"
	SarActionRecall        SarDeclarationAction = "recall"
	SarActionSendBack      SarDeclarationAction = "send_back"
	SarActionFile          SarDeclarationAction = "file"
	SarActionCancel        SarDeclarationAction = "cancel"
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
// the analyst wrote, else the narrative the Case Agent drafted.
func (d SarDeclaration) AnalystText() string {
	if a := strings.TrimSpace(d.Analysis); a != "" {
		return a
	}
	return strings.TrimSpace(d.NarrativeDraft)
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
