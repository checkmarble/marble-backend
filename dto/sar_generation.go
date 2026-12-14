package dto

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// ---- formats and spec ----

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

// SarRuleDto describes a rule without its internals (when/then/among).
type SarRuleDto struct {
	Id          string `json:"id"`
	Kind        string `json:"kind"`
	Scope       string `json:"scope,omitempty"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
}

type SarSpecDto struct {
	FormatKey string                   `json:"format_key"`
	Root      *core.Node               `json:"root"`
	CodeLists map[string]core.CodeList `json:"code_lists"`
	Rules     []SarRuleDto             `json:"rules"`
}

func AdaptSarSpecDto(f core.Format) SarSpecDto {
	spec := f.Spec()
	return SarSpecDto{
		FormatKey: f.Key().String(), Root: spec.Root,
		CodeLists: spec.CodeLists,
		Rules: pure_utils.Map(spec.Rules, func(r core.Rule) SarRuleDto {
			sev := string(r.Severity)
			if sev == "" {
				sev = string(core.SeverityBlocking)
			}
			return SarRuleDto{Id: r.ID, Kind: r.Kind, Scope: r.Scope, Description: r.Description, Severity: sev}
		}),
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
	Id           uuid.UUID `json:"id"`
	CaseId       uuid.UUID `json:"case_id"`
	FormatKey    string    `json:"format_key"`
	FormatStatus string    `json:"format_status"`
	Version      int       `json:"version"`
	Analysis     string    `json:"analysis"`
	// NarrativeDraft is the narrative the Case Agent drafted when the analysis
	// was empty at generation ("" when none); NarrativeDraftedAt is null then.
	NarrativeDraft     string     `json:"narrative_draft"`
	NarrativeDraftedAt *time.Time `json:"narrative_drafted_at"`
	ExtraInfo          string     `json:"extra_info"`
	ExportsCount       int        `json:"exports_count"`
	LastExportAt       *time.Time `json:"last_export_at"`
	ActiveJobId        *uuid.UUID `json:"active_job_id"`
	// SelectionFrozen: the selection can never change again (a generation is
	// done, or wrote to the document); a new declaration is needed. While
	// active_job_id is set, the selection is only locked until the job ends.
	SelectionFrozen bool `json:"selection_frozen"`
	// Generation is the last generate job, null when never generated.
	Generation *SarGenerationStateDto `json:"generation"`
	Document   SarDocumentDto         `json:"document"`
	Issues     []SarIssueDto          `json:"issues"`
	Todo       []SarTodoDto           `json:"todo"`
	// Resolved maps provisional item prefixes to the real item paths; only set
	// on the response of a field update.
	Resolved map[string]string `json:"resolved,omitempty"`
	// ContextTruncated is true on the response of a selection update when the
	// context-only objects stopped growing at the cap (50): some objects within
	// reach were left out. Absent otherwise.
	ContextTruncated bool `json:"context_truncated,omitempty"`

	// Life cycle: Pending and In review are current, Filed and Cancelled are
	// history. allowed_actions: the state changes the current user may make.
	Status         string     `json:"status"`
	AllowedActions []string   `json:"allowed_actions"`
	SubmittedAt    *time.Time `json:"submitted_at"`
	SubmittedBy    *uuid.UUID `json:"submitted_by"`
	CancelledAt    *time.Time `json:"cancelled_at"`
	CancelledBy    *uuid.UUID `json:"cancelled_by"`
	CancelReason   *string    `json:"cancel_reason"`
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
	Id          uuid.UUID  `json:"id"`
	CaseId      uuid.UUID  `json:"case_id"`
	FormatKey   string     `json:"format_key"`
	Version     int        `json:"version"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Status      string     `json:"status"`
	CancelledAt *time.Time `json:"cancelled_at"`
}

func AdaptSarDeclarationSummaryDto(d models.SarDeclaration) SarDeclarationSummaryDto {
	return SarDeclarationSummaryDto{
		Id: d.Id, CaseId: d.CaseId, FormatKey: d.FormatKey,
		Version: d.Version, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		Status: string(d.Status), CancelledAt: d.CancelledAt,
	}
}

// ---- life cycle ----

type SarSendForReviewInput struct {
	Version int    `json:"version" binding:"required,min=1"`
	Note    string `json:"note" binding:"max=2000"`
}

// SarSendBackInput: the comment shown to the analyst.
type SarSendBackInput struct {
	Version int    `json:"version" binding:"required,min=1"`
	Comment string `json:"comment" binding:"required,max=2000"`
}

type SarCancelInput struct {
	Version int    `json:"version" binding:"required,min=1"`
	Reason  string `json:"reason" binding:"required,max=2000"`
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

type SarUpdateAnalysisInput struct {
	Version  int    `json:"version" binding:"required,min=1"`
	Analysis string `json:"analysis"`
	// ExtraInfo is limited to 10000 characters.
	ExtraInfo string `json:"extra_info" binding:"max=10000"`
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

type SarExportDto struct {
	Id                 uuid.UUID  `json:"id"`
	DeclarationId      uuid.UUID  `json:"declaration_id"`
	DeclarationVersion int        `json:"declaration_version"`
	Sha256             string     `json:"sha256"`
	CreatedBy          *uuid.UUID `json:"created_by"`
	CreatedAt          time.Time  `json:"created_at"`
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
	// ContextOnly: selected by the system as context of the selected objects
	// (within three links, in both directions). The analyst can remove it, or
	// move it into the report (select it) to have it declared. It is context for
	// the generation, never declared on its own. ReachedFrom is the object and
	// link it was reached through.
	ContextOnly bool               `json:"context_only"`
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
	// ContextOnly: selected by the system as context of the selected objects
	// (not an analyst choice): to read and cite, never declared on its own.
	// ReachedFrom tells which object and link led to it.
	ContextOnly bool      `json:"context_only"`
	CreatedAt   time.Time `json:"created_at"`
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
		ReachedFrom:      AdaptSarReachedFromDto(o.ReachedFrom), ContextOnly: o.AutoAdded, CreatedAt: o.CreatedAt,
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
		Version: d.Version, Analysis: d.Analysis, ExtraInfo: d.ExtraInfo,
		NarrativeDraft: d.NarrativeDraft, NarrativeDraftedAt: d.NarrativeDraftedAt,
		ContextTruncated: st.ContextTruncated,
		ExportsCount:     st.ExportsCount, LastExportAt: st.LastExportAt, ActiveJobId: st.ActiveJobId,
		SelectionFrozen: st.SelectionFrozen,
		Status:          string(d.Status),
		AllowedActions:  pure_utils.Map(st.AllowedActions, func(a models.SarDeclarationAction) string { return string(a) }),
		SubmittedAt:     d.SubmittedAt, SubmittedBy: d.SubmittedBy,
		CancelledAt: d.CancelledAt, CancelledBy: d.CancelledBy, CancelReason: d.CancelReason,
		Document: AdaptSarDocumentDto(st.Doc),
		Issues:   pure_utils.Map(st.Issues, AdaptSarIssueDto),
		Todo: pure_utils.Map(st.Todo, func(t core.TodoItem) SarTodoDto {
			return SarTodoDto{
				Kind: string(t.Kind), Severity: string(t.Severity), Code: t.Code, Message: t.Message, Params: t.Params, RefId: t.RefId,
				Paths: pure_utils.Map(t.Paths, func(p core.Path) string { return string(p) }),
			}
		}),
	}
	if g := st.Generation; g != nil {
		out.Generation = &SarGenerationStateDto{Status: string(g.Status), JobId: g.JobId}
		if g.Error != "" {
			out.Generation.Error = &g.Error
		}
	}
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
		ContextOnly: c.AutoAdded, ReachedFrom: AdaptSarReachedFromDto(c.ReachedFrom),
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

// ---- Data-model mappings (organization settings) ----

type SarMappingFieldDto struct {
	Field    string `json:"field" binding:"required"`
	ItemKind string `json:"item_kind" binding:"required"`
	FactPath string `json:"fact_path" binding:"required"`
}

// SarMappingTableDto: item_kind is the kind of item the table's objects are
// declared as (null or empty: context only); customized is false for a default
// derived from the semantic types of the data model.
type SarMappingTableDto struct {
	Table      string               `json:"table" binding:"required"`
	ItemKind   *string              `json:"item_kind"`
	Customized bool                 `json:"customized"`
	Fields     []SarMappingFieldDto `json:"fields" binding:"max=500,dive"`
}

type SarMappingsDto struct {
	Tables []SarMappingTableDto `json:"tables" binding:"max=500,dive"`
}

func AdaptSarMappingsDto(in []models.SarTableMapping) SarMappingsDto {
	return SarMappingsDto{Tables: pure_utils.Map(in, func(t models.SarTableMapping) SarMappingTableDto {
		out := SarMappingTableDto{
			Table: t.TableName, Customized: t.Customized,
			Fields: pure_utils.Map(t.Fields, func(f models.SarFieldMapping) SarMappingFieldDto {
				return SarMappingFieldDto{Field: f.FieldName, ItemKind: f.ItemKind, FactPath: f.FactPath}
			}),
		}
		if t.ItemKind != "" {
			kind := t.ItemKind
			out.ItemKind = &kind
		}
		return out
	})}
}

func AdaptSarMappingsInput(in SarMappingsDto) []models.SarTableMapping {
	return pure_utils.Map(in.Tables, func(t SarMappingTableDto) models.SarTableMapping {
		out := models.SarTableMapping{
			TableName: t.Table,
			Fields: pure_utils.Map(t.Fields, func(f SarMappingFieldDto) models.SarFieldMapping {
				return models.SarFieldMapping{FieldName: f.Field, ItemKind: f.ItemKind, FactPath: f.FactPath}
			}),
		}
		if t.ItemKind != nil {
			out.ItemKind = *t.ItemKind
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
