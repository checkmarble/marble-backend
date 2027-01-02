package models

import (
	"encoding/json"
	"time"

	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/google/uuid"
)

type ContinuousScreeningTriggerType int

const (
	ContinuousScreeningTriggerTypeUnknown ContinuousScreeningTriggerType = iota
	ContinuousScreeningTriggerTypeObjectAdded
	ContinuousScreeningTriggerTypeObjectUpdated
	ContinuousScreeningTriggerTypeDatasetUpdated
)

const CustomCatalogPrefix = "marble_custom_"

func ContinuousScreeningTriggerTypeFrom(s string) ContinuousScreeningTriggerType {
	switch s {
	case "object_added":
		return ContinuousScreeningTriggerTypeObjectAdded
	case "object_updated":
		return ContinuousScreeningTriggerTypeObjectUpdated
	case "dataset_updated":
		return ContinuousScreeningTriggerTypeDatasetUpdated
	}

	return ContinuousScreeningTriggerTypeUnknown
}

func (stt ContinuousScreeningTriggerType) String() string {
	switch stt {
	case ContinuousScreeningTriggerTypeObjectAdded:
		return "object_added"
	case ContinuousScreeningTriggerTypeObjectUpdated:
		return "object_updated"
	case ContinuousScreeningTriggerTypeDatasetUpdated:
		return "dataset_updated"
	}

	return "unknown"
}

type CreateContinuousScreeningObject struct {
	ObjectType     string
	ConfigStableId uuid.UUID
	ObjectId       string
	SkipScreen     bool
}

type DeleteContinuousScreeningObject struct {
	ObjectType     string
	ObjectId       string
	ConfigStableId uuid.UUID
}

type ContinuousScreening struct {
	Id                                uuid.UUID
	OrgId                             uuid.UUID
	ContinuousScreeningConfigId       uuid.UUID
	ContinuousScreeningConfigStableId uuid.UUID
	Provider                          ScreeningProvider
	CaseId                            *uuid.UUID
	ObjectType                        *string
	ObjectId                          *string
	ObjectInternalId                  *uuid.UUID
	OpenSanctionEntityId              *string
	OpenSanctionEntityPayload         json.RawMessage
	OpenSanctionEntityEnriched        bool
	Status                            ScreeningStatus
	TriggerType                       ContinuousScreeningTriggerType
	SearchInput                       json.RawMessage
	IsPartial                         bool
	NumberOfMatches                   int

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (cs *ContinuousScreening) IsObjectTriggered() bool {
	return cs.TriggerType == ContinuousScreeningTriggerTypeObjectAdded ||
		cs.TriggerType == ContinuousScreeningTriggerTypeObjectUpdated
}

func (cs *ContinuousScreening) IsDatasetTriggered() bool {
	return cs.TriggerType == ContinuousScreeningTriggerTypeDatasetUpdated
}

type UpdateContinuousScreeningInput struct {
	Status          *ScreeningStatus
	IsPartial       *bool
	NumberOfMatches *int
	CaseId          *uuid.UUID
}

type CreateContinuousScreening struct {
	// Id is optionally pre-assigned by the caller
	// Repository will generated a new UUID if not provided during insertion
	Id                        uuid.UUID
	Screening                 ScreeningWithMatches
	Config                    ContinuousScreeningConfig
	ObjectType                *string
	ObjectId                  *string
	ObjectInternalId          *uuid.UUID
	OpenSanctionEntityId      *string
	OpenSanctionEntityPayload json.RawMessage
	TriggerType               ContinuousScreeningTriggerType
}

type ContinuousScreeningMatch struct {
	Id                    uuid.UUID
	ContinuousScreeningId uuid.UUID
	OpenSanctionEntityId  string
	Status                ScreeningMatchStatus
	Payload               json.RawMessage
	Enriched              bool
	ReviewedBy            *uuid.UUID
	Metadata              *EntityNoteMetadata
	Comments              []ScreeningMatchComment

	CreatedAt time.Time
	UpdatedAt time.Time
}

// GetScoreFromPayload extracts the match score from the (possibly offloaded) payload. The score
// is not a dedicated column, so it can only be read once the payload has been hydrated.
func (m ContinuousScreeningMatch) GetScoreFromPayload() float64 {
	var parsed struct {
		Score float64 `json:"score"`
	}
	if err := json.Unmarshal(m.Payload, &parsed); err != nil {
		return 0
	}
	return parsed.Score
}

type ContinuousScreeningWithMatches struct {
	ContinuousScreening

	Matches []ContinuousScreeningMatch
}

func AttachMatchComments(screenings []ContinuousScreeningWithMatches, list func(matchIds []uuid.UUID) ([]ScreeningMatchComment, error)) error {
	matches := make(map[string]*ContinuousScreeningMatch)
	matchIds := make([]uuid.UUID, 0)

	for i := range screenings {
		for j := range screenings[i].Matches {
			match := &screenings[i].Matches[j]

			matches[match.Id.String()] = match
			matchIds = append(matchIds, match.Id)
		}
	}

	if len(matchIds) == 0 {
		return nil
	}

	comments, err := list(matchIds)
	if err != nil {
		return err
	}

	for _, comment := range comments {
		if match, ok := matches[comment.MatchId]; ok {
			match.Comments = append(match.Comments, comment)
		}
	}

	return nil
}

const ContinuousScreeningSortingCreatedAt SortingField = SortingFieldCreatedAt

// Used as a prefix for the screening indexer endpoints and for the URL building functions
const ScreeningIndexerKey = "screening-indexer"

type ContinuousScreeningMonitoredObject struct {
	Id             uuid.UUID
	ObjectType     string
	ObjectId       string
	ConfigStableId uuid.UUID
	CreatedAt      time.Time
}

type ContinuousScreeningDataModelMapping struct {
	Entity     string
	Properties map[string]string
}

type ListMonitoredObjectsFilters struct {
	ObjectTypes     []string    // Optional: filter by object types
	ObjectIds       []string    // Optional: filter by object IDs
	ConfigStableIds []uuid.UUID // Optional: filter by config stable IDs
	StartDate       *time.Time  // Optional: filter objects created on/after this date
	EndDate         *time.Time  // Optional: filter objects created on/before this date
}

type ContinuousScreeningDatasetUpdate struct {
	Id            uuid.UUID
	DatasetName   string
	Version       string
	DeltaFilePath string
	TotalItems    int
	CreatedAt     time.Time
}

type ContinuousScreeningDatasetUpdateJobCounts struct {
	Completed      int
	Processing     int
	Pending        int
	Failed         int
	Total          int
	ItemsProcessed int
	ItemsTotal     int
}

// ContinuousScreeningDatasetUpdateEnriched is a stored dataset-update row (from the
// continuous_screening_dataset_updates table) completed with fresh data from the provider
// catalog (Title, LiveVersion, IsCurrent) and aggregated processing job status for the org.
type ContinuousScreeningDatasetUpdateEnriched struct {
	ContinuousScreeningDatasetUpdate
	// Fresh, from the provider catalog. Left zero-valued when the dataset is no longer
	// loaded upstream (still a valid processing-history row).
	Title       string
	LiveVersion string
	IsCurrent   bool
	// Aggregated processing status for this dataset update and org. Status defaults to Pending
	// when no job exists yet.
	Status     ContinuousScreeningUpdateJobStatus
	Completion ContinuousScreeningDatasetUpdateJobCounts
}

type CreateContinuousScreeningDatasetUpdate struct {
	DatasetName   string
	Version       string
	DeltaFilePath string // In our storage
	TotalItems    int
}

type ContinuousScreeningUpdateJobStatus int

const (
	ContinuousScreeningUpdateJobStatusUnknown ContinuousScreeningUpdateJobStatus = iota
	ContinuousScreeningUpdateJobStatusPending
	ContinuousScreeningUpdateJobStatusProcessing
	ContinuousScreeningUpdateJobStatusCompleted
	ContinuousScreeningUpdateJobStatusFailed
	ContinuousScreeningUpdateJobStatusSkipped
)

func ContinuousScreeningUpdateJobStatusFrom(s string) ContinuousScreeningUpdateJobStatus {
	switch s {
	case "pending":
		return ContinuousScreeningUpdateJobStatusPending
	case "processing":
		return ContinuousScreeningUpdateJobStatusProcessing
	case "completed":
		return ContinuousScreeningUpdateJobStatusCompleted
	case "failed":
		return ContinuousScreeningUpdateJobStatusFailed
	case "skipped":
		return ContinuousScreeningUpdateJobStatusSkipped
	}
	return ContinuousScreeningUpdateJobStatusUnknown
}

func (s ContinuousScreeningUpdateJobStatus) String() string {
	switch s {
	case ContinuousScreeningUpdateJobStatusPending:
		return "pending"
	case ContinuousScreeningUpdateJobStatusProcessing:
		return "processing"
	case ContinuousScreeningUpdateJobStatusCompleted:
		return "completed"
	case ContinuousScreeningUpdateJobStatusFailed:
		return "failed"
	case ContinuousScreeningUpdateJobStatusSkipped:
		return "skipped"
	}
	return "unknown"
}

// ContinuousScreeningUpdateJob represents a job to process dataset updates
type ContinuousScreeningUpdateJob struct {
	Id              uuid.UUID
	Provider        ScreeningProvider
	DatasetUpdateId uuid.UUID
	ConfigId        uuid.UUID
	OrgId           uuid.UUID
	Status          ContinuousScreeningUpdateJobStatus
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// StartedAt is set when the job enters `processing`, FinishedAt when it reaches a terminal
	// status. Both are nil before those transitions happen.
	StartedAt  *time.Time
	FinishedAt *time.Time
}

type CreateContinuousScreeningUpdateJob struct {
	Provider        ScreeningProvider
	DatasetUpdateId uuid.UUID
	ConfigId        uuid.UUID
	OrgId           uuid.UUID
}

// ContinuousScreeningUpdateJobSummary is a trimmed, enriched view of an update job,
// exposing the fields relevant to a monitoring/history listing (joined with its
// config, dataset update, processing offset and errors).
//
// JobStart is nil until the job starts processing, and JobEnd is nil until it reaches a terminal
// status, so a non-nil JobEnd means the job is over. A job can have an end without a start when it
// was skipped by the kill switch or rejected for feature access before it ever ran.
type ContinuousScreeningUpdateJobSummary struct {
	Id             uuid.UUID
	Status         ContinuousScreeningUpdateJobStatus
	JobStart       *time.Time // update_job.started_at
	JobEnd         *time.Time // update_job.finished_at
	ConfigName     string
	Description    string
	TotalItems     int
	ReceptionTime  time.Time // dataset_update.created_at
	Version        string
	ItemsProcessed *int // nullable: job_offsets may not exist yet
	Errors         []ContinuousScreeningJobError
}

type ContinuousScreeningClientDataIndexing struct {
	PendingItems int
	Version      string
	IndexVersion *string
	IndexCurrent bool
	Items        Paginated[ContinuousScreeningClientDataIndexingSummary]
}

// ContinuousScreeningClientDataIndexingSummary is one generated full dataset file,
// with the number of client-data items it contains.
type ContinuousScreeningClientDataIndexingSummary struct {
	Id         uuid.UUID // dataset file id, also the keyset pagination cursor
	JobDate    time.Time // full dataset file creation time
	TotalItems int
	Version    string
}

type EnrichedContinuousScreeningUpdateJob struct {
	ContinuousScreeningUpdateJob
	Config        ContinuousScreeningConfig
	DatasetUpdate ContinuousScreeningDatasetUpdate
}

// ContinuousScreeningJobOffset tracks the progress of processing a dataset update
type ContinuousScreeningJobOffset struct {
	Id             uuid.UUID
	UpdateJobId    uuid.UUID
	ByteOffset     int64
	ItemsProcessed int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type CreateContinuousScreeningJobOffset struct {
	UpdateJobId    uuid.UUID
	ByteOffset     int64
	ItemsProcessed int
}

// ContinuousScreeningJobError tracks errors encountered during job processing
type ContinuousScreeningJobError struct {
	Id          uuid.UUID
	UpdateJobId uuid.UUID
	Details     json.RawMessage
	CreatedAt   time.Time
}

type CreateContinuousScreeningJobError struct {
	UpdateJobId uuid.UUID
	Details     json.RawMessage
}

type ContinuousScreeningEnqueueObjectUpdateTask struct {
	MonitoringId       uuid.UUID
	PreviousInternalId string
	NewInternalId      string
}

type ContinuousScreeningRegisterObjectTask struct {
	ObjectId       string
	ConfigStableId uuid.UUID
	NewInternalId  string
	UserId         *string
	ApiKeyId       *string
}

type DeltaTrackOperation int

const (
	DeltaTrackOperationUnknown DeltaTrackOperation = iota
	DeltaTrackOperationAdd
	DeltaTrackOperationUpdate
	DeltaTrackOperationDelete
)

func (o DeltaTrackOperation) String() string {
	switch o {
	case DeltaTrackOperationAdd:
		return "add"
	case DeltaTrackOperationUpdate:
		return "update"
	case DeltaTrackOperationDelete:
		return "delete"
	default:
		return "unknown"
	}
}

func DeltaTrackOperationFrom(s string) DeltaTrackOperation {
	switch s {
	case "add":
		return DeltaTrackOperationAdd
	case "update":
		return DeltaTrackOperationUpdate
	case "delete":
		return DeltaTrackOperationDelete
	default:
		return DeltaTrackOperationUnknown
	}
}

type ContinuousScreeningDatasetFileType int

const (
	ContinuousScreeningDatasetFileTypeUnknown ContinuousScreeningDatasetFileType = iota
	ContinuousScreeningDatasetFileTypeFull
	ContinuousScreeningDatasetFileTypeDelta
)

func ContinuousScreeningDatasetFileTypeFrom(s string) ContinuousScreeningDatasetFileType {
	switch s {
	case "full":
		return ContinuousScreeningDatasetFileTypeFull
	case "delta":
		return ContinuousScreeningDatasetFileTypeDelta
	default:
		return ContinuousScreeningDatasetFileTypeUnknown
	}
}

func (ft ContinuousScreeningDatasetFileType) String() string {
	switch ft {
	case ContinuousScreeningDatasetFileTypeFull:
		return "full"
	case ContinuousScreeningDatasetFileTypeDelta:
		return "delta"
	default:
		return "unknown"
	}
}

type ContinuousScreeningDatasetFile struct {
	Id        uuid.UUID
	OrgId     uuid.UUID
	FileType  ContinuousScreeningDatasetFileType
	Version   string
	FilePath  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ContinuousScreeningDeltaTrack struct {
	Id               uuid.UUID
	OrgId            uuid.UUID
	ObjectType       string
	ObjectId         string
	ObjectInternalId *uuid.UUID
	EntityId         string // ID in Screening Provider DB
	Operation        DeltaTrackOperation
	DatasetFileId    *uuid.UUID
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type EntityNoteMetadata struct {
	ObjectId   string `json:"object_id"`
	ObjectType string `json:"object_type"`
}

// EntityNoteMetadataFromPayload reads which customer an entity of the organization's index stands for, from the
// metadata stored in its notes. It returns nil if the payload holds none.
//
// The customer's own notes are in the same list and may be JSON with the same keys: only our metadata gives back
// the id of the entity. If no note does, the last one that looks like metadata is returned.
func EntityNoteMetadataFromPayload(entityId string, payload []byte) *EntityNoteMetadata {
	// Optimization: Use a specific struct to ignore all other properties and avoid map allocations
	var entity struct {
		Properties struct {
			Notes []string `json:"notes"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(payload, &entity); err != nil {
		return nil
	}

	var found *EntityNoteMetadata
	for _, note := range entity.Properties.Notes {
		var metadata EntityNoteMetadata
		if err := json.Unmarshal([]byte(note), &metadata); err != nil ||
			metadata.ObjectType == "" || metadata.ObjectId == "" {
			continue
		}
		found = &metadata
		if pure_utils.MarbleEntityIdBuilder(metadata.ObjectType, metadata.ObjectId) == entityId {
			break
		}
	}
	return found
}

type CreateContinuousScreeningDeltaTrack struct {
	OrgId            uuid.UUID
	ObjectType       string
	ObjectId         string
	ObjectInternalId *uuid.UUID
	EntityId         string
	Operation        DeltaTrackOperation
}

type CreateContinuousScreeningDatasetFile struct {
	OrgId    uuid.UUID
	FileType ContinuousScreeningDatasetFileType
	Version  string
	FilePath string
}
