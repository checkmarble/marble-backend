package dto

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// ---- formats ----

type SarFormatDto struct {
	FormatKey string `json:"format_key"`
	Family    string `json:"family"`
	Country   string `json:"country"`
	Version   string `json:"version"`
	Status    string `json:"status"`
}

func AdaptSarFormatDto(f core.Format) SarFormatDto {
	k := f.Key()
	return SarFormatDto{
		FormatKey: k.String(), Family: k.Family, Country: k.Country, Version: k.Version,
		Status: string(f.Status()),
	}
}

// ---- org settings ----

type SarOrgSettingsInput struct {
	Values map[string]string `json:"values" binding:"required"`
}

type SarIssueDto struct {
	Path     string            `json:"path"`
	Code     string            `json:"code"`
	Message  string            `json:"message"`
	Severity string            `json:"severity"`
	RuleId   string            `json:"rule_id,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
}

func AdaptSarIssueDto(i core.Issue) SarIssueDto {
	return SarIssueDto{Path: string(i.Path), Code: i.Code, Message: i.Message, Severity: string(i.Severity), RuleId: i.RuleID, Params: i.Params}
}

// SarOrgSettingsDto: Missing and Invalid are the required setting paths without
// a value or with a blocked value; Complete is true when generation may start
// for settings reasons. Issues are all the problems of the stored values.
type SarOrgSettingsDto struct {
	Values   map[string]string `json:"values"`
	Issues   []SarIssueDto     `json:"issues"`
	Missing  []string          `json:"missing"`
	Invalid  []string          `json:"invalid"`
	Complete bool              `json:"complete"`
}

// ---- declaration state ----

type SarSourceRefDto struct {
	Table    string `json:"table"`
	ObjectId string `json:"object_id"`
	Field    string `json:"field"`
	RawValue string `json:"raw_value"`
}

// SarComputationDto is the computation behind a computed value. Result is set
// when the analyst corrected the value: it is what the computation gave.
type SarComputationDto struct {
	Name   string   `json:"name"`
	Inputs []string `json:"inputs"`
	Result string   `json:"result,omitempty"`
}

// SarValueDto is one stored value of the document. A manual-clear tombstone
// (empty value, origin manual) is exposed with cleared=true.
type SarValueDto struct {
	Value         string             `json:"value"`
	Origin        string             `json:"origin"`
	Sources       []SarSourceRefDto  `json:"sources"`
	Justification string             `json:"justification,omitempty"`
	Confidence    string             `json:"confidence,omitempty"`
	Reviewed      bool               `json:"reviewed"`
	Computation   *SarComputationDto `json:"computation,omitempty"`
	TaskId        *uuid.UUID         `json:"task_id,omitempty"`
	Cleared       bool               `json:"cleared"`
	HumanValue    bool               `json:"human_value"`
}

type SarObjectRefDto struct {
	Table    string `json:"table"`
	ObjectId string `json:"object_id"`
}

type SarDocumentDto struct {
	Values      map[string]SarValueDto       `json:"values"`
	Items       map[string][]string          `json:"items"`
	ItemSources map[string][]SarObjectRefDto `json:"item_sources"`
}

type SarTodoDto struct {
	Kind     string            `json:"kind"`
	Severity string            `json:"severity"`
	Code     string            `json:"code,omitempty"`
	Paths    []string          `json:"paths"`
	Message  string            `json:"message"`
	Params   map[string]string `json:"params,omitempty"`
	RefId    *uuid.UUID        `json:"ref_id,omitempty"`
}

// SarGenerationStateDto: status is pending, running, done or failed; error is
// the public (English) message of the job.
type SarGenerationStateDto struct {
	Status string    `json:"status"`
	JobId  uuid.UUID `json:"job_id"`
	Error  *string   `json:"error"` // null when the job has no public error
}

type SarDeclarationDto struct {
	Id           uuid.UUID  `json:"id"`
	CaseId       uuid.UUID  `json:"case_id"`
	FormatKey    string     `json:"format_key"`
	FormatStatus string     `json:"format_status"`
	Version      int        `json:"version"`
	ExportsCount int        `json:"exports_count"`
	LastExportAt *time.Time `json:"last_export_at"`
	ActiveJobId  *uuid.UUID `json:"active_job_id"`
	// SelectionFrozen: the selection can never change again (a generation is
	// done, or wrote to the document); a new declaration is needed. While
	// active_job_id is set, the selection is only locked until the job ends.
	SelectionFrozen bool `json:"selection_frozen"`
	// Generation is the last generate job, null when never generated.
	Generation *SarGenerationStateDto `json:"generation"`
	// AnalysisGeneration is the last job that drafted the Analysis section of
	// the structured context, null when there was none.
	AnalysisGeneration *SarGenerationStateDto `json:"analysis_generation"`
	Document           SarDocumentDto         `json:"document"`
	Issues             []SarIssueDto          `json:"issues"`
	Todo               []SarTodoDto           `json:"todo"`
	// Resolved maps provisional item prefixes to the real item paths; only set
	// on the response of a field update.
	Resolved map[string]string `json:"resolved,omitempty"`
	// ContextTruncated is true on the response of a selection update when the
	// auto-added objects stopped growing at the cap (50): some objects within
	// reach were left out. Absent otherwise.
	ContextTruncated bool `json:"context_truncated,omitempty"`

	// Life cycle: Pending is current, Filed and Cancelled are history.
	// allowed_actions: the state changes the current user may make.
	Status         string   `json:"status"`
	AllowedActions []string `json:"allowed_actions"`
	// Filing is set once the SAR is filed, null before.
	Filing       *SarFilingDto `json:"filing"`
	CancelledAt  *time.Time    `json:"cancelled_at"`
	CancelReason *string       `json:"cancel_reason"`

	StructuredContext *SarStructuredContextDto `json:"structured_context"`
}

func adaptSarValueDto(v core.Value) SarValueDto {
	out := SarValueDto{
		Value: v.Value, Origin: string(v.Origin), Justification: v.Justification,
		Confidence: string(v.Confidence), Reviewed: v.Reviewed, TaskId: v.TaskID,
		Sources: pure_utils.Map(v.Sources, func(s core.SourceRef) SarSourceRefDto {
			return SarSourceRefDto{Table: s.Object.Table, ObjectId: s.Object.ObjectID, Field: s.Field, RawValue: s.RawValue}
		}),
		Cleared:    v.Value == "" && v.Origin == core.OriginManual,
		HumanValue: v.Origin == core.OriginManual || v.Reviewed,
	}
	if v.Computation != nil {
		out.Computation = &SarComputationDto{
			Name:   v.Computation.Name,
			Inputs: pure_utils.Map(v.Computation.Inputs, func(p core.Path) string { return string(p) }),
			Result: v.Computation.Result,
		}
	}
	return out
}

func AdaptSarDocumentDto(doc *core.Document) SarDocumentDto {
	out := SarDocumentDto{
		Values: map[string]SarValueDto{}, Items: map[string][]string{}, ItemSources: map[string][]SarObjectRefDto{},
	}
	if doc == nil {
		return out
	}
	for p, v := range doc.Values {
		out.Values[string(p)] = adaptSarValueDto(v)
	}
	for _, c := range doc.ItemContainers() {
		keys := doc.ItemKeys(c)
		out.Items[string(c)] = keys
		for _, k := range keys {
			item := core.Path(string(c) + "[" + k + "]")
			refs := doc.ItemSources(item)
			if len(refs) == 0 {
				continue
			}
			out.ItemSources[string(item)] = pure_utils.Map(refs, func(r core.ObjectRef) SarObjectRefDto {
				return SarObjectRefDto{Table: r.Table, ObjectId: r.ObjectID}
			})
		}
	}
	return out
}

// SarDeclarationSummaryDto is one row of the declarations list of a case.
type SarDeclarationSummaryDto struct {
	Id               uuid.UUID  `json:"id"`
	CaseId           uuid.UUID  `json:"case_id"`
	FormatKey        string     `json:"format_key"`
	Version          int        `json:"version"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	Status           string     `json:"status"`
	FiledAt          *string    `json:"filed_at"`
	ReceiptReference *string    `json:"receipt_reference"`
	CancelledAt      *time.Time `json:"cancelled_at"`
	CancelReason     *string    `json:"cancel_reason"`
}

func AdaptSarDeclarationSummaryDto(d models.SarDeclaration) SarDeclarationSummaryDto {
	out := SarDeclarationSummaryDto{
		Id: d.Id, CaseId: d.CaseId, FormatKey: d.FormatKey,
		Version: d.Version, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		Status: string(d.Status), CancelledAt: d.CancelledAt, CancelReason: d.CancelReason,
	}
	if d.Filing != nil {
		out.FiledAt = utils.Ptr(d.Filing.FiledAt.Format(time.DateOnly))
		out.ReceiptReference = utils.Ptr(d.Filing.ReceiptReference)
	}
	return out
}

// ---- life cycle ----

type SarCancelInput struct {
	Version int    `json:"version" binding:"required,min=1"`
	Reason  string `json:"reason" binding:"required,max=2000"`
}

// SarFileInput marks a SAR as filed: filed_at is the date the regulator
// received it (YYYY-MM-DD). The acknowledgment of receipt is optional.
type SarFileInput struct {
	Version          int        `json:"version" binding:"required,min=1"`
	ExportId         uuid.UUID  `json:"export_id" binding:"required"`
	ReceiptReference string     `json:"receipt_reference" binding:"required,max=200"`
	FiledAt          string     `json:"filed_at" binding:"required"`
	AcknowledgmentId *uuid.UUID `json:"acknowledgment_id"`
}

type SarAcknowledgmentDto struct {
	Id          uuid.UUID `json:"id"`
	FileName    string    `json:"file_name"`
	ContentType string    `json:"content_type,omitempty"`
	Size        int64     `json:"size"`
	CreatedAt   time.Time `json:"created_at"`
}

func AdaptSarAcknowledgmentDto(a models.SarAcknowledgment) SarAcknowledgmentDto {
	return SarAcknowledgmentDto{
		Id: a.Id, FileName: a.FileName, ContentType: a.ContentType, Size: a.Size, CreatedAt: a.CreatedAt,
	}
}

type SarFilingDto struct {
	ExportId         uuid.UUID             `json:"export_id"`
	ReceiptReference string                `json:"receipt_reference"`
	FiledAt          string                `json:"filed_at"`
	Acknowledgment   *SarAcknowledgmentDto `json:"acknowledgment"`
}

func adaptSarFilingDto(f *models.SarFiling, a *models.SarAcknowledgment) *SarFilingDto {
	if f == nil {
		return nil
	}
	out := &SarFilingDto{
		ExportId: f.ExportId, ReceiptReference: f.ReceiptReference, FiledAt: f.FiledAt.Format(time.DateOnly),
	}
	if a != nil {
		out.Acknowledgment = utils.Ptr(AdaptSarAcknowledgmentDto(*a))
	}
	return out
}

type SarTransitionDto struct {
	Id         uuid.UUID  `json:"id"`
	Action     string     `json:"action"`
	FromStatus string     `json:"from_status"`
	ToStatus   string     `json:"to_status"`
	ActorId    *uuid.UUID `json:"actor_id"`
	CreatedAt  time.Time  `json:"created_at"`
	Note       string     `json:"note,omitempty"`
	ExportId   *uuid.UUID `json:"export_id,omitempty"`
}

func AdaptSarTransitionDto(t models.SarDeclarationTransition) SarTransitionDto {
	return SarTransitionDto{
		Id: t.Id, Action: string(t.Action), FromStatus: string(t.FromStatus), ToStatus: string(t.ToStatus),
		ActorId: t.ActorId, CreatedAt: t.CreatedAt, Note: t.Note, ExportId: t.ExportId,
	}
}

// ---- requests ----

type SarCreateDeclarationInput struct {
	FormatKey string `json:"format_key" binding:"required"`
}

// SarFieldInput carries only a path and a value: the client never sets
// origin, sources or reviewed (the usecase forces origin manual).
type SarFieldInput struct {
	Path  string `json:"path" binding:"required"`
	Value string `json:"value"`
}

type SarUpdateFieldsInput struct {
	Version int             `json:"version" binding:"required,min=1"`
	Fields  []SarFieldInput `json:"fields" binding:"required,min=1,max=500,dive"`
}

// AdaptSarFills maps path+value only to core.Fill (no origin/sources/reviewed).
func AdaptSarFills(in []SarFieldInput) []core.Fill {
	return pure_utils.Map(in, func(f SarFieldInput) core.Fill {
		return core.Fill{Path: core.Path(f.Path), Value: f.Value}
	})
}

type SarAddItemInput struct {
	Version   int    `json:"version" binding:"required,min=1"`
	Container string `json:"container" binding:"required"`
}

type SarAddItemResponse struct {
	Item  string            `json:"item"`
	State SarDeclarationDto `json:"state"`
}

type SarRemoveItemInput struct {
	Version int    `json:"version" binding:"required,min=1"`
	Item    string `json:"item" binding:"required"`
}

type SarMarkReviewedInput struct {
	Version int      `json:"version" binding:"required,min=1"`
	Paths   []string `json:"paths" binding:"required,min=1,max=500"`
}

func AdaptSarPaths(in []string) []core.Path {
	return pure_utils.Map(in, func(p string) core.Path { return core.Path(p) })
}

type SarVersionInput struct {
	Version int `json:"version" binding:"required,min=1"`
}

type SarChooseOptionInput struct {
	Version     int  `json:"version" binding:"required,min=1"`
	OptionIndex *int `json:"option_index" binding:"required,min=0"`
}

// SarAnswerQuestionInput is the free answer to a question: a value for one of
// the question's fields. Path may be omitted when the question has one path.
type SarAnswerQuestionInput struct {
	Version int    `json:"version" binding:"required,min=1"`
	Value   string `json:"value" binding:"required,max=10000"`
	Path    string `json:"path"`
}

// ---- exports ----

// SarExportArtifactDto is a downloadable file of an export: its XML (kind "xml").
type SarExportArtifactDto struct {
	Kind         string `json:"kind"`
	FileName     string `json:"file_name"`
	DownloadPath string `json:"download_path"`
}

type SarExportDto struct {
	Id                 uuid.UUID              `json:"id"`
	DeclarationId      uuid.UUID              `json:"declaration_id"`
	DeclarationVersion int                    `json:"declaration_version"`
	Sha256             string                 `json:"sha256"`
	CreatedBy          *uuid.UUID             `json:"created_by"`
	CreatedAt          time.Time              `json:"created_at"`
	Artifacts          []SarExportArtifactDto `json:"artifacts"`
}

// SarExportSnapshotDto is the document saved with an export, for the Report
// recap: later edits of the declaration never change it.
type SarExportSnapshotDto struct {
	ExportId           uuid.UUID      `json:"export_id"`
	DeclarationVersion int            `json:"declaration_version"`
	FormatKey          string         `json:"format_key"`
	Document           SarDocumentDto `json:"document"`
}

func AdaptSarExportSnapshotDto(e models.SarDeclarationExport, formatKey string, doc *core.Document) SarExportSnapshotDto {
	return SarExportSnapshotDto{
		ExportId: e.Id, DeclarationVersion: e.DeclarationVersion, FormatKey: formatKey,
		Document: AdaptSarDocumentDto(doc),
	}
}

func AdaptSarExportDto(e models.SarDeclarationExport) SarExportDto {
	return SarExportDto{
		Id: e.Id, DeclarationId: e.DeclarationId, DeclarationVersion: e.DeclarationVersion,
		Sha256: e.Sha256, CreatedBy: e.CreatedBy, CreatedAt: e.CreatedAt,
		Artifacts: []SarExportArtifactDto{{
			Kind:         "xml",
			FileName:     fmt.Sprintf("%s-%s.xml", e.DeclarationId, e.Id),
			DownloadPath: fmt.Sprintf("/sar-declarations/%s/exports/%s/download", e.DeclarationId, e.Id),
		}},
	}
}

// ---- selection, candidates, navigation ----

type SarLinkOptionDto struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	TargetTable string `json:"target_table"`
}

type SarCandidateDto struct {
	Table    string             `json:"table"`
	ObjectId string             `json:"object_id"`
	Reason   string             `json:"reason"`
	Data     map[string]any     `json:"data"`
	Links    []SarLinkOptionDto `json:"links"`
	Selected bool               `json:"selected"`
	// AutoAdded: selected by the system as context of the selected objects
	// (a direct parent of one of them). The analyst can remove it, or
	// move it into the report (select it) to have it declared. It is context for
	// the generation, never declared on its own. ReachedFrom is the object and
	// link it was reached through.
	AutoAdded   bool               `json:"auto_added"`
	ReachedFrom *SarReachedFromDto `json:"reached_from"`
}

type SarNavigateResponse struct {
	Objects    []SarCandidateDto `json:"objects"`
	NextCursor *string           `json:"next_cursor"`
}

type SarReachedFromDto struct {
	Table    string `json:"table" binding:"required"`
	ObjectId string `json:"object_id" binding:"required"`
	Link     string `json:"link" binding:"required"`
}

type SarSelectionAddInput struct {
	Table       string             `json:"table" binding:"required"`
	ObjectId    string             `json:"object_id" binding:"required"`
	ReachedFrom *SarReachedFromDto `json:"reached_from"`
}

type SarSelectionRemoveInput struct {
	Table    string `json:"table" binding:"required"`
	ObjectId string `json:"object_id" binding:"required"`
}

type SarUpdateSelectionInput struct {
	Version int                       `json:"version" binding:"required,min=1"`
	Add     []SarSelectionAddInput    `json:"add" binding:"max=200,dive"`
	Remove  []SarSelectionRemoveInput `json:"remove" binding:"max=200,dive"`
}

func AdaptSarSelectionRemovals(in []SarSelectionRemoveInput) []core.ObjectRef {
	return pure_utils.Map(in, func(r SarSelectionRemoveInput) core.ObjectRef {
		return core.ObjectRef{Table: r.Table, ObjectID: r.ObjectId}
	})
}

type SarSelectedObjectDto struct {
	Table    string         `json:"table"`
	ObjectId string         `json:"object_id"`
	Snapshot map[string]any `json:"snapshot"`
	Origin   string         `json:"origin"`
	// SourceDecisionId is the decision the snapshot was copied from (origin
	// "decision"); null for an object read from the ingested data.
	SourceDecisionId *uuid.UUID         `json:"source_decision_id"`
	ReachedFrom      *SarReachedFromDto `json:"reached_from"`
	// AutoAdded: selected by the system as context of the selected objects
	// (not an analyst choice): to read and cite, never declared on its own.
	// ReachedFrom tells which object and link led to it.
	AutoAdded bool      `json:"auto_added"`
	CreatedAt time.Time `json:"created_at"`
}

// AdaptSarReachedFromDto adapts the path an auto-added or navigated object was
// reached through (nil when it has none).
func AdaptSarReachedFromDto(r *models.SarReachedFrom) *SarReachedFromDto {
	if r == nil {
		return nil
	}
	return &SarReachedFromDto{Table: r.TableName, ObjectId: r.ObjectId, Link: r.Link}
}

func AdaptSarSelectedObjectDto(o models.SarSelectedObject) SarSelectedObjectDto {
	out := SarSelectedObjectDto{
		Table: o.TableName, ObjectId: o.ObjectId, Snapshot: o.Snapshot, Origin: string(o.Origin),
		SourceDecisionId: o.SourceDecisionId,
		ReachedFrom:      AdaptSarReachedFromDto(o.ReachedFrom), AutoAdded: o.AutoAdded, CreatedAt: o.CreatedAt,
	}
	return out
}

// ---- jobs ----

type SarTaskDto struct {
	Id         uuid.UUID  `json:"id"`
	Kind       string     `json:"kind"`
	TargetPath string     `json:"target_path"`
	Status     string     `json:"status"`
	Attempts   int        `json:"attempts"`
	Error      *string    `json:"error"` // null when the task has no error
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// SarJobDto is a job summary: task input, output and trace are never exposed.
type SarJobDto struct {
	Id            uuid.UUID    `json:"id"`
	DeclarationId uuid.UUID    `json:"declaration_id"`
	Kind          string       `json:"kind"`
	Status        string       `json:"status"`
	Done          int          `json:"done"`
	Total         int          `json:"total"`
	LastError     *string      `json:"last_error"` // null when there is no error
	Attempt       int          `json:"attempt"`
	MaxAttempts   int          `json:"max_attempts"`
	Tasks         []SarTaskDto `json:"tasks"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

// AdaptSarJobDto is for start / resume / review responses (no task detail).
func AdaptSarJobDto(j models.SarGenerationJob, maxAttempts int) SarJobDto {
	return SarJobDto{
		Id: j.Id, DeclarationId: j.DeclarationId, Kind: string(j.Kind), Status: string(j.Status),
		LastError: pure_utils.NilIfZero(j.Error), Attempt: j.Attempt, MaxAttempts: maxAttempts,
		Tasks: []SarTaskDto{}, CreatedAt: j.CreatedAt, UpdatedAt: j.UpdatedAt,
	}
}

// ---- questions ----

// SarQuestionOptionFillDto is a fill of an option: path and value only.
type SarQuestionOptionFillDto struct {
	Path  string `json:"path"`
	Value string `json:"value"`
}

type SarQuestionOptionDto struct {
	Label string                     `json:"label"`
	Fills []SarQuestionOptionFillDto `json:"fills"`
	// RemoveItem is set when choosing the option removes this item of the
	// declaration ("Do not declare" a person kept for its direct involvement).
	// Optional: a front that only shows the labels and posts choose keeps working.
	RemoveItem string `json:"remove_item,omitempty"`
	// Clear lists the fields whose value choosing the option deletes, before the
	// fills are written (a free-text name replaced by a link to a declared person).
	// Optional, like RemoveItem.
	Clear []string `json:"clear,omitempty"`
}

type SarQuestionDto struct {
	Id            uuid.UUID `json:"id"`
	DeclarationId uuid.UUID `json:"declaration_id"`
	Kind          string    `json:"kind"`   // question | review_finding
	Status        string    `json:"status"` // open | resolved | dismissed | replaced (a review finding replaced it)
	// Severity: "major" | "minor" for a review finding; "blocking" for a
	// question that must be answered before the export (omitted otherwise).
	Severity  string                 `json:"severity,omitempty"`
	Paths     []string               `json:"paths"`
	Text      string                 `json:"text"`
	Options   []SarQuestionOptionDto `json:"options"`
	CreatedAt time.Time              `json:"created_at"`
	ClosedAt  *time.Time             `json:"closed_at"`
	// ClosedBy is the user who closed it; null while open or when the system
	// closed it (selection changed, replaced by a review finding).
	ClosedBy *uuid.UUID `json:"closed_by"`
}

// SarIssuesDetails is the details of a 400 that refuses values: the issues
// (path, code, message) of the refused write.
type SarIssuesDetails struct {
	Issues []SarIssueDto `json:"issues"`
}

func (d SarIssuesDetails) MarshalJSON() ([]byte, error) {
	type plain SarIssuesDetails
	return json.Marshal(plain(d))
}

func AdaptSarDeclarationDto(st core.DeclarationState) SarDeclarationDto {
	d := st.Declaration
	out := SarDeclarationDto{
		Id: d.Id, CaseId: d.CaseId, FormatKey: d.FormatKey,
		Version:          d.Version,
		ContextTruncated: st.ContextTruncated,
		ExportsCount:     st.ExportsCount, LastExportAt: st.LastExportAt, ActiveJobId: st.ActiveJobId,
		SelectionFrozen: st.SelectionFrozen,
		Status:          string(d.Status),
		AllowedActions:  pure_utils.Map(st.AllowedActions, func(a models.SarDeclarationAction) string { return string(a) }),
		Filing:          adaptSarFilingDto(d.Filing, st.Acknowledgment),
		CancelledAt:     d.CancelledAt, CancelReason: d.CancelReason,
		StructuredContext: AdaptSarStructuredContextDto(st.StructuredContext),
		Document:          AdaptSarDocumentDto(st.Doc),
		Issues:            pure_utils.Map(st.Issues, AdaptSarIssueDto),
		Todo: pure_utils.Map(st.Todo, func(t core.TodoItem) SarTodoDto {
			return SarTodoDto{
				Kind: string(t.Kind), Severity: string(t.Severity), Code: t.Code, Message: t.Message, Params: t.Params, RefId: t.RefId,
				Paths: pure_utils.Map(t.Paths, func(p core.Path) string { return string(p) }),
			}
		}),
	}
	out.Generation = adaptSarGenerationState(st.Generation)
	out.AnalysisGeneration = adaptSarGenerationState(st.AnalysisGeneration)
	if st.Format != nil {
		out.FormatStatus = string(st.Format.Status())
	}
	if len(st.Resolved) > 0 {
		out.Resolved = make(map[string]string, len(st.Resolved))
		for k, v := range st.Resolved {
			out.Resolved[string(k)] = string(v)
		}
	}
	return out
}

func AdaptSarCandidateDto(c core.Candidate) SarCandidateDto {
	return SarCandidateDto{
		Table: c.Ref.Table, ObjectId: c.Ref.ObjectID, Reason: c.Reason, Data: c.Data, Selected: c.Selected,
		AutoAdded: c.AutoAdded, ReachedFrom: AdaptSarReachedFromDto(c.ReachedFrom),
		Links: pure_utils.Map(c.Links, func(l core.LinkOption) SarLinkOptionDto {
			return SarLinkOptionDto{Name: l.Name, Kind: l.Kind, TargetTable: l.TargetTable}
		}),
	}
}

func AdaptSarNavigateResponse(objs []core.Candidate, next *string) SarNavigateResponse {
	return SarNavigateResponse{Objects: pure_utils.Map(objs, AdaptSarCandidateDto), NextCursor: next}
}

func AdaptSarSelectionAdds(in []SarSelectionAddInput) []core.SelectionAdd {
	return pure_utils.Map(in, func(a SarSelectionAddInput) core.SelectionAdd {
		out := core.SelectionAdd{Ref: core.ObjectRef{Table: a.Table, ObjectID: a.ObjectId}}
		if a.ReachedFrom != nil {
			out.ReachedFrom = &models.SarReachedFrom{
				TableName: a.ReachedFrom.Table, ObjectId: a.ReachedFrom.ObjectId, Link: a.ReachedFrom.Link,
			}
		}
		return out
	})
}

func AdaptSarJobStateDto(s core.JobState) SarJobDto {
	out := AdaptSarJobDto(s.Job, s.MaxAttempts)
	out.Done, out.Total, out.Attempt, out.MaxAttempts = s.Done, s.Total, s.Attempt, s.MaxAttempts
	out.LastError = pure_utils.NilIfZero(s.LastError)
	out.Tasks = pure_utils.Map(s.Tasks, func(t core.TaskSummary) SarTaskDto {
		return SarTaskDto{
			Id: t.Id, Kind: t.Kind, TargetPath: t.TargetPath, Status: string(t.Status), Attempts: t.Attempts,
			Error: pure_utils.NilIfZero(t.Error), StartedAt: t.StartedAt, FinishedAt: t.FinishedAt,
		}
	})
	return out
}

func AdaptSarQuestionDto(q core.Question) SarQuestionDto {
	return SarQuestionDto{
		Id: q.Id, DeclarationId: q.DeclarationId, Kind: string(q.Kind), Status: string(q.Status), Severity: string(q.Severity),
		Paths: pure_utils.Map(q.Paths, func(p core.Path) string { return string(p) }), Text: q.Text,
		Options: pure_utils.Map(q.Options, func(o core.QuestionOption) SarQuestionOptionDto {
			return SarQuestionOptionDto{
				Label: o.Label, RemoveItem: string(o.RemoveItem),
				Clear: pure_utils.Map(o.Clear, func(p core.Path) string { return string(p) }),
				Fills: pure_utils.Map(o.Fills, func(f core.Fill) SarQuestionOptionFillDto {
					return SarQuestionOptionFillDto{Path: string(f.Path), Value: f.Value}
				}),
			}
		}),
		CreatedAt: q.CreatedAt, ClosedAt: q.ClosedAt, ClosedBy: q.ClosedBy,
	}
}

func AdaptSarOrgSettingsDto(s models.SarOrgFormatSettings, issues []core.Issue, ready core.SettingsReadiness) SarOrgSettingsDto {
	values := s.Values
	if values == nil {
		values = map[string]string{}
	}
	paths := func(ps []core.Path) []string {
		return pure_utils.Map(ps, func(p core.Path) string { return string(p) })
	}
	return SarOrgSettingsDto{
		Values: values, Issues: pure_utils.Map(issues, AdaptSarIssueDto),
		Missing: paths(ready.Missing), Invalid: paths(ready.Invalid), Complete: ready.Complete,
	}
}

// ---- Structured context ----

type SarStructuredContextSectionDto struct {
	Text       string     `json:"text"`
	DraftText  *string    `json:"draft_text"`
	Origin     string     `json:"origin"`
	Reviewed   bool       `json:"reviewed"`
	HumanValue bool       `json:"human_value"`
	MaxLength  *int       `json:"max_length"`
	UpdatedAt  *time.Time `json:"updated_at"`
}

type SarStructuredContextDto struct {
	Analysis SarStructuredContextSectionDto `json:"analysis"`
	// Actions is null when the format has no Actions section.
	Actions           *SarStructuredContextSectionDto `json:"actions"`
	ComposedMaxLength *int                            `json:"composed_max_length"`
	ComposedLength    *int                            `json:"composed_length"`
	RewriteSupported  bool                            `json:"rewrite_supported"`
}

func AdaptSarStructuredContextDto(sc *core.StructuredContextView) *SarStructuredContextDto {
	if sc == nil {
		return nil
	}
	adapt := func(s core.StructuredContextSectionView) SarStructuredContextSectionDto {
		return SarStructuredContextSectionDto{
			Text: s.Text, DraftText: s.DraftText, Origin: s.Origin,
			Reviewed: s.Reviewed, HumanValue: s.HumanValue,
			MaxLength: s.MaxLength, UpdatedAt: s.UpdatedAt,
		}
	}
	var actions *SarStructuredContextSectionDto
	if sc.Actions != nil {
		a := adapt(*sc.Actions)
		actions = &a
	}
	return &SarStructuredContextDto{
		Analysis:          adapt(sc.Analysis),
		Actions:           actions,
		ComposedMaxLength: sc.ComposedMaxLength,
		ComposedLength:    sc.ComposedLength,
		RewriteSupported:  sc.RewriteSupported,
	}
}

type SarUpdateStructuredContextInput struct {
	Version int     `json:"version" binding:"required,min=1"`
	Section string  `json:"section" binding:"required"`
	Text    *string `json:"text"`
	Accept  *bool   `json:"accept"`
}

// SarGenerateAnalysisInput is the optional body of POST
// /sar-declarations/:id/structured-context/analysis/generate. Overwrite
// confirms the replacement of an analysis the Case Agent drafted; an analysis
// the analyst wrote is never replaced.
type SarGenerateAnalysisInput struct {
	Overwrite bool `json:"overwrite"`
}

func adaptSarGenerationState(g *core.GenerationState) *SarGenerationStateDto {
	if g == nil {
		return nil
	}
	out := &SarGenerationStateDto{Status: string(g.Status), JobId: g.JobId}
	if g.Error != "" {
		out.Error = &g.Error
	}
	return out
}
