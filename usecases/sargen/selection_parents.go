package sargen

import (
	"context"
	"fmt"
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
	// maxContextDepth is how many links away from an analyst row the context
	// goes, in both directions (to-single parents and to-many children).
	maxContextDepth = 3
	// maxChildrenPerLink bounds the children read through one to-many link of
	// one object: a customer with thousands of transactions must not fill the
	// context on its own.
	maxChildrenPerLink = 10
	// maxParentReads bounds the object reads of one selection change (the cache
	// absorbs repeated neighbours; this bounds a very wide selection).
	maxParentReads = 500
)

// readBudget counts the object reads of one selection change.
type readBudget struct {
	used      int
	exhausted bool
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
	// truncated: the context stopped growing because the cap or the read budget
	// was reached; some objects within reach were left out.
	truncated bool
}

// contextNode is an object the traversal expands: an analyst row, an existing
// context-only row or a new one.
type contextNode struct {
	ref     core.ObjectRef
	data    map[string]any
	pending bool // a new context object (not stored yet)
}

type newContext struct {
	obj  models.ClientObjectDetail
	from models.SarReachedFrom
}

// recomputeContext recomputes the context-only set of a declaration from its
// analyst rows (the rows that are not context-only). A context-only row is an
// object within maxContextDepth links of an analyst row, in both directions:
// the parent a to-single link leads to, the children a to-many link lists
// (at most maxChildrenPerLink per link and object), and so on from each object
// reached. Whatever the table (no semantic filter).
//
// A context-only row is context for the generation, never declared on its
// own, even when it is also a candidate of the declaration: only what the
// analyst selects is declared. Moving it into the report (adding it explicitly)
// turns it into an analyst choice, and its own neighbours are then followed
// like those of any addition.
//
// It returns the rows to add and the existing context-only rows nothing leads to
// any more (to remove: a context-only row stays while at least one analyst row
// reaches it within the depth).
//
// The traversal is breadth first (the nearest objects first, in a
// deterministic order: new analyst rows first, then by table and object id,
// then by link name). A neighbour already selected is found in the selection
// (by the parent field of the link, on the stored snapshots) and its stored
// snapshot is used, so the set does not depend on later changes of the
// ingested data; an existing context-only row is traversed through like a new
// one. One that is not selected yet is read once, through the organization of
// the declaration; one that does not exist is skipped. Objects the analyst
// excluded are never added.
//
// At most maxAutoAddedPerDeclaration rows are context-only in the declaration:
// the existing ones still alive count first, new ones fill what is left in
// traversal order; truncated tells that something was left out. When the read
// budget is spent, the existing context-only rows that were not found are
// kept: absence of proof is not a removal.
//
// A new object that is a decision trigger object gets the same snapshot as an
// analyst choice (taken from its decision); any other is the data just read.
//
// selected holds the selection after the current change, analyst rows
// included; c.selected is the selection before it (to tell new analyst rows).
func (uc *Usecase) recomputeContext(ctx context.Context, orgId uuid.UUID, c selectionContext,
	declarationId uuid.UUID, selected map[core.ObjectRef]models.SarSelectedObject, excluded map[core.ObjectRef]bool,
) (contextObjects, error) {
	dm := c.dataModel

	var newSeeds, oldSeeds []models.SarSelectedObject
	byTable := map[string][]models.SarSelectedObject{}
	existingAuto := 0
	for _, o := range selected {
		byTable[o.TableName] = append(byTable[o.TableName], o)
		if o.AutoAdded {
			existingAuto++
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
	for table := range byTable {
		slices.SortFunc(byTable[table], byRef)
	}

	reached := map[core.ObjectRef]bool{}
	pending := map[core.ObjectRef]newContext{}
	visited := map[core.ObjectRef]bool{}
	var order []core.ObjectRef
	cache := map[string][]parentRead{}
	budget := &readBudget{}
	truncated := false

	var frontier []contextNode
	for _, seed := range slices.Concat(newSeeds, oldSeeds) {
		visited[rowRef(seed)] = true
		frontier = append(frontier, contextNode{ref: rowRef(seed), data: seed.Snapshot})
	}

	for depth := 1; depth <= maxContextDepth && len(frontier) > 0; depth++ {
		var next []contextNode
		for _, n := range frontier {
			if n.pending && len(pending) >= maxAutoAddedPerDeclaration && len(reached) >= existingAuto {
				continue // the new objects cannot all fit and every existing context row is already reached
			}
			for _, l := range linksOf(dm, n.ref.Table) {
				neighbours, err := uc.neighboursOf(ctx, orgId, dm, cache, budget, byTable, visited, excluded, n, l)
				if err != nil {
					return contextObjects{}, err
				}
				for _, nb := range neighbours {
					if !nb.found || excluded[nb.ref] || visited[nb.ref] {
						continue
					}
					visited[nb.ref] = true
					if sel, isSelected := selected[nb.ref]; isSelected {
						if sel.AutoAdded {
							reached[nb.ref] = true
							next = append(next, contextNode{ref: nb.ref, data: sel.Snapshot})
						}
						continue
					}
					// If this context object is a decision trigger, expand its decision
					// snapshot so traversal matches what will be stored.
					data := nb.obj.Data
					if cand, direct := c.candidates[nb.ref]; direct && cand.reason == ReasonTriggerObject {
						data = cand.data
					}
					if len(pending) >= maxAutoAddedPerDeclaration {
						truncated = true
						if depth < maxContextDepth && len(reached) < existingAuto {
							// Keep traversing within the read budget so existing context
							// reachable through this node is not wrongly marked dead.
							next = append(next, contextNode{ref: nb.ref, data: data, pending: true})
						}
						continue
					}
					pending[nb.ref] = newContext{
						obj:  nb.obj,
						from: models.SarReachedFrom{TableName: n.ref.Table, ObjectId: n.ref.ObjectID, Link: l.Name},
					}
					order = append(order, nb.ref)
					next = append(next, contextNode{ref: nb.ref, data: data, pending: true})
				}
			}
		}
		frontier = next
	}

	var out contextObjects
	complete := !budget.exhausted
	existing := 0
	for r, o := range selected {
		if !o.AutoAdded {
			continue
		}
		existing++
		if complete && !reached[r] {
			out.dead = append(out.dead, o)
		}
	}
	slices.SortFunc(out.dead, byRef)

	room := max(maxAutoAddedPerDeclaration-(existing-len(out.dead)), 0)
	for _, r := range order {
		if len(out.added) >= room {
			truncated = true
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
	out.truncated = truncated || budget.exhausted
	return out, nil
}

// neighboursOf lists the objects the link l leads to from n: the parent of a
// to-single link, the first children of a to-many one.
func (uc *Usecase) neighboursOf(ctx context.Context, orgId uuid.UUID, dm models.DataModel,
	cache map[string][]parentRead, budget *readBudget, byTable map[string][]models.SarSelectedObject,
	visited, excluded map[core.ObjectRef]bool, n contextNode, l linkInfo,
) ([]parentRead, error) {
	if l.single == nil {
		selectedKids := selectedChildren(byTable, n, l)
		liveKids, err := uc.readChildren(ctx, orgId, dm, cache, budget, n.data, l)
		if err != nil {
			return nil, err
		}
		return append(selectedKids, liveKids...), nil
	}
	if _, known := dm.Tables[l.single.ParentTableName]; !known {
		return nil, nil
	}
	if read, inSelection := selectedParent(byTable, n.data, l); inSelection {
		return []parentRead{read}, nil
	}
	if ref, ok := knownParentRef(n.data, l); ok && (excluded[ref] || visited[ref]) {
		return nil, nil // never added, or found from another object: no need to read it
	}
	read, err := uc.readParent(ctx, orgId, dm, cache, budget, n.data, l)
	if err != nil {
		return nil, err
	}
	return []parentRead{read}, nil
}

// readChildren reads the first maxChildrenPerLink children listed by the
// to-many link l from data. Reads are cached for the duration of one selection
// change. A link that cannot be read (no source value) leads nowhere.
func (uc *Usecase) readChildren(ctx context.Context, orgId uuid.UUID, dm models.DataModel,
	cache map[string][]parentRead, budget *readBudget, data map[string]any, l linkInfo,
) ([]parentRead, error) {
	sourceValue, ok := data[l.nav.SourceFieldName]
	if !ok || sourceValue == nil {
		return nil, nil
	}
	targetField, ok := dm.Tables[l.nav.TargetTableName].Fields[l.nav.FilterFieldName]
	if !ok {
		return nil, nil
	}
	filter, err := filterValue(targetField.DataType, sourceValue)
	if err != nil {
		return nil, nil // a value the target field cannot be filtered on: no children
	}
	key := "children\x00" + l.nav.SourceTableName + "\x00" + l.nav.TargetTableName + "\x00" +
		l.nav.FilterFieldName + "\x00" + l.nav.OrderingFieldName + "\x00" + fmt.Sprint(sourceValue)
	if r, hit := cache[key]; hit {
		return r, nil
	}
	if budget.used >= maxParentReads {
		budget.exhausted = true
		return nil, nil
	}
	budget.used++
	objs, _, _, err := uc.ingestedReader.ReadIngestedClientObjects(ctx, orgId, l.nav.TargetTableName,
		models.ClientDataListRequestBody{
			ExplorationOptions: models.ExplorationOptions{
				SourceTableName:   l.nav.SourceTableName,
				FilterFieldName:   l.nav.FilterFieldName,
				FilterFieldValue:  filter,
				OrderingFieldName: l.nav.OrderingFieldName,
			},
			Limit: maxChildrenPerLink,
		})
	if err != nil && !errors.Is(err, models.NotFoundError) {
		return nil, err
	}
	var out []parentRead
	for _, o := range objs {
		if id, ok := objectIdOf(o.Data); ok {
			out = append(out, parentRead{ref: core.ObjectRef{Table: l.nav.TargetTableName, ObjectID: id}, obj: o, found: true})
		}
	}
	cache[key] = out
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

// selectedChildren resolves the children reached from n through the to-many
// link l among the selected rows (on their frozen snapshots), so that later
// ingestion changes or live-query limits cannot drop existing context.
func selectedChildren(byTable map[string][]models.SarSelectedObject, n contextNode, l linkInfo) []parentRead {
	srcVal, ok := valueString(n.data[l.nav.SourceFieldName])
	if l.nav.SourceFieldName == "object_id" {
		srcVal, ok = n.ref.ObjectID, n.ref.ObjectID != ""
	}
	if !ok {
		return nil
	}
	var out []parentRead
	for _, o := range byTable[l.nav.TargetTableName] {
		got, has := valueString(o.Snapshot[l.nav.FilterFieldName])
		if l.nav.FilterFieldName == "object_id" {
			got, has = o.ObjectId, o.ObjectId != ""
		}
		if has && got == srcVal {
			out = append(out, parentRead{ref: rowRef(o), obj: models.ClientObjectDetail{Data: o.Snapshot}, found: true})
		}
	}
	return out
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
	cache map[string][]parentRead, budget *readBudget, data map[string]any, l linkInfo,
) (parentRead, error) {
	value, ok := valueString(data[l.single.ChildFieldName])
	if !ok {
		return parentRead{}, nil
	}
	key := l.single.ParentTableName + "\x00" + l.single.ParentFieldName + "\x00" + value
	if r, hit := cache[key]; hit {
		return r[0], nil
	}
	if budget.used >= maxParentReads {
		budget.exhausted = true
		return parentRead{}, nil // read budget spent: nothing more is read
	}
	budget.used++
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
	cache[key] = []parentRead{r}
	return r, nil
}

func compareRefs(a, b core.ObjectRef) int {
	if c := strings.Compare(a.Table, b.Table); c != 0 {
		return c
	}
	return strings.Compare(a.ObjectID, b.ObjectID)
}
