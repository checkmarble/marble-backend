package sargen

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

const (
	ReasonTriggerObject = "trigger_object"
	ReasonPivot         = "pivot"
	ReasonCaseEntity    = "case_entity"
	// ReasonLinked marks an object reached by navigating a link.
	ReasonLinked = "linked"

	LinkKindToSingle = "to_single"
	LinkKindToMany   = "to_many"

	// MaxNavigateLimit caps the page size of Navigate.
	MaxNavigateLimit = 100
)

// DecisionReader is the subset of the decision repository used to list the
// objects behind a case.
type DecisionReader interface {
	// DecisionsByCaseId lists every decision of the case in one query, without
	// rules or screenings (not needed to list or navigate objects).
	DecisionsByCaseId(ctx context.Context, exec repositories.Executor, orgId uuid.UUID, caseId string) ([]models.Decision, error)
	DecisionPivotValuesByCase(ctx context.Context, exec repositories.Executor, caseId string) ([]models.PivotDataWithCount, error)
}

// CaseEntityLister lists the entities manually added to a case.
type CaseEntityLister interface {
	ListCaseManualEntities(ctx context.Context, exec repositories.Executor, orgId uuid.UUID, caseId string) ([]models.CaseManualEntity, error)
}

// CaseEntityObjectReader hydrates case entity references (satisfied by the
// usecases case entity reader).
type CaseEntityObjectReader interface {
	ReadCaseEntityObjects(ctx context.Context, orgId uuid.UUID, refs []models.CaseEntityRef) (map[models.CaseEntityRef]models.DataModelObject, error)
}

// IngestedDataReader is the subset of usecases.IngestedDataReaderUsecase used here.
type IngestedDataReader interface {
	GetIngestedObject(ctx context.Context, organizationId uuid.UUID, dataModel *models.DataModel,
		objectType, uniqueFieldValue, uniqueFieldName string) ([]models.ClientObjectDetail, error)
	ReadIngestedClientObjects(ctx context.Context, orgId uuid.UUID, objectType string,
		input models.ClientDataListRequestBody, fieldsToRead ...string,
	) ([]models.ClientObjectDetail, []models.FieldStatistics, models.ClientDataListPagination, error)
	ReadPivotObjectsFromValues(ctx context.Context, orgId uuid.UUID, values []models.PivotDataWithCount) ([]models.PivotObject, error)
	MatchIngestedFieldValues(ctx context.Context, orgId uuid.UUID, dataModel *models.DataModel,
		probes []models.IngestedFieldValuesProbe) ([]models.IngestedFieldValuesMatch, error)
}

// DataModelReader reads the organization data model.
type DataModelReader interface {
	GetDataModel(ctx context.Context, organizationID uuid.UUID, options models.DataModelReadOptions,
		useCache bool) (models.DataModel, error)
}

type candidateInfo struct {
	reason string
	data   map[string]any
	// sourceDecisionId is the decision data comes from: the most recent
	// decision of the case whose trigger object is this candidate. Nil for a
	// pivot object or a case entity.
	sourceDecisionId uuid.UUID
	// sourceDecisionAt is the creation date of that decision, to keep the most
	// recent one whatever the order of the decisions read.
	sourceDecisionAt time.Time
}

// selectionContext is what ListCandidates, Navigate and UpdateSelection share.
type selectionContext struct {
	dataModel  models.DataModel
	candidates map[core.ObjectRef]*candidateInfo
	order      []core.ObjectRef
	selected   map[core.ObjectRef]models.SarSelectedObject
}

// dataOf returns the data of a candidate or selected object (frozen copy first).
func (c selectionContext) dataOf(ref core.ObjectRef) (map[string]any, bool) {
	// The frozen copy of an already selected object wins over the live data.
	if sel, ok := c.selected[ref]; ok && sel.Snapshot != nil {
		return sel.Snapshot, true
	}
	cand, isCand := c.candidates[ref]
	if isCand && cand.data != nil {
		return cand.data, true
	}
	// A known object without data: reachable, nothing to follow from it.
	if _, isSel := c.selected[ref]; isSel || isCand {
		return nil, true
	}
	return nil, false
}

func objectIdOf(data map[string]any) (string, bool) {
	id, ok := data["object_id"].(string)
	return id, ok && id != ""
}

// loadSelectionContext gathers the candidates (all decisions of the case,
// pivot objects, case entities) and the current selection, always with the
// organization of the declaration (checked against the credentials).
func (uc *Usecase) loadSelectionContext(ctx context.Context, exec repositories.Executor,
	orgId uuid.UUID, d models.SarDeclaration,
) (selectionContext, error) {
	c := selectionContext{
		candidates: map[core.ObjectRef]*candidateInfo{},
		selected:   map[core.ObjectRef]models.SarSelectedObject{},
	}
	dm, err := uc.dataModelReader.GetDataModel(ctx, orgId,
		models.DataModelReadOptions{IncludeNavigationOptions: true}, true)
	if err != nil {
		return c, err
	}
	c.dataModel = dm

	sel, err := uc.selectionRepo.ListSarSelection(ctx, exec, d.Id)
	if err != nil {
		return c, err
	}
	for _, o := range sel {
		c.selected[core.ObjectRef{Table: o.TableName, ObjectID: o.ObjectId}] = o
	}

	caseId := d.CaseId.String()
	// 1. Trigger objects of every decision of the case.
	decisions, err := uc.decisionReader.DecisionsByCaseId(ctx, exec, orgId, caseId)
	if err != nil {
		return c, err
	}
	for _, dec := range decisions {
		id, ok := objectIdOf(dec.ClientObject.Data)
		if !ok {
			continue
		}
		ref := core.ObjectRef{Table: dec.ClientObject.TableName, ObjectID: id}
		cand := c.candidates[ref]
		if cand == nil {
			cand = &candidateInfo{reason: ReasonTriggerObject}
			c.candidates[ref] = cand
			c.order = append(c.order, ref)
		}
		if cand.sourceDecisionId == uuid.Nil || dec.CreatedAt.After(cand.sourceDecisionAt) {
			cand.sourceDecisionId = dec.DecisionId
			cand.sourceDecisionAt = dec.CreatedAt
			cand.data = dec.ClientObject.Data
		}
	}

	add := func(ref core.ObjectRef, reason string, data map[string]any) {
		if _, ok := c.candidates[ref]; ok {
			return
		}
		c.candidates[ref] = &candidateInfo{reason: reason, data: data}
		c.order = append(c.order, ref)
	}

	// 2. Pivot objects.
	pivotValues, err := uc.decisionReader.DecisionPivotValuesByCase(ctx, exec, caseId)
	if err != nil {
		return c, err
	}
	{
		pivots, err := uc.ingestedReader.ReadPivotObjectsFromValues(ctx, orgId, pivotValues)
		if err != nil {
			return c, err
		}
		// Sorted: the pivot values come from a GROUP BY without order.
		pivots = slices.Clone(pivots)
		slices.SortFunc(pivots, func(a, b models.PivotObject) int {
			return compareRefs(core.ObjectRef{Table: a.PivotObjectName, ObjectID: a.PivotObjectId},
				core.ObjectRef{Table: b.PivotObjectName, ObjectID: b.PivotObjectId})
		})
		for _, p := range pivots {
			if !p.IsIngested || p.PivotObjectId == "" {
				continue
			}
			add(core.ObjectRef{Table: p.PivotObjectName, ObjectID: p.PivotObjectId}, ReasonPivot, p.PivotObjectData.Data)
		}
	}

	// 3. Entities added to the case.
	entities, err := uc.caseEntityLister.ListCaseManualEntities(ctx, exec, orgId, caseId)
	if err != nil {
		return c, err
	}
	if len(entities) > 0 {
		refs := make([]models.CaseEntityRef, len(entities))
		for i, e := range entities {
			refs[i] = e.CaseEntityRef
		}
		// Sorted: the case entities are listed without order.
		slices.SortFunc(refs, func(a, b models.CaseEntityRef) int { return compareRefs(objectRefOf(a), objectRefOf(b)) })
		objs, err := uc.caseEntityObjects.ReadCaseEntityObjects(ctx, orgId, refs)
		if err != nil {
			return c, err
		}
		for _, r := range refs {
			var data map[string]any
			if o, ok := objs[r]; ok {
				data = o.Data
			}
			add(core.ObjectRef{Table: r.TableName, ObjectID: r.ObjectId}, ReasonCaseEntity, data)
		}
	}
	return c, nil
}

// linkInfo is a followable link with what is needed to follow it.
type linkInfo struct {
	core.LinkOption
	single *models.LinkToSingle
	nav    *models.NavigationOption
}

func valueString(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case string:
		return x, x != ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	default:
		return fmt.Sprint(x), true
	}
}

// reaches tells whether target is the object the link leads to from fromData.
func (l linkInfo) reaches(fromData, targetData map[string]any) bool {
	var fromField, targetField string
	if l.single != nil {
		fromField, targetField = l.single.ChildFieldName, l.single.ParentFieldName
	} else {
		fromField, targetField = l.nav.SourceFieldName, l.nav.FilterFieldName
	}
	fv, ok := valueString(fromData[fromField])
	if !ok {
		return false
	}
	tv, ok := valueString(targetData[targetField])
	return ok && fv == tv
}

func toManyName(o models.NavigationOption) string { return o.TargetTableName + "." + o.FilterFieldName }

// linksOf lists the links followable from a table: to-single links of the
// data model and navigation options with a valid index on a String or Float
// field.
func linksOf(dm models.DataModel, table string) []linkInfo {
	t, ok := dm.Tables[table]
	if !ok {
		return nil
	}
	var out []linkInfo
	names := make([]string, 0, len(t.LinksToSingle))
	for n := range t.LinksToSingle {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		l := t.LinksToSingle[n]
		out = append(out, linkInfo{
			Name: n, Kind: LinkKindToSingle, TargetTable: l.ParentTableName,
			single: &l,
		})
	}
	seen := map[string]bool{}
	for _, o := range t.NavigationOptions {
		name := toManyName(o)
		if o.Status != models.IndexStatusValid || seen[name] {
			continue
		}
		// The ingested reader filters only on a String or Float field
		// (ReadIngestedClientObjects): an option on another type would always
		// fail, so it is not offered.
		if target, ok := dm.Tables[o.TargetTableName]; !ok ||
			!slices.Contains([]models.DataType{models.String, models.Float}, target.Fields[o.FilterFieldName].DataType) {
			continue
		}
		seen[name] = true
		out = append(out, linkInfo{
			Name: name, Kind: LinkKindToMany, TargetTable: o.TargetTableName,
			nav: &o,
		})
	}
	return out
}

func findLink(dm models.DataModel, table, name string) (linkInfo, bool) {
	for _, l := range linksOf(dm, table) {
		if l.Name == name {
			return l, true
		}
	}
	return linkInfo{}, false
}

func (uc *Usecase) toCandidate(c selectionContext, ref core.ObjectRef, reason string, data map[string]any) core.Candidate {
	links := linksOf(c.dataModel, ref.Table)
	opts := make([]core.LinkOption, len(links))
	for i, l := range links {
		opts[i] = l.LinkOption
	}
	return uc.toCandidateWithLinks(c, ref, reason, data, opts)
}

func (uc *Usecase) toCandidateWithLinks(c selectionContext, ref core.ObjectRef, reason string, data map[string]any, opts []core.LinkOption) core.Candidate {
	if opts == nil {
		opts = []core.LinkOption{}
	}
	sel, selected := c.selected[ref]
	cand := core.Candidate{Ref: ref, Reason: reason, Data: data, Links: opts, Selected: selected}
	if selected {
		cand.AutoAdded, cand.ReachedFrom = sel.AutoAdded, sel.ReachedFrom
	}
	return cand
}

type linkProbeKey struct {
	table    string
	field    string
	dataType models.DataType
}

type linkProbeGroup struct {
	key       linkProbeKey
	strSet    map[string]bool
	strVals   []string
	floatSet  map[float64]bool
	floatVals []float64
	intSet    map[int64]bool
	intVals   []int64
}

type pendingLinkCheck struct {
	opt        core.LinkOption
	keepDirect bool
	groupIdx   int
	strVal     string
	floatVal   float64
	intVal     int64
}

func intValue(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case float64:
		if float64(int64(x)) == x {
			return int64(x), true
		}
		return 0, false
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}

// filterAddableCandidateLinks keeps only the links of each candidate that reach at
// least one ingested object not already declared in the SAR (context-only objects still
// count as addable). All links targeting the same (table, field) are batched into one
// probe query on the client database.
func (uc *Usecase) filterAddableCandidateLinks(
	ctx context.Context,
	orgId uuid.UUID,
	c selectionContext,
) (map[core.ObjectRef][]core.LinkOption, error) {
	declaredByTable := map[string]map[string]bool{}
	for ref, sel := range c.selected {
		if sel.AutoAdded {
			continue
		}
		if declaredByTable[ref.Table] == nil {
			declaredByTable[ref.Table] = map[string]bool{}
		}
		declaredByTable[ref.Table][ref.ObjectID] = true
	}

	linksByTable := map[string][]linkInfo{}
	linksFor := func(table string) []linkInfo {
		if cached, ok := linksByTable[table]; ok {
			return cached
		}
		ls := linksOf(c.dataModel, table)
		linksByTable[table] = ls
		return ls
	}

	groupIndex := map[linkProbeKey]int{}
	var groups []*linkProbeGroup
	groupFor := func(key linkProbeKey) (int, *linkProbeGroup) {
		if idx, ok := groupIndex[key]; ok {
			return idx, groups[idx]
		}
		idx := len(groups)
		g := &linkProbeGroup{key: key}
		groups = append(groups, g)
		groupIndex[key] = idx
		return idx, g
	}

	checksByRef := make(map[core.ObjectRef][]pendingLinkCheck, len(c.order))
	for _, ref := range c.order {
		fromData, ok := c.dataOf(ref)
		if !ok || fromData == nil {
			continue
		}
		for _, l := range linksFor(ref.Table) {
			var targetTable, targetField string
			var targetType models.DataType
			var strVal string
			var floatVal float64
			var intVal int64
			var keepDirect bool

			if l.single != nil {
				targetTable, targetField = l.single.ParentTableName, l.single.ParentFieldName
				raw := fromData[l.single.ChildFieldName]
				sv, ok := valueString(raw)
				if !ok {
					continue
				}
				targetTbl, ok := c.dataModel.Tables[targetTable]
				if !ok {
					continue
				}
				if f, ok := targetTbl.Fields[targetField]; ok {
					targetType = f.DataType
				} else if targetField == "object_id" {
					targetType = models.String
				} else {
					continue
				}
				if targetField == "object_id" && declaredByTable[targetTable][sv] {
					continue
				}
				switch targetType {
				case models.String:
					strVal = sv
				case models.Float:
					fv, err := filterValue(models.Float, raw)
					if err != nil {
						continue
					}
					floatVal = *fv.FloatValue
				case models.Int:
					iv, ok := intValue(raw)
					if !ok {
						continue
					}
					intVal = iv
				default:
					keepDirect = true
				}
			} else {
				targetTable, targetField = l.nav.TargetTableName, l.nav.FilterFieldName
				raw := fromData[l.nav.SourceFieldName]
				if raw == nil {
					continue
				}
				targetTbl, ok := c.dataModel.Tables[targetTable]
				if !ok {
					continue
				}
				f, ok := targetTbl.Fields[targetField]
				if !ok {
					continue
				}
				fv, err := filterValue(f.DataType, raw)
				if err != nil {
					continue
				}
				targetType = f.DataType
				if fv.StringValue != nil {
					strVal = *fv.StringValue
					if targetField == "object_id" && declaredByTable[targetTable][strVal] {
						continue
					}
				} else if fv.FloatValue != nil {
					floatVal = *fv.FloatValue
				} else {
					continue
				}
			}

			if keepDirect {
				checksByRef[ref] = append(checksByRef[ref], pendingLinkCheck{opt: l.LinkOption, keepDirect: true})
				continue
			}

			idx, g := groupFor(linkProbeKey{table: targetTable, field: targetField, dataType: targetType})
			switch targetType {
			case models.String:
				if g.strSet == nil {
					g.strSet = map[string]bool{}
				}
				if !g.strSet[strVal] {
					g.strSet[strVal] = true
					g.strVals = append(g.strVals, strVal)
				}
			case models.Float:
				if g.floatSet == nil {
					g.floatSet = map[float64]bool{}
				}
				if !g.floatSet[floatVal] {
					g.floatSet[floatVal] = true
					g.floatVals = append(g.floatVals, floatVal)
				}
			case models.Int:
				if g.intSet == nil {
					g.intSet = map[int64]bool{}
				}
				if !g.intSet[intVal] {
					g.intSet[intVal] = true
					g.intVals = append(g.intVals, intVal)
				}
			}
			checksByRef[ref] = append(checksByRef[ref], pendingLinkCheck{
				opt:      l.LinkOption,
				groupIdx: idx,
				strVal:   strVal,
				floatVal: floatVal,
				intVal:   intVal,
			})
		}
	}

	var matches []models.IngestedFieldValuesMatch
	if len(groups) > 0 {
		probes := make([]models.IngestedFieldValuesProbe, len(groups))
		for i, g := range groups {
			p := models.IngestedFieldValuesProbe{
				TableName:    g.key.table,
				FieldName:    g.key.field,
				StringValues: g.strVals,
				FloatValues:  g.floatVals,
				IntValues:    g.intVals,
			}
			// For object_id probes, declared ids were already filtered out above.
			if g.key.field != "object_id" && len(declaredByTable[g.key.table]) > 0 {
				excl := make([]string, 0, len(declaredByTable[g.key.table]))
				for id := range declaredByTable[g.key.table] {
					excl = append(excl, id)
				}
				slices.Sort(excl)
				p.ExcludeObjectIds = excl
			}
			probes[i] = p
		}
		var err error
		matches, err = uc.ingestedReader.MatchIngestedFieldValues(ctx, orgId, &c.dataModel, probes)
		if err != nil {
			return nil, err
		}
	}

	out := make(map[core.ObjectRef][]core.LinkOption, len(c.order))
	for _, ref := range c.order {
		checks := checksByRef[ref]
		opts := make([]core.LinkOption, 0, len(checks))
		for _, chk := range checks {
			if chk.keepDirect {
				opts = append(opts, chk.opt)
				continue
			}
			m := matches[chk.groupIdx]
			var matched bool
			switch groups[chk.groupIdx].key.dataType {
			case models.String:
				matched = m.StringValues[chk.strVal]
			case models.Float:
				matched = m.FloatValues[chk.floatVal]
			case models.Int:
				matched = m.IntValues[chk.intVal]
			}
			if matched {
				opts = append(opts, chk.opt)
			}
		}
		out[ref] = opts
	}
	return out, nil
}

// ListCandidates returns the trigger objects of all the case decisions (most
// recent decision first), the pivot objects and the case entities (each by table
// then object id), deduplicated by ObjectRef: the same case always gives the
// same order. Each candidate carries only the links that currently reach at
// least one non-declared ingested object.
func (uc *Usecase) ListCandidates(ctx context.Context, id uuid.UUID) ([]core.Candidate, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return nil, err
	}
	c, err := uc.loadSelectionContext(ctx, exec, d.OrganizationId, d)
	if err != nil {
		return nil, err
	}
	addableLinks, err := uc.filterAddableCandidateLinks(ctx, d.OrganizationId, c)
	if err != nil {
		return nil, err
	}
	out := make([]core.Candidate, 0, len(c.order))
	for _, ref := range c.order {
		cand := c.candidates[ref]
		out = append(out, uc.toCandidateWithLinks(c, ref, cand.reason, cand.data, addableLinks[ref]))
	}
	return out, nil
}

// filterValue types the exploration filter from the DataType of the filtered
// field of the target table (like the real reader expects), not from the Go
// type of the source value.
func filterValue(dataType models.DataType, v any) (models.StringOrNumber, error) {
	switch dataType {
	case models.Float:
		switch x := v.(type) {
		case float64:
			return models.StringOrNumber{FloatValue: &x}, nil
		case int:
			f := float64(x)
			return models.StringOrNumber{FloatValue: &f}, nil
		case int64:
			f := float64(x)
			return models.StringOrNumber{FloatValue: &f}, nil
		case string:
			f, err := strconv.ParseFloat(x, 64)
			if err != nil {
				return models.StringOrNumber{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
					"value %q is not a number", x)
			}
			return models.StringOrNumber{FloatValue: &f}, nil
		}
		return models.StringOrNumber{}, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest,
			"value %v is not a number", v)
	default:
		s, ok := valueString(v)
		if !ok {
			return models.StringOrNumber{}, models.NewSarError(models.BadParameterError, models.SarCodeInvalidRequest, "empty filter value")
		}
		return models.StringOrNumber{StringValue: &s}, nil
	}
}

// Navigate follows link from an object that is a candidate or already selected.
func (uc *Usecase) Navigate(ctx context.Context, id uuid.UUID, from core.ObjectRef, link string,
	cursor *string, limit int,
) ([]core.Candidate, *string, error) {
	exec := uc.executorFactory.NewExecutor()
	d, err := uc.loadDeclaration(ctx, exec, id)
	if err != nil {
		return nil, nil, err
	}
	orgId := d.OrganizationId
	c, err := uc.loadSelectionContext(ctx, exec, orgId, d)
	if err != nil {
		return nil, nil, err
	}
	fromData, ok := c.dataOf(from)
	if !ok {
		return nil, nil, models.NewSarErrorf(models.ForbiddenError, models.SarCodeForbidden,
			"object %s/%s is neither a candidate nor selected", from.Table, from.ObjectID)
	}
	l, ok := findLink(c.dataModel, from.Table, link)
	if !ok {
		return nil, nil, models.NewSarErrorf(models.BadParameterError, models.SarCodeInvalidRequest, "unknown link: %q", link)
	}

	if l.single != nil {
		value, ok := valueString(fromData[l.single.ChildFieldName])
		if !ok {
			return []core.Candidate{}, nil, nil
		}
		objs, err := uc.ingestedReader.GetIngestedObject(ctx, orgId, &c.dataModel,
			l.single.ParentTableName, value, l.single.ParentFieldName)
		if err != nil && !errors.Is(err, models.NotFoundError) {
			return nil, nil, err
		}
		if err != nil || len(objs) == 0 {
			return []core.Candidate{}, nil, nil
		}
		obj := objs[len(objs)-1]
		objId, ok := objectIdOf(obj.Data)
		if !ok {
			return []core.Candidate{}, nil, nil
		}
		ref := core.ObjectRef{Table: l.single.ParentTableName, ObjectID: objId}
		return []core.Candidate{uc.toCandidate(c, ref, ReasonLinked, obj.Data)}, nil, nil
	}

	if limit <= 0 || limit > MaxNavigateLimit {
		limit = MaxNavigateLimit
	}
	sourceValue, ok := fromData[l.nav.SourceFieldName]
	if !ok || sourceValue == nil {
		return []core.Candidate{}, nil, nil
	}
	targetField, ok := c.dataModel.Tables[l.nav.TargetTableName].Fields[l.nav.FilterFieldName]
	if !ok {
		return nil, nil, models.NewSarErrorf(models.NotFoundError, models.SarCodeNotFound, "filter field not found: %s.%s",
			l.nav.TargetTableName, l.nav.FilterFieldName)
	}
	filter, err := filterValue(targetField.DataType, sourceValue)
	if err != nil {
		return nil, nil, err
	}
	objs, _, page, err := uc.ingestedReader.ReadIngestedClientObjects(ctx, orgId, l.nav.TargetTableName,
		models.ClientDataListRequestBody{
			ExplorationOptions: models.ExplorationOptions{
				SourceTableName:   l.nav.SourceTableName,
				FilterFieldName:   l.nav.FilterFieldName,
				FilterFieldValue:  filter,
				OrderingFieldName: l.nav.OrderingFieldName,
			},
			CursorId: cursor,
			Limit:    limit,
		})
	if err != nil {
		return nil, nil, err
	}
	out := make([]core.Candidate, 0, len(objs))
	for _, o := range objs {
		objId, ok := objectIdOf(o.Data)
		if !ok {
			continue
		}
		out = append(out, uc.toCandidate(c, core.ObjectRef{Table: l.nav.TargetTableName, ObjectID: objId}, ReasonLinked, o.Data))
	}
	var next *string
	if page.HasNextPage {
		next = page.NextCursorId
	}
	return out, next, nil
}
