package engine

import (
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// AllowedSources builds core.ApplyOptions.AllowedSources: a fill on target may
// cite the item sources of every ancestor item of target (the item itself
// included) and the selected objects linked to them by a data-model link (one
// hop, either direction). Items still to be created (`[+x]` keys) carry no
// item sources of their own: when no ancestor item has any, the task inputs
// (fallback) are the allowed objects. The doc is read at call time, so the
// function follows the document being filled. Used by the agent runner (dry
// run) and by the orchestrator (final apply), so both refuse the same sources.
func AllowedSources(doc *core.Document, selection []models.SarSelectedObject, dm models.DataModel,
	fallback []core.ObjectRef,
) func(target core.Path) []core.ObjectRef {
	sc := newScope(selection)
	return func(target core.Path) []core.ObjectRef {
		var base []core.ObjectRef
		for _, item := range ancestorItems(target) {
			base = append(base, doc.ItemSources(item)...)
		}
		if len(base) == 0 {
			base = slices.Clone(fallback)
		}
		out := slices.Clone(base)
		for _, ref := range base {
			for _, o := range linkedObjects(sc, dm, ref) {
				out = append(out, core.ObjectRef{Table: o.TableName, ObjectID: o.ObjectId})
			}
		}
		slices.SortFunc(out, func(a, b core.ObjectRef) int {
			if c := strings.Compare(a.Table, b.Table); c != 0 {
				return c
			}
			return strings.Compare(a.ObjectID, b.ObjectID)
		})
		return slices.Compact(out)
	}
}

// pathInSpec reports whether p names something of the declaration the analyst
// can act on: a node of the format (field, group, item or list) and, for each
// keyed element on the way (an instance of a repeated field included: it is an
// item of the document like any other), an existing element of doc (a
// provisional key, an element created by the same answer, is not checked). Without a spec nothing
// is refused.
func pathInSpec(spec *core.Spec, doc *core.Document, p core.Path) bool {
	if spec == nil {
		return true
	}
	t := p.Template()
	if spec.NodeAt(t) == nil && spec.NodeAt(t+"[]") == nil {
		return false
	}
	for _, item := range ancestorItems(p) {
		if item.HasProvisionalKey() || doc == nil {
			continue
		}
		if !doc.HasItem(item) {
			return false
		}
	}
	return true
}

// ancestorItems returns the item prefixes of p (segments ending with a key).
func ancestorItems(p core.Path) []core.Path {
	segs := strings.Split(string(p), ".")
	var out []core.Path
	for i, s := range segs {
		if strings.HasSuffix(s, "]") {
			out = append(out, core.Path(strings.Join(segs[:i+1], ".")))
		}
	}
	return out
}

// linkedObjects returns the selected objects linked to ref by a data-model
// link: the parent of a belongs-to link held by ref, the selected children
// pointing at ref.
func linkedObjects(sc scope, dm models.DataModel, ref core.ObjectRef) []models.SarSelectedObject {
	src, ok := sc.get(ref.Table, ref.ObjectID)
	if !ok {
		return nil
	}
	var out []models.SarSelectedObject
	for _, table := range dm.Tables {
		for _, link := range table.LinksToSingle {
			if link.ChildTableName == src.TableName {
				if value, has := valueString(src.Snapshot[link.ChildFieldName]); has {
					if parent, sel := findByField(sc, link.ParentTableName, link.ParentFieldName, value); sel {
						out = append(out, parent)
					}
				}
			}
		}
	}
	return append(out, childObjects(sc, dm, ref)...)
}

// childObjects returns the selected objects that hold a belongs-to link to ref.
func childObjects(sc scope, dm models.DataModel, ref core.ObjectRef) []models.SarSelectedObject {
	src, ok := sc.get(ref.Table, ref.ObjectID)
	if !ok {
		return nil
	}
	var out []models.SarSelectedObject
	for _, table := range dm.Tables {
		for _, link := range table.LinksToSingle {
			if link.ParentTableName == src.TableName {
				value, has := valueString(src.Snapshot[link.ParentFieldName])
				if link.ParentFieldName == "object_id" {
					value, has = src.ObjectId, true
				}
				if !has {
					continue
				}
				for _, child := range sc.byTable[link.ChildTableName] {
					if got, ok := valueString(child.Snapshot[link.ChildFieldName]); ok && got == value {
						out = append(out, child)
					}
				}
			}
		}
	}
	return out
}

// StructuredContextFor builds the core.StructuredContext of a selection and its
// data model: the selected objects linked to an object by a data-model link.
func StructuredContextFor(selection []models.SarSelectedObject, dm models.DataModel) core.StructuredContext {
	sc := newScope(selection)
	refs := make([]core.ObjectRef, len(selection))
	snapshots := make(map[core.ObjectRef]map[string]any, len(selection))
	auto := map[core.ObjectRef]bool{}
	semantics := make(map[core.ObjectRef]models.SemanticType, len(selection))
	reachedFrom := map[core.ObjectRef]core.ObjectRef{}
	for i, o := range selection {
		refs[i] = core.ObjectRef{Table: o.TableName, ObjectID: o.ObjectId}
		if o.AutoAdded && o.ReachedFrom != nil {
			reachedFrom[refs[i]] = core.ObjectRef{Table: o.ReachedFrom.TableName, ObjectID: o.ReachedFrom.ObjectId}
		}
		snapshots[refs[i]] = o.Snapshot
		semantics[refs[i]] = dm.Tables[o.TableName].SemanticType
		if o.AutoAdded {
			auto[refs[i]] = true
		}
	}
	refsOf := func(objs []models.SarSelectedObject) []core.ObjectRef {
		var out []core.ObjectRef
		for _, o := range objs {
			out = append(out, core.ObjectRef{Table: o.TableName, ObjectID: o.ObjectId})
		}
		return out
	}
	return core.StructuredContext{
		Selection: refs, Snapshots: snapshots, AutoAdded: auto, ReachedFrom: reachedFrom, Semantics: semantics,
		LinkedObjects: func(ref core.ObjectRef) []core.ObjectRef { return refsOf(linkedObjects(sc, dm, ref)) },
		ChildrenOf:    func(ref core.ObjectRef) []core.ObjectRef { return refsOf(childObjects(sc, dm, ref)) },
	}
}

// analystText is what the analyst wrote: the analysis and the additional
// information.
func analystText(decl models.SarDeclaration) string {
	return strings.TrimSpace(decl.AnalystText() + "\n" + decl.ExtraInfo)
}

// sourcesOutsideSelection lists the ObjectRefs that a structured output added to
// the item sources of the document (after versus before) and that are not in
// the frozen selection.
func sourcesOutsideSelection(before, after *core.Document, sc scope) []core.ObjectRef {
	var bad []core.ObjectRef
	for _, c := range after.ItemContainers() {
		for _, k := range after.ItemKeys(c) {
			item := core.Path(string(c) + "[" + k + "]")
			old := before.ItemSources(item)
			for _, ref := range after.ItemSources(item) {
				if slices.Contains(old, ref) {
					continue
				}
				if _, ok := sc.get(ref.Table, ref.ObjectID); !ok && !slices.Contains(bad, ref) {
					bad = append(bad, ref)
				}
			}
		}
	}
	slices.SortFunc(bad, func(a, b core.ObjectRef) int {
		if c := strings.Compare(a.Table, b.Table); c != 0 {
			return c
		}
		return strings.Compare(a.ObjectID, b.ObjectID)
	})
	return bad
}

// manualValuesChanged lists the paths whose value in before was written by the
// analyst (origin manual) or reviewed, and that changed (value, origin or
// reviewed flag) or disappeared in after. A structured output must leave them
// untouched; the result is sorted.
func manualValuesChanged(before, after *core.Document) []core.Path {
	return manualValuesChangedExcept(before, after, "")
}

// manualValuesChangedFor runs manualValuesChanged while allowing a narrative
// task to fill an empty manual tombstone on the format's analyst leaf (when
// the analyst typed and cleared an analysis before starting generation).
// Nonempty manual values and all other tombstones remain protected.
func manualValuesChangedFor(kind core.TaskKind, spec *core.Spec, before, after *core.Document) []core.Path {
	var allowEmptyTombstone core.Path
	if kind == core.TaskKindNarrative && spec != nil {
		if leaf, err := spec.AnalystLeaf(); err == nil {
			allowEmptyTombstone = leaf
		}
	}
	return manualValuesChangedExcept(before, after, allowEmptyTombstone)
}

func manualValuesChangedExcept(before, after *core.Document, allowEmptyTombstone core.Path) []core.Path {
	var out []core.Path
	for p, old := range before.Values {
		if old.Origin != core.OriginManual && !old.Reviewed {
			continue
		}
		if p == allowEmptyTombstone && old.Value == "" && old.Origin == core.OriginManual {
			continue
		}
		cur, ok := after.Values[p]
		if !ok || cur.Value != old.Value || cur.Origin != old.Origin || cur.Reviewed != old.Reviewed {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// manualValuesMessage is the message of a structured output refused for
// changing values written or reviewed by the analyst.
func manualValuesMessage(paths []core.Path) string {
	list := make([]string, len(paths))
	for i, p := range paths {
		list[i] = string(p)
	}
	return "structured output rejected: it changes values written or reviewed by the analyst: " + strings.Join(list, ", ")
}

// outsideSelectionMessage is the message of a structured output that
// cites objects outside the selection.
func outsideSelectionMessage(bad []core.ObjectRef) string {
	names := make([]string, len(bad))
	for i, r := range bad {
		names[i] = r.Table + "/" + r.ObjectID
	}
	return "object outside the selection: " + strings.Join(names, ", ")
}
