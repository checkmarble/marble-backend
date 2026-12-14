package sargen

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// SarSelectionRepository is the subset of the selection repository used here.
type SarSelectionRepository interface {
	ListSarSelection(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) ([]models.SarSelectedObject, error)
	AddSarSelection(ctx context.Context, exec repositories.Executor, objs []models.SarSelectedObject) error
	RemoveSarSelection(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID, refs []models.CaseEntityRef) error
	// ClearSarSelectionAutoAdded turns auto-added objects into analyst choices.
	ClearSarSelectionAutoAdded(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID, refs []models.CaseEntityRef) error
	// Exclusions: auto-added objects the analyst removed, never added back
	// automatically.
	ListSarSelectionExclusions(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID) ([]models.CaseEntityRef, error)
	AddSarSelectionExclusions(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID, refs []models.CaseEntityRef) error
	RemoveSarSelectionExclusions(ctx context.Context, exec repositories.Executor, declarationId uuid.UUID, refs []models.CaseEntityRef) error
}

func caseEntityRef(r core.ObjectRef) models.CaseEntityRef {
	return models.CaseEntityRef{TableName: r.Table, ObjectId: r.ObjectID}
}

func objectRefOf(r models.CaseEntityRef) core.ObjectRef {
	return core.ObjectRef{Table: r.TableName, ObjectID: r.ObjectId}
}

func rowRef(o models.SarSelectedObject) core.ObjectRef {
	return core.ObjectRef{Table: o.TableName, ObjectID: o.ObjectId}
}

// UpdateSelection removes then adds selected objects (frozen snapshots taken
// now) and increments the declaration version, all in one transaction. A stale
// version returns models.ErrSarVersionConflict and writes nothing. Adding an
// already selected object is a no-op, except that adding an auto-added object
// turns it into an analyst choice.
//
// The objects within three links of the analyst's objects, in both directions,
// are added automatically as context-only objects, at most 50 per declaration
// (see recomputeContext); DeclarationState.ContextTruncated tells when the cap
// left some out. Removing a context-only object records an exclusion so that it
// does not come back; adding it explicitly (moving it into the report) turns it
// into an analyst choice and clears the exclusion. Removing an analyst choice
// records an exclusion too, so that it does not come back as context of another
// selected object. Context-only objects no analyst object leads to any more are
// removed with their last analyst object.
func (uc *Usecase) UpdateSelection(ctx context.Context, id uuid.UUID, version int,
	add []core.SelectionAdd, remove []core.ObjectRef,
) (core.DeclarationState, error) {
	removed := make(map[core.ObjectRef]bool, len(remove))
	for _, r := range remove {
		removed[r] = true
	}
	seenAdd := make(map[core.ObjectRef]bool, len(add))
	uniqueAdd := make([]core.SelectionAdd, 0, len(add))
	for _, a := range add {
		if removed[a.Ref] {
			return core.DeclarationState{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
				"object %s/%s cannot be added and removed at the same time", a.Ref.Table, a.Ref.ObjectID)
		}
		if seenAdd[a.Ref] {
			continue
		}
		seenAdd[a.Ref] = true
		uniqueAdd = append(uniqueAdd, a)
	}
	add = uniqueAdd

	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	if d.Version != version {
		return core.DeclarationState{}, models.ErrSarVersionConflict
	}
	orgId := d.OrganizationId // checked equal to the credentials' organization

	if len(add) == 0 && len(remove) == 0 {
		return uc.buildState(ctx, exec, d) // nothing to change: no version bump
	}

	// A frozen selection refuses the change anyway: do not pay for the reads of
	// the additions or of the parent traversal first (the transaction below
	// checks again, under the lock).
	if err := uc.refuseIfSelectionFrozen(ctx, exec, id); err != nil {
		return core.DeclarationState{}, err
	}

	// Current selection (read from the database: the frozen copies are never
	// read again from the source) and data model.
	ctxData, err := uc.loadSelectionContext(ctx, exec, orgId, d)
	if err != nil {
		return core.DeclarationState{}, err
	}
	exclusionList, err := uc.selectionRepo.ListSarSelectionExclusions(ctx, exec, id)
	if err != nil {
		return core.DeclarationState{}, err
	}
	excluded := make(map[core.ObjectRef]bool, len(exclusionList))
	for _, e := range exclusionList {
		excluded[objectRefOf(e)] = true
	}

	// Removals: explicit ones (a selected object records an exclusion); the
	// auto-added parents nothing leads to any more are found below.
	var removeRefs, addExclusions []models.CaseEntityRef
	remaining := make(map[core.ObjectRef]models.SarSelectedObject, len(ctxData.selected))
	for ref, o := range ctxData.selected {
		remaining[ref] = o
	}
	for _, r := range remove {
		if _, ok := remaining[r]; ok {
			// Only a selected object is removed: removing anything else changes
			// nothing and must not bump the version.
			removeRefs = append(removeRefs, caseEntityRef(r))
			// Whether it was an analyst choice or an auto-added row, an explicit
			// removal is never undone by the recomputation of the parents.
			addExclusions = append(addExclusions, caseEntityRef(r))
			excluded[r] = true
			delete(remaining, r)
		}
	}

	// Additions: analyst choices first, then their direct parents.
	var newRows []models.SarSelectedObject
	var clearAuto, clearExclusions []models.CaseEntityRef
	for _, a := range add {
		if excluded[a.Ref] {
			clearExclusions = append(clearExclusions, caseEntityRef(a.Ref))
			delete(excluded, a.Ref)
		}
		if o, selected := remaining[a.Ref]; selected {
			if o.AutoAdded {
				// An analyst choice from now on: its own parents are followed
				// like those of any addition.
				clearAuto = append(clearAuto, caseEntityRef(a.Ref))
				o.AutoAdded = false
				remaining[a.Ref] = o
			}
			continue
		}
		row, err := uc.snapshotFor(ctx, orgId, ctxData, a)
		if err != nil {
			return core.DeclarationState{}, err
		}
		row.Id = pure_utils.NewId()
		row.DeclarationId = id
		newRows = append(newRows, row)
		remaining[a.Ref] = row
	}
	if len(newRows) == 0 && len(removeRefs) == 0 && len(clearAuto) == 0 && len(clearExclusions) == 0 {
		// The request changes nothing (only objects already selected by the
		// analyst, or nothing selected to remove): no write, no version bump,
		// and no recomputation of the parents either. A parent ingested since
		// the last change joins at the next change of the selection.
		return uc.buildState(ctx, exec, d)
	}
	// The auto-added set is recomputed from every analyst row left (not only the
	// new ones): a parent that several rows lead to stays while one of them does,
	// a parent nothing leads to any more leaves, a new one joins.
	parents, err := uc.recomputeContext(ctx, orgId, ctxData, id, remaining, excluded)
	if err != nil {
		return core.DeclarationState{}, err
	}
	for _, o := range parents.dead {
		removeRefs = append(removeRefs, caseEntityRef(rowRef(o)))
	}
	newRows = append(newRows, parents.added...)

	if len(newRows) == 0 && len(removeRefs) == 0 && len(clearAuto) == 0 {
		st, err := uc.buildState(ctx, exec, d) // everything already selected: no version bump
		st.ContextTruncated = parents.truncated
		return st, err
	}

	var state core.DeclarationState
	err = uc.transactionFactory.Transaction(ctx, func(tx repositories.Transaction) error {
		locked, err := uc.repository.GetSarDeclarationForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := uc.checkDeclarationAccess(ctx, tx, locked); err != nil {
			return err
		}
		if err := requirePending(locked); err != nil {
			return err
		}
		jobs, err := uc.listJobsFailingStale(ctx, tx, id)
		if err != nil {
			return err
		}
		if hasActiveJob(jobs) {
			return ErrGenerationInProgress
		}
		frozen, err := uc.selectionFrozen(ctx, tx, jobs)
		if err != nil {
			return err
		}
		if frozen {
			return ErrSelectionFrozen
		}
		// A failed generation that wrote nothing stays resumable: its tasks, the
		// done read-only ones included, carry snapshots or notes of the old
		// selection, so they are all dropped and the resume replans from the new
		// selection.
		if failed, ok := lastFailedGenerate(jobs); ok {
			if err := uc.dismissQuestionsOfTasks(ctx, tx, id, failed.Id); err != nil {
				return err
			}
			if err := uc.generation.DeleteSarGenerationTasks(ctx, tx, failed.Id); err != nil {
				return err
			}
		}
		if locked.Version != version {
			return models.ErrSarVersionConflict
		}
		if len(removeRefs) > 0 {
			if err := uc.selectionRepo.RemoveSarSelection(ctx, tx, id, removeRefs); err != nil {
				return err
			}
		}
		if err := uc.selectionRepo.AddSarSelectionExclusions(ctx, tx, id, addExclusions); err != nil {
			return err
		}
		if err := uc.selectionRepo.RemoveSarSelectionExclusions(ctx, tx, id, clearExclusions); err != nil {
			return err
		}
		if err := uc.selectionRepo.ClearSarSelectionAutoAdded(ctx, tx, id, clearAuto); err != nil {
			return err
		}
		if len(newRows) > 0 {
			if err := uc.selectionRepo.AddSarSelection(ctx, tx, newRows); err != nil {
				if errors.Is(err, models.ConflictError) {
					return models.NewSarError(models.ConflictError, models.SarCodeAlreadySelected,
						"object already selected for this declaration")
				}
				return err
			}
		}
		newVersion, err := uc.repository.UpdateSarDeclarationDocument(ctx, tx, id, version,
			locked.Document, locked.Analysis, locked.ExtraInfo)
		if err != nil {
			return err
		}
		locked.Version = newVersion
		// Read back in the transaction: once committed, the call succeeds.
		state, err = uc.buildState(ctx, tx, locked)
		return err
	})
	if err != nil {
		return core.DeclarationState{}, err
	}
	state.ContextTruncated = parents.truncated
	return state, nil
}

// dismissQuestionsOfTasks dismisses the open questions and review findings
// raised by the tasks of a job that are about to be deleted: they may be about
// objects the new selection no longer holds.
func (uc *Usecase) dismissQuestionsOfTasks(ctx context.Context, tx repositories.Transaction,
	declarationId, jobId uuid.UUID,
) error {
	tasks, err := uc.generation.ListSarGenerationTaskSummaries(ctx, tx, jobId)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		return nil
	}
	taskIds := make(map[uuid.UUID]bool, len(tasks))
	for _, t := range tasks {
		taskIds[t.Id] = true
	}
	open, err := uc.generation.ListSarQuestions(ctx, tx, declarationId, models.SarQuestionStatusOpen)
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, q := range open {
		if q.TaskId != nil && taskIds[*q.TaskId] {
			ids = append(ids, q.Id)
		}
	}
	// Closed by the system (closedBy nil): a resumed job may ask them again.
	return uc.generation.CloseSarQuestions(ctx, tx, ids, models.SarQuestionStatusDismissed, nil)
}

// snapshotFor checks that the object is reachable and takes its frozen copy.
func (uc *Usecase) snapshotFor(ctx context.Context, orgId uuid.UUID, c selectionContext,
	a core.SelectionAdd,
) (models.SarSelectedObject, error) {
	row := models.SarSelectedObject{TableName: a.Ref.Table, ObjectId: a.Ref.ObjectID}

	if cand, ok := c.candidates[a.Ref]; ok {
		if cand.reason == ReasonTriggerObject {
			// Trigger object: the object recorded in the most recent decision.
			row.Snapshot = utcTimes(cand.data)
			row.Origin = models.SarOriginKindDecision
			decisionId := cand.sourceDecisionId
			row.SourceDecisionId = &decisionId
			return row, nil
		}
		obj, err := uc.readIngested(ctx, orgId, c.dataModel, a.Ref)
		if err != nil {
			return row, err
		}
		row.Snapshot, row.Origin = utcTimes(obj.Data), models.SarOriginKindIngested
		return row, nil
	}

	if a.ReachedFrom == nil {
		return row, models.NewSarErrorf(models.ForbiddenError, models.SarCodeForbidden,
			"object %s/%s is neither a candidate nor reachable from a selected object", a.Ref.Table, a.Ref.ObjectID)
	}
	from := core.ObjectRef{Table: a.ReachedFrom.TableName, ObjectID: a.ReachedFrom.ObjectId}
	fromData, ok := c.dataOf(from)
	if !ok {
		return row, models.NewSarErrorf(models.ForbiddenError, models.SarCodeForbidden,
			"source object %s/%s is neither a candidate nor selected", from.Table, from.ObjectID)
	}
	link, ok := findLink(c.dataModel, from.Table, a.ReachedFrom.Link)
	if !ok || link.TargetTable != a.Ref.Table {
		return row, models.NewSarErrorf(models.ForbiddenError, models.SarCodeForbidden,
			"link %q does not lead from %s to %s", a.ReachedFrom.Link, from.Table, a.Ref.Table)
	}
	obj, err := uc.readIngested(ctx, orgId, c.dataModel, a.Ref)
	if err != nil {
		return row, err
	}
	if !link.reaches(fromData, obj.Data) {
		return row, models.NewSarErrorf(models.ForbiddenError, models.SarCodeForbidden,
			"object %s/%s is not reachable through link %q", a.Ref.Table, a.Ref.ObjectID, a.ReachedFrom.Link)
	}
	row.Snapshot, row.Origin = utcTimes(obj.Data), models.SarOriginKindIngested
	rf := *a.ReachedFrom
	row.ReachedFrom = &rf
	return row, nil
}

// utcTimes returns a copy of data where every time.Time (also inside nested
// maps and slices) is expressed in UTC, so that the frozen copy does not depend
// on the zone of the server or of the database session.
func utcTimes(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	out := make(map[string]any, len(data))
	for k, v := range data {
		out[k] = utcValue(v)
	}
	return out
}

func utcValue(v any) any {
	switch x := v.(type) {
	case time.Time:
		return x.UTC()
	case *time.Time:
		if x == nil {
			return x
		}
		u := x.UTC()
		return &u
	case map[string]any:
		return utcTimes(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = utcValue(e)
		}
		return out
	default:
		return v
	}
}

// readIngested reads one ingested object by object_id; absent -> NotFoundError
// (whether the reader returns an error or an empty list).
func (uc *Usecase) readIngested(ctx context.Context, orgId uuid.UUID, dm models.DataModel,
	ref core.ObjectRef,
) (models.ClientObjectDetail, error) {
	objs, err := uc.ingestedReader.GetIngestedObject(ctx, orgId, &dm, ref.Table, ref.ObjectID, "object_id")
	if err != nil {
		return models.ClientObjectDetail{}, err
	}
	if len(objs) == 0 {
		return models.ClientObjectDetail{}, models.NewSarErrorf(models.NotFoundError, models.SarCodeNotFound,
			"object not found: %s/%s", ref.Table, ref.ObjectID)
	}
	return objs[len(objs)-1], nil
}
