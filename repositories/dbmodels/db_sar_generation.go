package dbmodels

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
	"github.com/google/uuid"
)

const (
	TABLE_SAR_GENERATION_JOBS      = "sar_generation_jobs"
	TABLE_SAR_GENERATION_TASKS     = "sar_generation_tasks"
	TABLE_SAR_DECLARATION_QUESTION = "sar_declaration_questions"
)

type DBSarGenerationJob struct {
	Id            uuid.UUID       `db:"id"`
	DeclarationId uuid.UUID       `db:"declaration_id"`
	Kind          string          `db:"kind"`
	Status        string          `db:"status"`
	Input         json.RawMessage `db:"input"`
	Error         *string         `db:"error"`
	CreatedBy     *uuid.UUID      `db:"created_by"`
	Attempt       int             `db:"attempt"`
	// RateLimitedSince is the start of the current provider rate-limit streak.
	RateLimitedSince *time.Time `db:"rate_limited_since"`
	CreatedAt        time.Time  `db:"created_at"`
	UpdatedAt        time.Time  `db:"updated_at"`
}

var SarGenerationJobColumns = utils.ColumnList[DBSarGenerationJob]()

func AdaptSarGenerationJob(db DBSarGenerationJob) (models.SarGenerationJob, error) {
	return models.SarGenerationJob{
		Id:               db.Id,
		DeclarationId:    db.DeclarationId,
		Kind:             models.SarJobKind(db.Kind),
		Status:           models.SarJobStatus(db.Status),
		Input:            db.Input,
		Error:            utils.Or(db.Error, ""),
		CreatedBy:        db.CreatedBy,
		Attempt:          db.Attempt,
		RateLimitedSince: db.RateLimitedSince,
		CreatedAt:        db.CreatedAt,
		UpdatedAt:        db.UpdatedAt,
	}, nil
}

type DBSarGenerationTask struct {
	Id         uuid.UUID       `db:"id"`
	JobId      uuid.UUID       `db:"job_id"`
	Kind       string          `db:"kind"`
	TargetPath *string         `db:"target_path"`
	Input      json.RawMessage `db:"input"`
	InputHash  string          `db:"input_hash"`
	Status     string          `db:"status"`
	Attempts   int             `db:"attempts"`
	Output     json.RawMessage `db:"output"`
	Wrote      bool            `db:"wrote"`
	Error      *string         `db:"error"`
	TraceFile  *string         `db:"trace_file"`
	StartedAt  *time.Time      `db:"started_at"`
	FinishedAt *time.Time      `db:"finished_at"`
}

var SarGenerationTaskColumns = utils.ColumnList[DBSarGenerationTask]()

func AdaptSarGenerationTask(db DBSarGenerationTask) (models.SarGenerationTask, error) {
	return models.SarGenerationTask{
		Id:         db.Id,
		JobId:      db.JobId,
		Kind:       db.Kind,
		TargetPath: utils.Or(db.TargetPath, ""),
		Input:      db.Input,
		InputHash:  db.InputHash,
		Status:     models.SarJobStatus(db.Status),
		Attempts:   db.Attempts,
		Output:     db.Output,
		Wrote:      db.Wrote,
		Error:      utils.Or(db.Error, ""),
		TraceFile:  utils.Or(db.TraceFile, ""),
		StartedAt:  db.StartedAt,
		FinishedAt: db.FinishedAt,
	}, nil
}

// DBSarGenerationTaskSummary is the light projection of a task (no input,
// output or trace file).
type DBSarGenerationTaskSummary struct {
	Id         uuid.UUID  `db:"id"`
	JobId      uuid.UUID  `db:"job_id"`
	Kind       string     `db:"kind"`
	TargetPath *string    `db:"target_path"`
	Status     string     `db:"status"`
	Attempts   int        `db:"attempts"`
	Error      *string    `db:"error"`
	StartedAt  *time.Time `db:"started_at"`
	FinishedAt *time.Time `db:"finished_at"`
}

var SarGenerationTaskSummaryColumns = utils.ColumnList[DBSarGenerationTaskSummary]()

func AdaptSarGenerationTaskSummary(db DBSarGenerationTaskSummary) (models.SarGenerationTask, error) {
	return models.SarGenerationTask{
		Id:         db.Id,
		JobId:      db.JobId,
		Kind:       db.Kind,
		TargetPath: utils.Or(db.TargetPath, ""),
		Status:     models.SarJobStatus(db.Status),
		Attempts:   db.Attempts,
		Error:      utils.Or(db.Error, ""),
		StartedAt:  db.StartedAt,
		FinishedAt: db.FinishedAt,
	}, nil
}

type DBSarQuestion struct {
	Id            uuid.UUID       `db:"id"`
	DeclarationId uuid.UUID       `db:"declaration_id"`
	TaskId        *uuid.UUID      `db:"task_id"`
	Kind          string          `db:"kind"`
	Severity      *string         `db:"severity"`
	Paths         []string        `db:"paths"`
	Text          string          `db:"text"`
	Options       json.RawMessage `db:"options"`
	Status        string          `db:"status"`
	CreatedAt     time.Time       `db:"created_at"`
	ClosedAt      *time.Time      `db:"closed_at"`
	ClosedBy      *uuid.UUID      `db:"closed_by"`
}

// "text" is a SQL type name but a valid column name; no escaping needed.
var SarQuestionColumns = utils.ColumnList[DBSarQuestion]()

func AdaptSarQuestion(db DBSarQuestion) (models.SarQuestion, error) {
	return models.SarQuestion{
		Id:            db.Id,
		DeclarationId: db.DeclarationId,
		TaskId:        db.TaskId,
		Kind:          models.SarQuestionKind(db.Kind),
		Severity:      models.SarQuestionSeverity(utils.Or(db.Severity, "")),
		Paths:         db.Paths,
		Text:          db.Text,
		Options:       db.Options,
		Status:        models.SarQuestionStatus(db.Status),
		CreatedAt:     db.CreatedAt,
		ClosedAt:      db.ClosedAt,
		ClosedBy:      db.ClosedBy,
	}, nil
}
