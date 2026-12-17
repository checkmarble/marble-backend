package sargen

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/checkmarble/marble-backend/utils"
)

// Shared helpers for the Task 9 tests (selection, candidates, navigation, analysis).

const (
	selFormatKey = "tracfin:FR:1.4.0"
)

// selSetup creates a TRACFIN declaration on the test case (version 1).
func selSetup(t *testing.T) (*Usecase, *fakes, uuid.UUID) {
	t.Helper()
	uc, f := newTestUsecase(t)
	st, err := uc.CreateDeclaration(f.Ctx, f.CaseId, selFormatKey)
	require.NoError(t, err)
	require.Equal(t, 1, st.Declaration.Version)
	return uc, f, st.Declaration.Id
}

func selRef(table, objectId string) core.ObjectRef {
	return core.ObjectRef{Table: table, ObjectID: objectId}
}

// selOtherOrgCtx carries credentials of an organization that owns nothing here.
func selOtherOrgCtx() context.Context {
	return context.WithValue(context.Background(), utils.ContextKeyCredentials,
		models.Credentials{OrganizationId: uuid.New()})
}

// selAddCaseEntity stores an ingested object and adds it to the case entities.
func selAddCaseEntity(f *fakes, table, objectId string, data map[string]any) {
	f.Ingested.Put(table, objectId, data, time.Now())
	f.CaseEntities.Refs = append(f.CaseEntities.Refs, models.CaseEntityRef{TableName: table, ObjectId: objectId})
}

// selDataModel: transactions -[account]-> accounts (to single), and accounts
// -> transactions by account_id (navigation option, to many).
func selDataModel(f *fakes) {
	f.DataModel.Model = models.DataModel{Tables: map[string]models.Table{
		"transactions": {
			Name: "transactions",
			Fields: map[string]models.Field{
				"object_id":  {Name: "object_id", DataType: models.String},
				"account_id": {Name: "account_id", DataType: models.String},
			},
			LinksToSingle: map[string]models.LinkToSingle{
				"account": {
					Name:            "account",
					ChildTableName:  "transactions",
					ChildFieldName:  "account_id",
					ParentTableName: "accounts",
					ParentFieldName: "object_id",
				},
			},
		},
		"accounts": {
			Name:   "accounts",
			Fields: map[string]models.Field{"object_id": {Name: "object_id", DataType: models.String}},
			NavigationOptions: []models.NavigationOption{{
				SourceTableName:   "accounts",
				SourceFieldName:   "object_id",
				TargetTableName:   "transactions",
				FilterFieldName:   "account_id",
				OrderingFieldName: "object_id",
				Status:            models.IndexStatusValid,
			}},
		},
	}}
}

// ---- UpdateSelection ----

func TestUpdateSelection_UnreachableObjectForbidden(t *testing.T) {
	uc, f, declId := selSetup(t)
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1"}, time.Now())
	// a9 exists in the ingested data but is neither a candidate nor reached through a link.
	f.Ingested.Put("accounts", "a9", map[string]any{"object_id": "a9"}, time.Now())

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a9")}}, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, models.ForbiddenError)

	assert.Empty(t, f.Selection.Rows, "nothing must be selected")
	st, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	assert.Equal(t, 1, st.Declaration.Version, "version must not change")
}

func TestUpdateSelection_TriggerObjectSnapshotComesFromDecision(t *testing.T) {
	uc, f, declId := selSetup(t)
	// The trigger object is NOT in the ingested data: the snapshot must come from the decision.
	decisionId := f.Decisions.Add(f.OrgId, "transactions",
		map[string]any{"object_id": "t1", "amount": 42}, time.Now())

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)

	require.Len(t, f.Selection.Rows, 1)
	row := f.Selection.Rows[0]
	assert.Equal(t, "transactions", row.TableName)
	assert.Equal(t, "t1", row.ObjectId)
	assert.EqualValues(t, 42, row.Snapshot["amount"])
	assert.Equal(t, "t1", row.Snapshot["object_id"])
	assert.Equal(t, models.SarOriginKindDecision, row.Origin)
	require.NotNil(t, row.SourceDecisionId, "the decision the snapshot comes from is recorded")
	assert.Equal(t, decisionId, *row.SourceDecisionId)
	assert.Equal(t, 2, st.Declaration.Version)
}

func TestUpdateSelection_SameTriggerObjectInTwoDecisionsUsesLatest(t *testing.T) {
	uc, f, declId := selSetup(t)
	now := time.Now()
	// The most recent decision is read first, then an older one: the order
	// of the decisions read must not matter.
	latest := f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "amount": 2}, now)
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "amount": 1}, now.Add(-time.Hour))

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)

	require.Len(t, f.Selection.Rows, 1)
	row := f.Selection.Rows[0]
	assert.EqualValues(t, 2, row.Snapshot["amount"], "the most recent decision must provide the snapshot")
	assert.Equal(t, models.SarOriginKindDecision, row.Origin)
	require.NotNil(t, row.SourceDecisionId)
	assert.Equal(t, latest, *row.SourceDecisionId, "the recorded decision is the one the snapshot comes from")
}

func TestUpdateSelection_IngestedObjectHasNoSourceDecision(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1", "name": "Acme"})

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)

	require.Len(t, f.Selection.Rows, 1)
	assert.Equal(t, models.SarOriginKindIngested, f.Selection.Rows[0].Origin)
	assert.Nil(t, f.Selection.Rows[0].SourceDecisionId)
}

func TestSnapshotSurvivesSourceDeletion(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1", "name": "Acme"})
	f.Ingested.Put("transactions", "t1", map[string]any{"object_id": "t1", "account_id": "a1"}, time.Now())

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)

	// The selected account disappears from the client data; its transaction stays.
	f.Ingested.Remove("accounts", "a1")

	rows, err := uc.selectionRepo.ListSarSelection(f.Ctx, nil, declId)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "Acme", rows[0].Snapshot["name"])

	st, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	assert.Equal(t, declId, st.Declaration.Id)

	// Candidates and navigation from the selected object still work.
	selDataModel(f)
	cands, err := uc.ListCandidates(f.Ctx, declId)
	require.NoError(t, err)
	for _, c := range cands {
		if c.Ref == selRef("accounts", "a1") {
			assert.True(t, c.Selected)
		}
	}
	got, _, err := uc.Navigate(f.Ctx, declId, selRef("accounts", "a1"), "transactions.account_id", nil, 10)
	require.NoError(t, err, "the selected account is navigated from its frozen copy")
	require.Len(t, got, 1)
	assert.Equal(t, selRef("transactions", "t1"), got[0].Ref)
}

func TestUpdateSelection_IncrementsVersionAndStaleVersionConflicts(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})
	selAddCaseEntity(f, "accounts", "a2", map[string]any{"object_id": "a2"})

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Declaration.Version)

	// Version 1 is stale now.
	_, err = uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a2")}}, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, models.ConflictError)
	assert.Len(t, f.Selection.Rows, 1, "a stale update must not write anything")

	st, err = uc.UpdateSelection(f.Ctx, declId, 2, []core.SelectionAdd{{Ref: selRef("accounts", "a2")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 3, st.Declaration.Version)
	assert.Len(t, f.Selection.Rows, 2)
}

func TestUpdateSelection_ReachedThroughLink(t *testing.T) {
	uc, f, declId := selSetup(t)
	selDataModel(f)
	// t1 is a trigger object of a decision and points to account a1 through the "account" link.
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "account_id": "a1"}, time.Now())
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1", "name": "Acme"}, time.Now())

	reached := &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "account"}
	st, err := uc.UpdateSelection(f.Ctx, declId, 1,
		[]core.SelectionAdd{{Ref: selRef("accounts", "a1"), ReachedFrom: reached}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Declaration.Version)

	require.Len(t, f.Selection.Rows, 1)
	row := f.Selection.Rows[0]
	assert.Equal(t, "accounts", row.TableName)
	assert.Equal(t, "a1", row.ObjectId)
	require.NotNil(t, row.ReachedFrom)
	assert.Equal(t, *reached, *row.ReachedFrom)
	assert.Equal(t, models.SarOriginKindIngested, row.Origin)
	assert.Equal(t, "Acme", row.Snapshot["name"])
}

func TestUpdateSelection_RemoveObject(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	require.Len(t, f.Selection.Rows, 1)

	st, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, nil, []core.ObjectRef{selRef("accounts", "a1")})
	require.NoError(t, err)
	assert.Empty(t, f.Selection.Rows)
	assert.Equal(t, 3, st.Declaration.Version)
}

// ---- UpdateAnalysis ----

func TestUpdateAnalysis_WritesAnalyseField(t *testing.T) {
	uc, f, declId := selSetup(t)

	st, err := uc.UpdateAnalysis(f.Ctx, declId, 1, "Analyse du soupçon.", "Informations complémentaires.")
	require.NoError(t, err)

	assert.Equal(t, 2, st.Declaration.Version)
	assert.Equal(t, "Analyse du soupçon.", st.Declaration.Analysis)
	assert.Equal(t, "Informations complémentaires.", st.Declaration.ExtraInfo)

	stored := f.Repo.Declarations[declId]
	assert.Equal(t, "Analyse du soupçon.", stored.Analysis)
	assert.Equal(t, "Informations complémentaires.", stored.ExtraInfo)
	assert.Equal(t, 2, stored.Version)

	require.NotNil(t, st.Doc)
	v, ok := st.Doc.Values[core.Path("analyse")]
	require.True(t, ok, "the analyse field must be written in the document")
	assert.Equal(t, "Analyse du soupçon.", v.Value)
	assert.Equal(t, core.OriginManual, v.Origin)
}

// ---- security (negative) ----

func TestUpdateSelection_NegativeLinkCases(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name       string
		add        func(f *fakes) core.SelectionAdd
		wantErr    error
		wantNoRead bool
	}{
		{
			name:       "reached from an object that is neither candidate nor selected",
			wantNoRead: true,
			add: func(f *fakes) core.SelectionAdd {
				f.Ingested.Put("transactions", "t9", map[string]any{"object_id": "t9", "account_id": "a1"}, now)
				return core.SelectionAdd{Ref: selRef("accounts", "a1"),
					ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t9", Link: "account"}}
			},
			wantErr: models.ForbiddenError,
		},
		{
			name: "unknown link name",
			add: func(f *fakes) core.SelectionAdd {
				return core.SelectionAdd{Ref: selRef("accounts", "a1"),
					ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "nope"}}
			},
			wantErr: models.ForbiddenError,
		},
		{
			name: "link not targeting the table of the object",
			add: func(f *fakes) core.SelectionAdd {
				f.Ingested.Put("customers", "c1", map[string]any{"object_id": "c1"}, now)
				return core.SelectionAdd{Ref: selRef("customers", "c1"),
					ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "account"}}
			},
			wantErr: models.ForbiddenError,
		},
		{
			name: "object exists but is not the one the link leads to",
			add: func(f *fakes) core.SelectionAdd {
				return core.SelectionAdd{Ref: selRef("accounts", "a2"),
					ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "account"}}
			},
			wantErr: models.ForbiddenError,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uc, f, declId := selSetup(t)
			selDataModel(f)
			f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "account_id": "a1"}, now)
			f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1"}, now)
			f.Ingested.Put("accounts", "a2", map[string]any{"object_id": "a2"}, now)
			add := tc.add(f)

			_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{add}, nil)
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.wantErr)
			if tc.wantNoRead {
				assert.Equal(t, 0, f.Ingested.Reads, "nothing may be read from an unreachable source")
			}
			assert.Empty(t, f.Selection.Rows)
			assert.Equal(t, 1, f.Repo.Declarations[declId].Version)
		})
	}
}

func TestUpdateSelection_OtherOrgForbidden(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})

	_, err := uc.UpdateSelection(selOtherOrgCtx(), declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, models.ForbiddenError)
	assert.Empty(t, f.Selection.Rows)
}

func TestUpdateSelection_DedupesAddAndRejectsAddRemoveOfSameRef(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})
	ref := selRef("accounts", "a1")

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: ref}, {Ref: ref}}, nil)
	require.NoError(t, err)
	assert.Len(t, f.Selection.Rows, 1)

	_, err = uc.UpdateSelection(f.Ctx, declId, 2, []core.SelectionAdd{{Ref: ref}}, []core.ObjectRef{ref})
	require.Error(t, err)
	assert.ErrorIs(t, err, models.BadParameterError)
	assert.Equal(t, 2, f.Repo.Declarations[declId].Version)
}

func TestUpdateAnalysis_EmptyClearsField(t *testing.T) {
	uc, f, declId := selSetup(t)
	_, err := uc.UpdateAnalysis(f.Ctx, declId, 1, "Texte", "")
	require.NoError(t, err)

	st, err := uc.UpdateAnalysis(f.Ctx, declId, 2, "", "")
	require.NoError(t, err)
	v := st.Doc.Values[core.Path("analyse")]
	assert.Equal(t, "", v.Value)
	assert.Equal(t, "", st.Declaration.Analysis)
}

func TestAnalystLeaf(t *testing.T) {
	uc, f, declId := selSetup(t)
	st, err := uc.GetDeclaration(f.Ctx, declId)
	require.NoError(t, err)
	path, err := st.Format.Spec().AnalystLeaf()
	require.NoError(t, err)
	assert.Equal(t, core.Path("analyse"), path)

	none, err := (&core.Spec{Root: &core.Node{}}).AnalystLeaf()
	require.NoError(t, err)
	assert.Equal(t, core.Path(""), none)

	two, err := (&core.Spec{Root: &core.Node{Children: []*core.Node{
		{Template: "a", Kind: core.NodeField, Nature: core.NatureAnalyst},
		{Template: "b", Kind: core.NodeField, Nature: core.NatureAnalyst},
	}}}).AnalystLeaf()
	require.Error(t, err)
	assert.Equal(t, core.Path(""), two)
}

func TestUpdateSelection_NothingToChangeKeepsVersion(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})
	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	require.Equal(t, 2, st.Declaration.Version)

	st, err = uc.UpdateSelection(f.Ctx, declId, 2, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Declaration.Version, "an empty update must not bump the version")

	st, err = uc.UpdateSelection(f.Ctx, declId, 2, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Declaration.Version, "re-adding a selected object changes nothing")
	assert.Equal(t, 2, f.Repo.Declarations[declId].Version)
}

func TestGetSelection_OtherOrgForbiddenAndFrozenAfterSourceChange(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1", "name": "Acme", "balance": 10})
	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("accounts", "a1")}}, nil)
	require.NoError(t, err)

	// The source changes after the selection.
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1", "name": "Changed", "balance": 99}, time.Now())

	got, err := uc.GetSelection(f.Ctx, declId)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "Acme", got[0].Snapshot["name"], "the snapshot is frozen")
	assert.EqualValues(t, 10, got[0].Snapshot["balance"])
	assert.IsType(t, float64(0), got[0].Snapshot["balance"], "the stored snapshot went through JSON")

	_, err = uc.GetSelection(selOtherOrgCtx(), declId)
	assert.ErrorIs(t, err, models.ForbiddenError)
}

// UpdateSelection only needs the trigger objects of the case: it must not run
// the heavy decision loader (D2).
func TestUpdateSelection_DoesNotLoadRulesOfEveryCaseDecision(t *testing.T) {
	uc, f, declId := selSetup(t)
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1"}, time.Now())

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	assert.Positive(t, f.Decisions.LightCalls, "selection reads the case decisions through the light reader")
}

// Reaching an object from a selected object is checked against the frozen copy
// of that object (D3): a2 is not reached from the a1 frozen in the selection.
func TestUpdateSelection_ReachedFromUsesFrozenCopy(t *testing.T) {
	uc, f, declId := selSetup(t)
	selDataModel(f)
	base := time.Now().Add(-time.Hour)
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "account_id": "a1"}, base)
	f.Ingested.Put("accounts", "a1", map[string]any{"object_id": "a1"}, base)
	f.Ingested.Put("accounts", "a2", map[string]any{"object_id": "a2"}, base)

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{Ref: selRef("transactions", "t1")}}, nil)
	require.NoError(t, err)
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "account_id": "a2"}, time.Now())

	_, err = uc.UpdateSelection(f.Ctx, declId, st.Declaration.Version, []core.SelectionAdd{{
		Ref:         selRef("accounts", "a2"),
		ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "account"},
	}}, nil)
	require.ErrorIs(t, err, models.ForbiddenError, "a2 is not reached from the frozen copy of t1 (account a1)")
	got := map[string]bool{}
	for _, r := range f.Selection.Rows {
		got[r.TableName+"/"+r.ObjectId] = r.AutoAdded
	}
	assert.Equal(t, map[string]bool{"transactions/t1": false, "accounts/a1": true}, got,
		"the trigger object and its direct parent from the frozen copy, not a2")
}

// time.Time values inside the frozen data (not only the origin valid_from) are
// stored in UTC too, nested ones included.
func TestUpdateSelection_FrozenSnapshotTimesAreUTC(t *testing.T) {
	uc, f, declId := selSetup(t)
	selDataModel(f)
	f.Decisions.Add(f.OrgId, "transactions", map[string]any{"object_id": "t1", "account_id": "a1"}, time.Now())
	zone := time.FixedZone("UTC+0545", 5*3600+45*60)
	updatedAt := time.Date(2026, 5, 1, 10, 0, 0, 0, zone)
	f.Ingested.Put("accounts", "a1", map[string]any{
		"object_id":  "a1",
		"updated_at": updatedAt,
		"nested":     map[string]any{"at": updatedAt},
		"list":       []any{updatedAt},
	}, updatedAt)

	_, err := uc.UpdateSelection(f.Ctx, declId, 1, []core.SelectionAdd{{
		Ref:         selRef("accounts", "a1"),
		ReachedFrom: &models.SarReachedFrom{TableName: "transactions", ObjectId: "t1", Link: "account"},
	}}, nil)
	require.NoError(t, err)
	require.Len(t, f.Selection.Rows, 1)

	// The fake repository stores rows through JSON, like the jsonb column: a
	// UTC time is serialized with a "Z" suffix, any other zone with its offset.
	const want = "2026-05-01T04:15:00Z"
	snap := f.Selection.Rows[0].Snapshot
	assert.Equal(t, want, snap["updated_at"])
	assert.Equal(t, want, snap["nested"].(map[string]any)["at"])
	assert.Equal(t, want, snap["list"].([]any)[0])
}

func TestUpdateSelection_RemovingAnUnselectedObjectKeepsVersion(t *testing.T) {
	uc, f, declId := selSetup(t)
	selAddCaseEntity(f, "accounts", "a1", map[string]any{"object_id": "a1"})

	st, err := uc.UpdateSelection(f.Ctx, declId, 1, nil, []core.ObjectRef{selRef("accounts", "a1")})
	require.NoError(t, err)
	assert.Equal(t, 1, st.Declaration.Version, "removing an object that is not selected changes nothing")
	assert.Equal(t, 1, f.Repo.Declarations[declId].Version)
	excl, err := f.Selection.ListSarSelectionExclusions(f.Ctx, nil, declId)
	require.NoError(t, err)
	assert.Empty(t, excl, "no exclusion for an object that was not selected")
}
