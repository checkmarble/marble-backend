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
	Paths    []Path
	Message  string
	RefId    *uuid.UUID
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
	// Resolved maps each provisional item prefix written in the fills of an
	// UpdateFields call to the real item path it was given (ApplyResult.
	// Resolved). Set by UpdateFields only. AddItem returns the created item path itself,
	// so it needs no mapping.
	Resolved map[Path]Path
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
	// it was reached through).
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
