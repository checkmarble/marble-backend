package core

import (
	"time"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
)

// The types below are what the declaration usecase returns and takes, shared
// with the dto adapters (package dto cannot import usecases/sargen).

type TodoKind string

const (
	TodoIssue         TodoKind = "issue"
	TodoLowConfidence TodoKind = "low_confidence"
	// TodoQuestion is an open LLM question (RefId = question id); blocking when
	// one of its paths is required, else warning.
	TodoQuestion TodoKind = "question"
	// TodoReviewFinding is an open review finding (RefId = question id),
	// severity review, never blocking.
	TodoReviewFinding TodoKind = "review_finding"
)

type TodoSeverity string

const (
	TodoBlocking TodoSeverity = "blocking"
	TodoReview   TodoSeverity = "review"
	TodoWarning  TodoSeverity = "warning"
)

type TodoItem struct {
	Kind     TodoKind
	Severity TodoSeverity
	// Code is a stable machine-readable identifier for items that need one
	// (e.g. TodoCodeComputedToConfirm); empty otherwise.
	Code    string
	Paths   []Path
	Message string
	// Params are the parameters of the core issue the item comes from (the front
	// end translates from Code and Params); nil otherwise.
	Params map[string]string
	RefId  *uuid.UUID
}

// GenerationState is the state of the last generate job: its status (a stale
// active job reads failed, as in GetJob), its id and its public error.
type GenerationState struct {
	Status models.SarJobStatus `json:"status"`
	JobId  uuid.UUID           `json:"job_id"`
	// Error is the public message of the job, empty when none.
	Error string `json:"error"`
}

type DeclarationState struct {
	Declaration models.SarDeclaration
	Format      Format
	Doc         *Document
	Issues      []Issue
	Todo        []TodoItem
	// ExportsCount and LastExportAt come from GetSarDeclarationExportsSummary.
	ExportsCount int
	LastExportAt *time.Time
	// ActiveJobId is the pending or running generation job, nil when none
	// (set by buildState; exposed as active_job_id by the API).
	ActiveJobId *uuid.UUID
	// SelectionFrozen: the selection can never change again (a generate job is
	// done, or wrote to the document); changing it needs a new declaration.
	// While a job is active the selection is only locked for now (ActiveJobId).
	// Set by buildState.
	SelectionFrozen bool
	// Generation is the last generate job of the declaration, nil when it was
	// never generated (set by buildState).
	Generation *GenerationState
	// AnalysisGeneration is the last analysis job of the declaration (the
	// Analysis section drafted on the Inputs step), nil when there was none
	// (set by buildState).
	AnalysisGeneration *GenerationState
	// Resolved maps each provisional item prefix written in the fills of an
	// UpdateFields call to the real item path it was given (ApplyResult.
	// Resolved). Set by UpdateFields only. AddItem returns the created item path itself,
	// so it needs no mapping.
	Resolved map[Path]Path
	// ContextTruncated: the context-only objects of the declaration stopped
	// growing because the cap (or the read budget) was reached, so some objects
	// within reach were left out. Set by UpdateSelection only.
	ContextTruncated bool
	// AllowedActions are the state changes the current user may make now (set
	// by buildState).
	AllowedActions []models.SarDeclarationAction

	// StructuredContext holds the two-section Analysis + Actions view.
	StructuredContext *StructuredContextView
	// ConfidenceRatings are the recorded analyst/validator ratings per section.
	ConfidenceRatings []models.SarConfidenceRating
	// Acknowledgment is the acknowledgment of receipt of a Filed SAR, nil
	// before (set by buildState).
	Acknowledgment *models.SarAcknowledgment
	// RatingSections lists the exported sections of the format that can be rated.
	RatingSections []models.SarRatingSection
	// LinkedDocumentsCount is the number of case files linked to this SAR.
	LinkedDocumentsCount int
}

// DeclarationDocumentView is one case file on a SAR's Documents tab, combining
// the case file metadata with its SAR attachment selection and details.
type DeclarationDocumentView struct {
	CaseFileId      uuid.UUID
	FileName        string
	MimeType        string
	Size            *int64
	Source          models.SarDocumentSource
	SourceLabel     *string
	CreatedAt       time.Time
	Selected        bool
	DeliveryMode    *models.SarDocumentDeliveryMode
	AttachmentType  *string
	Label           *string
	IdentityDetails *models.SarDocumentIdentityDetails
}

// DocumentsState is returned by GET and PATCH /sar-declarations/:id/documents.
type DocumentsState struct {
	Version           int
	Frozen            bool
	DeliveryModes     []models.SarDocumentDeliveryMode
	Constraints       DocumentConstraints
	Documents         []DeclarationDocumentView
	ExportInvalidated bool
}

// DocumentUpdate represents one item in PATCH /sar-declarations/:id/documents.
// Each *Set flag distinguishes omitted fields (keep stored value) from explicit
// null/values (replace stored value).
type DocumentUpdate struct {
	CaseFileId         uuid.UUID
	Selected           bool
	DeliveryModeSet    bool
	DeliveryMode       *models.SarDocumentDeliveryMode
	AttachmentTypeSet  bool
	AttachmentType     *string
	LabelSet           bool
	Label              *string
	IdentityDetailsSet bool
	IdentityDetails    *models.SarDocumentIdentityDetails
}

// Candidate is an object the analyst may select.
type Candidate struct {
	Ref    ObjectRef
	Reason string
	// Data is the object's data when it was read, shown to the analyst to
	// choose: the payload of the decision for a trigger object, the client
	// database otherwise. It is not the frozen copy, taken only on selection.
	Data     map[string]any
	Links    []LinkOption
	Selected bool
	// AutoAdded and ReachedFrom describe a selected candidate the server added
	// on its own as a parent of another selected object (the object and link
	// it was reached through); it is context, never declared on its own.
	AutoAdded   bool
	ReachedFrom *models.SarReachedFrom
}

// LinkOption is a link that can be followed from a candidate.
type LinkOption struct {
	Name        string
	Kind        string
	TargetTable string
}

// SelectionAdd asks to select Ref; ReachedFrom is set when Ref was reached by
// navigating a link rather than being a direct candidate.
type SelectionAdd struct {
	Ref         ObjectRef
	ReachedFrom *models.SarReachedFrom
}
