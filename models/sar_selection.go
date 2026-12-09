package models

import (
	"time"

	"github.com/google/uuid"
)

// SarSnapshotOrigin says where the frozen copy of a selected object comes
// from. The object itself is found again through TableName and ObjectId.
type SarSnapshotOrigin string

const (
	// SarOriginKindDecision: the trigger object of a decision, copied from the
	// payload stored in the decision (the most recent one when several decisions
	// share the object). This data may never have been ingested in the client
	// database; it is used for every trigger object, ingested or not, because it
	// is what the scenario evaluated. The decision is recorded in
	// SarSelectedObject.SourceDecisionId.
	SarOriginKindDecision SarSnapshotOrigin = "decision"
	// SarOriginKindIngested: an object read from the client database (ingested
	// data) at selection time: any selected object that is not a decision
	// trigger object (pivots, case entities, objects reached through a link,
	// automatically added parents).
	SarOriginKindIngested SarSnapshotOrigin = "ingested"
)

// SarSelectedObject is an object the analyst selected as input of a
// declaration. Snapshot is a frozen copy of the object's data taken at
// selection time: it never changes afterwards, even if the source is deleted.
type SarSelectedObject struct {
	Id            uuid.UUID
	DeclarationId uuid.UUID
	TableName     string
	ObjectId      string
	Snapshot      map[string]any
	Origin        SarSnapshotOrigin
	// SourceDecisionId is the decision the snapshot was copied from: set when
	// Origin is SarOriginKindDecision, nil otherwise.
	SourceDecisionId *uuid.UUID
	ReachedFrom      *SarReachedFrom // nil for a direct candidate
	// AutoAdded is true when the server added the object on its own as a
	// direct parent (one to-single link away) of an analyst choice. Such an
	// object is context to read and cite, never declared on its own: only an
	// analyst choice is declared. Selecting it explicitly makes it one.
	AutoAdded bool
	CreatedAt time.Time
}

// SarReachedFrom records the object and link through which a selected object
// was reached. For an auto-added object it is display information only (« lié à
// X »): Table/ObjectId is the analyst choice it was added as a direct parent of,
// and Link the to-single link of Table that leads to it. It never decides
// whether the object stays selected (another analyst choice may lead to it).
type SarReachedFrom struct {
	TableName string `json:"table"` //nolint:tagliatelle
	ObjectId  string `json:"object_id"`
	Link      string `json:"link"`
}
