package sargen

import (
	"context"
	"slices"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

const (
	// maxAutoAddedPerDeclaration caps the context-only objects of one
	// declaration, whatever the number of explicit additions.
	maxAutoAddedPerDeclaration = 50
	// maxParentReads bounds the object reads of one selection change (the cache
	// absorbs repeated parents; this bounds a very wide selection).
	maxParentReads = 500
)

// readBudget counts the object reads of one selection change.
type readBudget struct {
	used      int
	exhausted bool
}

func (b *readBudget) consume() bool {
	if b.used >= maxParentReads {
		b.exhausted = true
		return false
	}
	b.used++
	return true
}

type parentRead struct {
	ref   core.ObjectRef
	obj   models.ClientObjectDetail
	found bool
}

// contextObjects is the outcome of recomputeContext for one selection change.
type contextObjects struct {
	// added: new context-only rows to insert.
	added []models.SarSelectedObject
	// dead: existing context-only rows no analyst row leads to any more.
	dead []models.SarSelectedObject
	// truncated: the cap or the read budget was reached; some direct parents
	// were left out.
	truncated bool
}

// recomputeContext recomputes the context-only set of a declaration from its
// analyst rows (the rows that are not context-only). A context-only row is a
// direct parent of an analyst row: the object one to-single link of the data
// model leads to from the analyst row's frozen snapshot. Only direct parents are
// added, whatever their table (no semantic filter): going further is the
// analyst's choice, by navigating from the parent (/candidates, /navigate) and
// selecting what they want. Context-only rows never bring their own parents,
// and to-many links are never followed.
//
// A context-only row is context for the generation, never declared on its own,
// even when it is also a candidate of the declaration: only what the analyst
// selects is declared. Selecting it explicitly turns it into an analyst choice.
//
// It returns the parent rows to add and the existing context-only rows nothing
// leads to any more (to remove: a context-only row stays while at least one
// analyst row leads to it).
//
// A parent already selected is found in the selection (by the parent field of
// the link, on the stored snapshots): it is never read again, so the set does
// not depend on later changes of the ingested data. A parent that is not
// selected yet is read once, through the organization of the declaration; one
// that does not exist is skipped. Objects the analyst excluded are never added.
// New analyst rows are walked first, so that a read budget or a cap reached
// affects the parents of the older rows, which are already in the selection,
// rather than those of the new ones.
//
// A parent that is a decision trigger object gets the same snapshot as an
// analyst choice (taken from its decision); any other parent is the data just
// read.
//
// At most maxAutoAddedPerDeclaration rows are context-only in the declaration:
// the existing ones still alive count first, new ones fill what is left, in a
// deterministic order (new analyst rows first, then by table and object id,
// then by link name); truncated tells that something was left out. When the
// read budget is spent, the existing context-only rows that were not found are
// kept: absence of proof is not a removal.
//
// selected holds the selection after the current change, analyst rows
// included; c.selected is the selection before it (to tell new analyst rows).
func (uc *Usecase) recomputeContext(ctx context.Context, orgId uuid.UUID, c selectionContext,
	declarationId uuid.UUID, selected map[core.ObjectRef]models.SarSelectedObject, excluded map[core.ObjectRef]bool,
) (contextObjects, error) {
	dm := c.dataModel

	var newSeeds, oldSeeds []models.SarSelectedObject
	byTable := map[string][]models.SarSelectedObject{}
	for _, o := range selected {
		byTable[o.TableName] = append(byTable[o.TableName], o)
		if o.AutoAdded {
			continue
		}
		if prev, existed := c.selected[rowRef(o)]; existed && !prev.AutoAdded {
			oldSeeds = append(oldSeeds, o)
		} else {
			newSeeds = append(newSeeds, o)
		}
	}
	byRef := func(a, b models.SarSelectedObject) int { return compareRefs(rowRef(a), rowRef(b)) }
	slices.SortFunc(newSeeds, byRef)
	slices.SortFunc(oldSeeds, byRef)

	type newParent struct {
		obj  models.ClientObjectDetail
		from models.SarReachedFrom
	}
	reached := map[core.ObjectRef]bool{}
	pending := map[core.ObjectRef]newParent{}
	var order []core.ObjectRef
	cache := map[string]parentRead{}
	budget := &readBudget{}

	for _, seed := range slices.Concat(newSeeds, oldSeeds) {
		for _, l := range linksOf(dm, seed.TableName) {
			if l.single == nil {
				continue // never to-many links
			}
			if _, known := dm.Tables[l.single.ParentTableName]; !known {
				continue
			}
			read, inSelection := selectedParent(byTable, seed.Snapshot, l)
			if !inSelection {
				if ref, ok := knownParentRef(seed.Snapshot, l); ok {
					if excluded[ref] {
						continue // never added: no need to read it
					}
					if _, dup := pending[ref]; dup {
						continue // already found from another analyst row
					}
				}
				var err error
				if read, err = uc.readParent(ctx, orgId, dm, cache, budget, seed.Snapshot, l); err != nil {
					return contextObjects{}, err
				}
			}
			if !read.found || excluded[read.ref] {
				continue
			}
			if sel, isSelected := selected[read.ref]; isSelected {
				if sel.AutoAdded {
					reached[read.ref] = true
				}
				continue
			}
			if _, dup := pending[read.ref]; dup {
				continue
			}
			pending[read.ref] = newParent{
				obj:  read.obj,
				from: models.SarReachedFrom{TableName: seed.TableName, ObjectId: seed.ObjectId, Link: l.Name},
			}
			order = append(order, read.ref)
		}
	}

	var out contextObjects
	existing := 0
	for r, o := range selected {
		if !o.AutoAdded {
			continue
		}
		existing++
		if !budget.exhausted && !reached[r] {
			out.dead = append(out.dead, o)
		}
	}
	slices.SortFunc(out.dead, byRef)

	room := max(maxAutoAddedPerDeclaration-(existing-len(out.dead)), 0)
	for _, r := range order {
		if len(out.added) >= room {
			out.truncated = true
			break
		}
		p := pending[r]
		from := p.from
		row := models.SarSelectedObject{
			Id:            pure_utils.NewId(),
			DeclarationId: declarationId,
			TableName:     r.Table,
			ObjectId:      r.ObjectID,
			Snapshot:      utcTimes(p.obj.Data),
			Origin:        models.SarOriginKindIngested,
			ReachedFrom:   &from,
			AutoAdded:     true,
		}
		if cand, direct := c.candidates[r]; direct && cand.reason == ReasonTriggerObject {
			// Same snapshot as an analyst choice: from its decision.
			row.Snapshot, row.Origin = utcTimes(cand.data), models.SarOriginKindDecision
			decisionId := cand.sourceDecisionId
			row.SourceDecisionId = &decisionId
		}
		out.added = append(out.added, row)
	}
	out.truncated = out.truncated || budget.exhausted
	return out, nil
}

// knownParentRef returns the parent reached from data through the to-single
// link l without reading it, when the link targets the parent's object_id.
func knownParentRef(data map[string]any, l linkInfo) (core.ObjectRef, bool) {
	if l.single.ParentFieldName != "object_id" {
		return core.ObjectRef{}, false
	}
	value, ok := valueString(data[l.single.ChildFieldName])
	if !ok {
		return core.ObjectRef{}, false
	}
	return core.ObjectRef{Table: l.single.ParentTableName, ObjectID: value}, true
}

// selectedParent resolves the parent reached from data through the to-single
// link l among the selected rows (by the parent field of the link, like the
// engine does), so that it is not read again.
func selectedParent(byTable map[string][]models.SarSelectedObject, data map[string]any, l linkInfo) (parentRead, bool) {
	value, ok := valueString(data[l.single.ChildFieldName])
	if !ok {
		return parentRead{}, false
	}
	for _, o := range byTable[l.single.ParentTableName] {
		got, has := valueString(o.Snapshot[l.single.ParentFieldName])
		if l.single.ParentFieldName == "object_id" {
			got, has = o.ObjectId, true
		}
		if has && got == value {
			return parentRead{ref: rowRef(o), obj: models.ClientObjectDetail{Data: o.Snapshot}, found: true}, true
		}
	}
	return parentRead{}, false
}

// readParent reads the parent reached from data through the to-single link l.
// Reads are cached for the duration of one selection change. A missing parent
// is not an error.
func (uc *Usecase) readParent(ctx context.Context, orgId uuid.UUID, dm models.DataModel,
	cache map[string]parentRead, budget *readBudget, data map[string]any, l linkInfo,
) (parentRead, error) {
	value, ok := valueString(data[l.single.ChildFieldName])
	if !ok {
		return parentRead{}, nil
	}
	key := l.single.ParentTableName + "\x00" + l.single.ParentFieldName + "\x00" + value
	if r, hit := cache[key]; hit {
		return r, nil
	}
	if !budget.consume() {
		return parentRead{}, nil // read budget spent: nothing more is read
	}
	objs, err := uc.ingestedReader.GetIngestedObject(ctx, orgId, &dm,
		l.single.ParentTableName, value, l.single.ParentFieldName)
	if err != nil && !errors.Is(err, models.NotFoundError) {
		return parentRead{}, err
	}
	var r parentRead
	if err == nil && len(objs) > 0 {
		obj := objs[len(objs)-1]
		if id, ok := objectIdOf(obj.Data); ok {
			r = parentRead{ref: core.ObjectRef{Table: l.single.ParentTableName, ObjectID: id}, obj: obj, found: true}
		}
	}
	cache[key] = r
	return r, nil
}

func compareRefs(a, b core.ObjectRef) int {
	if c := strings.Compare(a.Table, b.Table); c != 0 {
		return c
	}
	return strings.Compare(a.ObjectID, b.ObjectID)
}
