package sargen

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// chainTable builds a table with an object_id, one foreign key and one link to
// the parent table.
func chainTable(name string, sem models.SemanticType, fkField, parent string, fields map[string]models.Field) models.Table {
	t := models.Table{
		Name: name, SemanticType: sem,
		Fields:        map[string]models.Field{"object_id": {Name: "object_id", DataType: models.String}},
		LinksToSingle: map[string]models.LinkToSingle{},
	}
	for k, v := range fields {
		t.Fields[k] = v
	}
	if parent != "" {
		t.Fields[fkField] = models.Field{Name: fkField, DataType: models.String}
		t.LinksToSingle[parent] = models.LinkToSingle{
			Name: parent, ChildTableName: name, ChildFieldName: fkField,
			ParentTableName: parent, ParentFieldName: "object_id",
		}
	}
	return t
}

// parentsModel: transactions -> accounts -> persons -> companies -> groups, one
// to-single link per table (named after the parent table).
func parentsModel(f *fakes) {
	f.DataModel.Model = models.DataModel{Tables: map[string]models.Table{
		"transactions": chainTable("transactions", models.SemanticTypeTransaction, "account_id", "accounts", nil),
		"accounts":     chainTable("accounts", models.SemanticTypeAccount, "person_id", "persons", nil),
		"persons":      chainTable("persons", models.SemanticTypePerson, "company_id", "companies", nil),
		"companies":    chainTable("companies", models.SemanticTypeCompany, "group_id", "groups", nil),
		"groups":       chainTable("groups", models.SemanticTypeCompany, "", "", nil),
	}}
	f.Ingested.model = f.DataModel
}

func putChain(f *fakes) {
	now := time.Now()
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1", "person_id": "p1"}, now)
	f.Ingested.Put("persons", "p1", map[string]any{"object_id": "p1", "company_id": "c1"}, now)
	f.Ingested.Put("companies", "c1", map[string]any{"object_id": "c1", "group_id": "g1"}, now)
	f.Ingested.Put("groups", "g1", map[string]any{"object_id": "g1"}, now)
}

func addTrigger(f *fakes, id, account string) {
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": id, "account_id": account}, time.Now())
}

func selectedTables(f *fakes) map[string]bool {
	out := map[string]bool{}
	for _, r := range f.Selection.Rows {
		out[r.TableName+"/"+r.ObjectId] = r.AutoAdded
	}
	return out
}

func exclusionTables(f *fakes) map[string]bool {
	out := map[string]bool{}
	for _, refs := range f.Selection.Exclusions {
		for _, r := range refs {
			out[r.TableName+"/"+r.ObjectId] = true
		}
	}
	return out
}

func exclusionList(f *fakes) []string {
	var out []string
	for k := range exclusionTables(f) {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func rowsByKey(f *fakes) map[string]models.SarSelectedObject {
	out := map[string]models.SarSelectedObject{}
	for _, r := range f.Selection.Rows {
		out[r.TableName+"/"+r.ObjectId] = r
	}
	return out
}

func countAuto(f *fakes) int {
	n := 0
	for _, r := range f.Selection.Rows {
		if r.AutoAdded {
			n++
		}
	}
	return n
}

func TestAutoParents_ContextGoesThreeLinksAway(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"transactions/t1": false, "accounts/a1": true, "persons/p1": true, "companies/c1": true}, selectedTables(f),
		"the account, its holder and the holder's company are within three links; the group is not")
	a := rowsByKey(f)["accounts/a1"]
	assert.Equal(t, models.SarOriginKindIngested, a.Origin)
	assert.Nil(t, a.SourceDecisionId, "read from the ingested data, not from a decision")
	require.NotNil(t, a.ReachedFrom)
	assert.Equal(t, models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "accounts"}, *a.ReachedFrom)
	c := rowsByKey(f)["companies/c1"]
	require.NotNil(t, c.ReachedFrom)
	assert.Equal(t, models.SarReachedFrom{TableName: "persons", ObjectId: "p1", Link: "companies"}, *c.ReachedFrom,
		"reached from the object just before it")
}

func TestAutoParents_TableWithoutSemanticsIsAdded(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	acc := f.DataModel.Model.Tables["accounts"]
	acc.SemanticType = models.SemanticTypeUnset // no table or field semantics at all
	f.DataModel.Model.Tables["accounts"] = acc
	putChain(f)
	addTrigger(f, "t1", "a1")

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, false, selectedTables(f)["transactions/t1"])
	assert.Equal(t, true, selectedTables(f)["accounts/a1"])
}

func TestAutoParents_ToManyChildrenAreContext(t *testing.T) {
	uc, f, declId := selSetup(t)
	selDataModel(f)
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1"}, time.Now())
	f.Ingested.Put("transactions", "t2", map[string]any{"object_id": "t2", "account_id": "a1"}, time.Now())
	f.Decisions.Add(f.OrgId, "accounts", map[string]any{"object_id": "a1"}, time.Now())

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"accounts/a1": false, "transactions/t2": true}, selectedTables(f),
		"the children of a to-many link are context too")
	require.NotNil(t, rowsByKey(f)["transactions/t2"].ReachedFrom)
}

func TestAutoParents_ContextBringsItsOwnNeighboursAndCyclesDieWithTheirSeed(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	// companies point back to persons: persons <-> companies.
	co := f.DataModel.Model.Tables["companies"]
	co.Fields["ceo_id"] = models.Field{Name: "ceo_id", DataType: models.String}
	co.LinksToSingle["persons"] = models.LinkToSingle{Name: "persons", ChildTableName: "companies",
		ChildFieldName: "ceo_id", ParentTableName: "persons", ParentFieldName: "object_id"}
	f.DataModel.Model.Tables["companies"] = co
	putChain(f)
	f.Ingested.Put("companies", "c1", map[string]any{"object_id": "c1", "group_id": "g1", "ceo_id": "p1"}, time.Now())
	f.Decisions.Add(f.OrgId, "persons", map[string]any{"object_id": "p1", "company_id": "c1"}, time.Now())

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("persons", "p1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"persons/p1": false, "companies/c1": true, "groups/g1": true}, selectedTables(f),
		"the company's own parent (group) is context too; the cycle back to the person is not added twice")
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("persons", "p1")})
	require.NoError(t, err)
	assert.Empty(t, f.Selection.Rows, "a cycle never keeps itself alive")
}

func TestAutoParents_CapOfFifty(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	for i := 0; i < 60; i++ {
		acc, id := fmt.Sprintf("a%02d", i), fmt.Sprintf("t%02d", i)
		f.Ingested.Put("accounts", acc, map[string]any{"object_id": acc}, now)
		addTrigger(f, id, acc)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	_, err := uc.UpdateSelection(f.Ctx, declId, 1, adds, nil)
	require.NoError(t, err)
	assert.Equal(t, maxAutoAddedPerDeclaration, countAuto(f))
	assert.Len(t, f.Selection.Rows, 60+50)
	// deterministic: the 50 first accounts by id
	assert.Contains(t, selectedTables(f), "accounts/a49")
	assert.NotContains(t, selectedTables(f), "accounts/a50")
}

// The response says when the cap left objects out.
func TestContext_TruncationIsReported(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	for i := 0; i < 60; i++ {
		acc, id := fmt.Sprintf("a%02d", i), fmt.Sprintf("t%02d", i)
		f.Ingested.Put("accounts", acc, map[string]any{"object_id": acc}, now)
		addTrigger(f, id, acc)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, adds[:10], nil)
	require.NoError(t, err)
	assert.False(t, st.ContextTruncated, "10 accounts fit")

	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, adds[10:], nil)
	require.NoError(t, err)
	assert.True(t, st.ContextTruncated, "60 accounts do not fit in 50")
	assert.Equal(t, maxAutoAddedPerDeclaration, countAuto(f))
}

// A to-many link brings its first children only: a customer with thousands of
// transactions does not fill the context on its own.
func TestContext_ChildrenPerLinkAreBounded(t *testing.T) {
	uc, f, declId := selSetup(t)
	selDataModel(f)
	now := time.Now()
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1"}, now)
	for i := 0; i < maxChildrenPerLink+5; i++ {
		id := fmt.Sprintf("t%02d", i)
		f.Ingested.Put("transactions", id, map[string]any{"object_id": id, "account_id": "a1"}, now)
	}
	f.Decisions.Add(f.OrgId, "accounts", map[string]any{"object_id": "a1"}, now)

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, maxChildrenPerLink, countAuto(f))
	assert.False(t, st.ContextTruncated, "a bounded link is not the cap")
}

// At the cap, the slot freed by a removal goes to the parent of the analyst row
// added in the same change, not to an older row whose parent did not fit.
func TestAutoParents_NewAnalystRowGetsTheFreedSlotFirst(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	for i := 0; i < 60; i++ {
		acc, id := fmt.Sprintf("a%02d", i), fmt.Sprintf("t%02d", i)
		f.Ingested.Put("accounts", acc, map[string]any{"object_id": acc}, now)
		addTrigger(f, id, acc)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, adds, nil)
	require.NoError(t, err)
	require.NotContains(t, selectedTables(f), "accounts/a50")

	f.Ingested.Put("accounts", "a99", map[string]any{"object_id": "a99"}, now)
	addTrigger(f, "t99", "a99")
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version,
		[]core.SelectionAdd{{Ref: selRef("transactions", "t99")}}, []core.ObjectRef{selRef("transactions", "t00")})
	require.NoError(t, err)
	got := selectedTables(f)
	assert.Contains(t, got, "accounts/a99")
	assert.NotContains(t, got, "accounts/a50")
	assert.NotContains(t, got, "accounts/a00")
	assert.Equal(t, maxAutoAddedPerDeclaration, countAuto(f))
}

func TestAutoParents_CapIsNeverExceeded(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	for i := 0; i < 50; i++ {
		acc, id := fmt.Sprintf("a%02d", i), fmt.Sprintf("t%02d", i)
		f.Ingested.Put("accounts", acc, map[string]any{"object_id": acc}, now)
		addTrigger(f, id, acc)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, adds, nil)
	require.NoError(t, err)
	require.Equal(t, maxAutoAddedPerDeclaration, countAuto(f))

	f.Ingested.Put("accounts", "a99", map[string]any{"object_id": "a99"}, now)
	addTrigger(f, "t99", "a99")
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("transactions", "t99")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, maxAutoAddedPerDeclaration, countAuto(f), "the cap is never exceeded")
	assert.NotContains(t, selectedTables(f), "accounts/a99")
	assert.Contains(t, selectedTables(f), "accounts/a24", "existing auto rows are kept")
}

func TestAutoParents_ExclusionSurvivesLaterAddition(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	addTrigger(f, "t2", "a1")

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	// The analyst unchecks the auto-added account.
	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("accounts", "a1")})
	require.NoError(t, err)
	require.Len(t, f.Selection.Exclusions[declId], 1)
	assert.Equal(t, map[string]bool{"transactions/t1": false}, selectedTables(f))

	before := f.Ingested.Reads
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("transactions", "t2")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"transactions/t1": false, "transactions/t2": false}, selectedTables(f),
		"the excluded account must not come back")
	assert.Equal(t, before, f.Ingested.Reads, "an excluded parent is not even read")
}

func TestAutoParents_ExplicitAdditionClearsMarkerAndExclusion(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	// Adding the context-only account explicitly (moving it into the report): an
	// analyst choice now, whose own neighbours are followed from it.
	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, st.Declaration.Version)
	assert.Equal(t, map[string]bool{"transactions/t1": false, "accounts/a1": false, "persons/p1": true, "companies/c1": true, "groups/g1": true}, selectedTables(f))

	// It survives the removal of the transaction it was reached from.
	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("transactions", "t1")})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"accounts/a1": false, "persons/p1": true, "companies/c1": true, "groups/g1": true}, selectedTables(f))

	// The analyst removes the auto-added holder, then selects it again by
	// navigating from the account: the exclusion is cleared.
	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("persons", "p1")})
	require.NoError(t, err)
	require.Contains(t, exclusionTables(f), "persons/p1")
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version,
		[]core.SelectionAdd{{Ref: selRef("persons", "p1"), ReachedFrom: &models.SarReachedFrom{TableName: "accounts", ObjectId: "a1", Link: "persons"}}}, nil)
	require.NoError(t, err)
	assert.NotContains(t, exclusionTables(f), "persons/p1")
	assert.Equal(t, map[string]bool{"accounts/a1": false, "persons/p1": false, "companies/c1": true, "groups/g1": true}, selectedTables(f))
}

func TestAutoParents_ParentLeftWhileAnotherChildLeadsToIt(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	addTrigger(f, "t2", "a1")

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{
		{Ref: selRef("transactions", "t1")}, {Ref: selRef("transactions", "t2")}}, nil)
	require.NoError(t, err)
	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("transactions", "t1")})
	require.NoError(t, err)
	assert.Contains(t, selectedTables(f), "accounts/a1", "t2 still leads to it")
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("transactions", "t2")})
	require.NoError(t, err)
	assert.Empty(t, f.Selection.Rows)
	assert.Equal(t, []string{"transactions/t1", "transactions/t2"}, exclusionList(f),
		"only the explicit removals are excluded, not the orphan parent")
}

func TestAutoParents_CrossOrgAndMissingParentsNeverRead(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	other := f.OtherOrgId
	f.Ingested.PutInOrg(other, "accounts", "a1", map[string]any{"object_id": "a1"}, time.Now())
	addTrigger(f, "t1", "a1") // the account only exists in another organization

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"transactions/t1": false}, selectedTables(f))
	for _, o := range f.Ingested.OrgIds {
		assert.Equal(t, f.OrgId, o, "only the declaration's organization is ever read")
	}
}

func TestAutoParents_SnapshotsFrozenAndUTC(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	loc := time.FixedZone("x", 3600)
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1", "opened": time.Date(2026, 1, 1, 10, 0, 0, 0, loc)}, time.Now())
	addTrigger(f, "t1", "a1")

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	f.Ingested.Remove("accounts", "a1")
	require.Contains(t, selectedTables(f), "accounts/a1")
	assert.Equal(t, "2026-01-01T09:00:00Z", rowsByKey(f)["accounts/a1"].Snapshot["opened"])
}

// An auto-added parent is found again in the selection: a later change of the
// ingested data does not move it, and it is not read again.
func TestAutoParents_SelectedParentIgnoresLaterIngestion(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)

	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1", "person_id": "p2"}, time.Now())
	f.Ingested.Put("accounts", "a2", map[string]any{"object_id": "a2"}, time.Now())
	addTrigger(f, "t2", "a2")
	before := f.Ingested.Reads
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("transactions", "t2")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, before+1, f.Ingested.Reads, "only the new account is read")
	assert.Equal(t, "p1", rowsByKey(f)["accounts/a1"].Snapshot["person_id"], "the frozen copy is kept")
	assert.Contains(t, selectedTables(f), "accounts/a2")
}

func TestAutoParents_CandidateExposesMarkerAndPath(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)

	objs, _, err := uc.Navigate(f.Ctx, declId, selRef("transactions", "t1"), "accounts", nil, 10)
	require.NoError(t, err)
	require.Len(t, objs, 1)
	assert.True(t, objs[0].Selected)
	assert.True(t, objs[0].AutoAdded)
	require.NotNil(t, objs[0].ReachedFrom)
	assert.Equal(t, "t1", objs[0].ReachedFrom.ObjectId)

	// The holder is context too (two links away), and navigating from a
	// context-only account is allowed.
	objs, _, err = uc.Navigate(f.Ctx, declId, selRef("accounts", "a1"), "persons", nil, 10)
	require.NoError(t, err)
	require.Len(t, objs, 1)
	assert.Equal(t, selRef("persons", "p1"), objs[0].Ref)
	assert.True(t, objs[0].Selected)
	assert.True(t, objs[0].AutoAdded)

	cands, err := uc.ListCandidates(f.Ctx, declId)
	require.NoError(t, err)
	require.Len(t, cands, 1)
	assert.False(t, cands[0].AutoAdded, "the analyst's own choice")
	assert.Nil(t, cands[0].ReachedFrom)
}

// A parent that is also a candidate of the declaration is still auto-added
// (context only): being in the case does not make it declared.
func TestAutoParents_DirectCandidateParentIsContextOnly(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	// The account is also the trigger object of another decision of the case.
	accountDecision := f.Decisions.Add(f.OrgId, "accounts", map[string]any{"object_id": "a1", "person_id": "p1", "from": "decision"}, time.Now())

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	a := rowsByKey(f)["accounts/a1"]
	assert.True(t, a.AutoAdded, "context only: the analyst did not select it")
	assert.Equal(t, models.SarOriginKindDecision, a.Origin, "snapshot like an analyst choice")
	assert.Equal(t, "decision", a.Snapshot["from"])
	require.NotNil(t, a.SourceDecisionId)
	assert.Equal(t, accountDecision, *a.SourceDecisionId)
	assert.False(t, rowsByKey(f)["transactions/t1"].AutoAdded)
}

// An auto-added parent that joins the case later stays auto-added: only an
// explicit selection makes it an analyst choice.
func TestAutoParents_CaseEntityDoesNotChangeAnAutoAddedParent(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	require.True(t, rowsByKey(f)["accounts/a1"].AutoAdded)

	f.CaseEntities.Refs = append(f.CaseEntities.Refs, models.CaseEntityRef{TableName: "accounts", ObjectId: "a1"})
	st2, err := uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	assert.True(t, rowsByKey(f)["accounts/a1"].AutoAdded)
	assert.Equal(t, st.Declaration.Version, st2.Declaration.Version, "nothing changed: no version bump")
}

func TestAutoParents_ReadsAreBounded(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	n := maxParentReads + 20
	for i := 0; i < n; i++ {
		a, id := fmt.Sprintf("a%04d", i), fmt.Sprintf("t%04d", i)
		f.Ingested.Put("accounts", a, map[string]any{"object_id": a}, now)
		addTrigger(f, id, a)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	before := f.Ingested.Reads
	_, err := uc.UpdateSelection(f.Ctx, declId, 1, adds, nil)
	require.NoError(t, err)
	assert.LessOrEqual(t, f.Ingested.Reads-before, maxParentReads)
}

// At the cap, additions stop but every analyst row is still walked: a removal
// still drops the parents nothing leads to any more.
func TestAutoParents_RemovalStillDropsParentsAtTheCap(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	for i := 0; i < 200; i++ {
		a, id := fmt.Sprintf("a%03d", i), fmt.Sprintf("t%03d", i)
		f.Ingested.Put("accounts", a, map[string]any{"object_id": a}, now)
		addTrigger(f, id, a)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, adds, nil)
	require.NoError(t, err)
	require.Contains(t, selectedTables(f), "accounts/a000")
	require.Equal(t, maxAutoAddedPerDeclaration, countAuto(f))

	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("transactions", "t000")})
	require.NoError(t, err)
	assert.NotContains(t, selectedTables(f), "accounts/a000", "nothing leads to it any more")
	assert.Equal(t, []string{"transactions/t000"}, exclusionList(f), "an orphan parent is not excluded")
}

// Parents already selected are taken from the selection: a removal-only change
// reads nothing.
func TestAutoParents_SelectedParentsAreNotReadAgain(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	var adds []core.SelectionAdd
	for i := 0; i < 15; i++ {
		a, id := fmt.Sprintf("a%02d", i), fmt.Sprintf("t%02d", i)
		f.Ingested.Put("accounts", a, map[string]any{"object_id": a}, now)
		addTrigger(f, id, a)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, adds, nil)
	require.NoError(t, err)
	require.Len(t, f.Selection.Rows, 15*2)

	before := f.Ingested.Reads
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("transactions", "t00")})
	require.NoError(t, err)
	assert.Equal(t, before, f.Ingested.Reads, "a removal reads nothing: every parent is in the selection")
	assert.NotContains(t, selectedTables(f), "accounts/a00")
}

// An analyst removes a parent they had chosen explicitly: it must not come back
// in the same call as an auto-added parent of the transaction that leads to it.
func TestAutoParents_RemovedAnalystParentDoesNotComeBack(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t1", "a1")
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	require.False(t, selectedTables(f)["accounts/a1"], "a1 is an analyst choice now")

	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("accounts", "a1")})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"transactions/t1": false}, selectedTables(f),
		"an explicit removal is not undone, and the holder leaves with the account")
	assert.Contains(t, exclusionTables(f), "accounts/a1")

	// An explicit addition clears the exclusion.
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{
		Ref:         selRef("accounts", "a1"),
		ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "accounts"},
	}}, nil)
	require.NoError(t, err)
	assert.NotContains(t, exclusionTables(f), "accounts/a1")
	autoAdded, selected := selectedTables(f)["accounts/a1"]
	assert.True(t, selected)
	assert.False(t, autoAdded, "an analyst choice again")
}

// A request that changes nothing (the object is already an analyst choice)
// writes nothing: no version bump, and no recomputation of the parents. A
// parent ingested since joins at the next real change.
func TestUpdateSelection_NoOpRequestDoesNotRecomputeParents(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	addTrigger(f, "t1", "a1") // the account is not ingested yet

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	require.Equal(t, 2, st.Declaration.Version)
	require.NotContains(t, selectedTables(f), "accounts/a1")

	putChain(f) // the account is ingested now
	st, err = uc.UpdateSelection(f.Ctx, declId, 2, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Declaration.Version, "nothing changed: no version bump")
	assert.NotContains(t, selectedTables(f), "accounts/a1", "nothing changed: the parents are not recomputed")

	addTrigger(f, "t2", "a1")
	st, err = uc.UpdateSelection(f.Ctx, declId, 2, []core.SelectionAdd{{Ref: selRef("transactions", "t2")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, st.Declaration.Version)
	assert.Equal(t, true, selectedTables(f)["accounts/a1"], "the next change brings the parent, auto-added")
}

func TestAutoParents_FrozenSelectionRefusesBeforeAnyTraversalRead(t *testing.T) {
	uc, f, declId := genReady(t, false)
	f.SeedDoneGeneration(t, declId)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t9", "a1")
	version := f.Repo.Declarations[declId].Version
	rows := len(f.Selection.Rows)
	before := f.Ingested.Reads

	_, err := uc.UpdateSelection(f.Ctx, declId, version, []core.SelectionAdd{{Ref: selRef("transactions", "t9")}}, nil)
	require.ErrorIs(t, err, ErrSelectionFrozen)
	assert.Equal(t, before, f.Ingested.Reads, "no parent was read for a frozen selection")
	assert.Len(t, f.Selection.Rows, rows)
}

// The freeze check comes before the reads of the explicit additions too.
func TestUpdateSelection_FrozenSelectionRefusesBeforeReadingTheAdditions(t *testing.T) {
	uc, f, declId := genReady(t, false)
	f.SeedDoneGeneration(t, declId)
	parentsModel(f)
	putChain(f)
	addTrigger(f, "t9", "a1")
	version := f.Repo.Declarations[declId].Version
	before := f.Ingested.Reads

	_, err := uc.UpdateSelection(f.Ctx, declId, version, []core.SelectionAdd{{
		Ref:         selRef("accounts", "a1"),
		ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t9", Link: "accounts"},
	}}, nil)
	require.ErrorIs(t, err, ErrSelectionFrozen)
	assert.Equal(t, before, f.Ingested.Reads, "the explicit addition was not read")
}

// Existing to-many context children are matched from their frozen snapshots so
// later ingestion reassignments cannot drop them on an unrelated selection edit.
func TestAutoParents_SelectedToManyChildSurvivesLaterIngestion(t *testing.T) {
	uc, f, declId := selSetup(t)
	selDataModel(f)
	now := time.Now()
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1"}, now)
	f.Ingested.Put("accounts", "a2", map[string]any{"object_id": "a2"}, now)
	f.Ingested.Put("transactions", "t1", map[string]any{"object_id": "t1", "account_id": "a1"}, now)
	f.Decisions.Add(f.OrgId, "accounts", map[string]any{"object_id": "a1"}, now)
	f.Decisions.Add(f.OrgId, "accounts", map[string]any{"object_id": "a2"}, now)

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	require.Equal(t, true, selectedTables(f)["transactions/t1"])

	// Reassign t1 in live ingestion to a2; selecting a2 must not drop t1's frozen snapshot.
	f.Ingested.Put("transactions", "t1", map[string]any{"object_id": "t1", "account_id": "a2"}, now)
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{Ref: selRef("accounts", "a2")}}, nil)
	require.NoError(t, err)
	assert.Contains(t, selectedTables(f), "transactions/t1")
	assert.Equal(t, "a1", rowsByKey(f)["transactions/t1"].Snapshot["account_id"], "frozen snapshot kept")
}

// A context object that is also a decision trigger expands its decision snapshot
// (what will be stored), not the live ingested data.
func TestAutoParents_TriggerContextExpandsDecisionSnapshot(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	f.Ingested.Put("persons", "p_old", map[string]any{"object_id": "p_old"}, now)
	f.Ingested.Put("persons", "p_new", map[string]any{"object_id": "p_new"}, now)
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1", "person_id": "p_new"}, now)
	f.Decisions.Add(f.OrgId, "accounts", map[string]any{"object_id": "a1", "person_id": "p_old"}, now)
	addTrigger(f, "t1", "a1")

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	got := selectedTables(f)
	assert.Contains(t, got, "persons/p_old", "expanded from decision snapshot")
	assert.NotContains(t, got, "persons/p_new", "must not expand live data that differs from stored snapshot")
}

// Filling the 50-item cap with new analyst rows must not cut off traversal
// before reaching an existing context object through an intermediate node.
func TestAutoParents_CapCutoffDoesNotDropReachableExistingContext(t *testing.T) {
	uc, f, declId := selSetup(t)
	parentsModel(f)
	now := time.Now()
	// Analyst A (t_a -> a_a -> p_x) creates existing context p_x.
	// Analyst S (t_s -> a_s) initially cannot reach a_s because a_s is not ingested yet.
	f.Ingested.Put("persons", "p_x", map[string]any{"object_id": "p_x"}, now)
	f.Ingested.Put("accounts", "a_a", map[string]any{"object_id": "a_a", "person_id": "p_x"}, now)
	addTrigger(f, "t_a", "a_a")
	addTrigger(f, "t_s", "a_s")

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{
		{Ref: selRef("transactions", "t_a")},
		{Ref: selRef("transactions", "t_s")},
	}, nil)
	require.NoError(t, err)
	require.Contains(t, selectedTables(f), "persons/p_x")

	// Ingest a_s linking to p_x, remove t_a, and add 49 new analyst transactions
	// whose new accounts fill the 50-item pending cap alongside a_s.
	f.Ingested.Put("accounts", "a_s", map[string]any{"object_id": "a_s", "person_id": "p_x"}, now)
	var adds []core.SelectionAdd
	for i := 0; i < 49; i++ {
		acc, id := fmt.Sprintf("a_new_%02d", i), fmt.Sprintf("t_new_%02d", i)
		f.Ingested.Put("accounts", acc, map[string]any{"object_id": acc}, now)
		addTrigger(f, id, acc)
		adds = append(adds, core.SelectionAdd{Ref: selRef("transactions", id)})
	}
	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, adds, []core.ObjectRef{selRef("transactions", "t_a")})
	require.NoError(t, err)
	assert.Contains(t, selectedTables(f), "persons/p_x", "existing context reachable via t_s -> a_s must survive")
}
