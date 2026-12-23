package models

import (
	"time"

	"github.com/google/uuid"
)

// ErrSarJobAlreadyActive is returned when a generation job is already pending
// or running for the declaration.
var ErrSarJobAlreadyActive = NewSarError(ConflictError, SarCodeGenerationInProgress,
	"a generation is already running for this declaration")

type SarJobKind string

const (
	SarJobKindGenerate SarJobKind = "generate"
	SarJobKindReview   SarJobKind = "review"
	// SarJobKindAnalysis drafts the Analysis section of the structured context
	// from the case data, before the generation reads it.
	SarJobKindAnalysis SarJobKind = "analysis"
)

// SarJobStatus is the status of both jobs and tasks.
type SarJobStatus string

const (
	SarJobStatusPending SarJobStatus = "pending"
	SarJobStatusRunning SarJobStatus = "running"
	SarJobStatusDone    SarJobStatus = "done"
	SarJobStatusFailed  SarJobStatus = "failed"
)

type SarGenerationJob struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	Kind          SarJobKind
	Status        SarJobStatus
	Input         []byte
	Error         string
	CreatedBy     *uuid.UUID
	// Attempt is the River attempt currently (or last) running the job.
	Attempt int
	// RateLimitedSince is when the provider first rate-limited the job in its
	// current streak (nil when it is not being rate-limited).
	RateLimitedSince *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type SarGenerationTask struct {
	Id         uuid.UUID
	JobId      uuid.UUID
	Kind       string
	TargetPath string
	Input      []byte
	InputHash  string
	Status     SarJobStatus
	Attempts   int
	Output     []byte
	Wrote      bool // applying the task changed the document (set when done)
	Error      string
	// TraceFile is the key of the trace of the last run in the trace bucket
	// (SAR_GENERATION_TRACE_BUCKET_URL), for debugging; "" when not stored.
	TraceFile  string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// SarQuestionKind tells a question to the analyst from a final-review finding.
type SarQuestionKind string

const (
	SarQuestionKindQuestion      SarQuestionKind = "question"
	SarQuestionKindReviewFinding SarQuestionKind = "review_finding"
)

type SarQuestionStatus string

const (
	SarQuestionStatusOpen      SarQuestionStatus = "open"
	SarQuestionStatusResolved  SarQuestionStatus = "resolved"
	SarQuestionStatusDismissed SarQuestionStatus = "dismissed"
	// SarQuestionStatusReplaced is a question another item stands for: the finding
	// of the final review that contests it, the question on what is left to answer
	// after an edit, or the backend question that offers a choice where the model
	// had none. Closed, never shown as open.
	SarQuestionStatusReplaced SarQuestionStatus = "replaced"
)

// SarQuestionSeverity grades a question or a finding; empty when not graded.
type SarQuestionSeverity string

const (
	// SarQuestionSeverityBlocking is the Severity of a question that must be
	// answered before the declaration can be exported.
	SarQuestionSeverityBlocking SarQuestionSeverity = "blocking"
	// SarQuestionSeverityMajor: a review finding where the declaration would be
	// false or misleading.
	SarQuestionSeverityMajor SarQuestionSeverity = "major"
	// SarQuestionSeverityMinor: a review finding about an imprecision.
	SarQuestionSeverityMinor SarQuestionSeverity = "minor"
)

type SarQuestion struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	TaskId        *uuid.UUID
	Kind          SarQuestionKind
	Severity      SarQuestionSeverity
	Paths         []string
	Text          string
	// Options is the JSON of the proposed answers, decoded by the usecase
	// (models does not import the sargen core package).
	Options   []byte
	Status    SarQuestionStatus
	CreatedAt time.Time
	ClosedAt  *time.Time
	// ClosedBy is the user who closed the question; nil while open or when
	// the system closed it.
	ClosedBy *uuid.UUID
}
