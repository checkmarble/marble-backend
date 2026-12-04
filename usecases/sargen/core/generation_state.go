package core

import (
	"time"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
)

// The types below are what the generation usecase returns, shared with the
// dto adapters (package dto cannot import usecases/sargen).

// TaskSummary is the analyst view of a generation task (no input, output or
// trace).
type TaskSummary struct {
	Id         uuid.UUID
	Kind       string
	TargetPath string
	Status     models.SarJobStatus
	Attempts   int
	Error      string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// JobState is what GetJob returns.
//
// Done / Total count tasks (status done / all tasks of the job; the orchestrator
// plans tasks in waves, so Total can grow while the job runs). LastError is the
// job error, else the error of the most recently failed task, else "".
//
// Attempt is the River attempt stored on the job by the worker (0 before the
// worker started it); MaxAttempts is GenerationMaxAttempts (the River
// MaxAttempts fixed at insert time).
type JobState struct {
	Job         models.SarGenerationJob
	Tasks       []TaskSummary
	Done, Total int
	LastError   string
	Attempt     int
	MaxAttempts int
}

// Question is the usecase view of a models.SarQuestion: Options decoded from
// the stored JSON ([]QuestionOption; empty for a review finding).
type Question struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	TaskId        *uuid.UUID
	Kind          models.SarQuestionKind
	// Severity grades the question or the finding; empty when not graded.
	Severity  models.SarQuestionSeverity
	Paths     []Path
	Text      string
	Options   []QuestionOption
	Status    models.SarQuestionStatus
	CreatedAt time.Time
	ClosedAt  *time.Time
	// ClosedBy is the analyst who closed it; nil while open or when the
	// system closed it (selection changed, review findings replaced).
	ClosedBy *uuid.UUID
}

// SettingsReadiness is whether the stored organization settings let a
// generation start: Missing are the required paths without a value, Invalid the
// required paths whose value is blocked. Complete is true when both are empty.
// It is the single rule of StartGeneration and of the settings API.
type SettingsReadiness struct {
	Missing  []Path
	Invalid  []Path
	Complete bool
}
