package engine

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// An auto-added object is a selected object like the others for the sources a
// fill may cite, and the structured context reports it as auto-added.
func TestAutoAddedObjectIsCitableAndReported(t *testing.T) {
	txn := agentSelection("transactions", "txn-1", map[string]any{"object_id": "txn-1", "account_id": "acc-1"})
	acc := agentSelection("accounts", "acc-1", map[string]any{"object_id": "acc-1", "name": "ACME"})
	acc.AutoAdded = true
	sel := []models.SarSelectedObject{txn, acc}

	doc := core.NewDocument()
	item := doc.AddItem("work.transactions", "transactions", core.ObjectRef{Table: "transactions", ObjectID: "txn-1"})
	allowed := AllowedSources(doc, sel, toolsDataModel(), nil)(item.Child("montant"))
	assert.Contains(t, allowed, core.ObjectRef{Table: "accounts", ObjectID: "acc-1"})

	sc := StructuredContextFor(sel, toolsDataModel())
	assert.True(t, sc.IsAutoAdded(core.ObjectRef{Table: "accounts", ObjectID: "acc-1"}))
	assert.False(t, sc.IsAutoAdded(core.ObjectRef{Table: "transactions", ObjectID: "txn-1"}))
}

func TestStructuredContextCarriesTableSemantics(t *testing.T) {
	dm := toolsDataModel()
	tr := dm.Tables["transactions"]
	tr.SemanticType = models.SemanticTypeTransaction
	dm.Tables["transactions"] = tr
	ac := dm.Tables["accounts"]
	ac.SemanticType = models.SemanticTypeAccount
	dm.Tables["accounts"] = ac
	sel := []models.SarSelectedObject{
		agentSelection("transactions", "txn-1", map[string]any{"object_id": "txn-1"}),
		agentSelection("accounts", "acc-1", map[string]any{"object_id": "acc-1"}),
	}
	sc := StructuredContextFor(sel, dm)
	assert.False(t, sc.CanCarryEntity(core.ObjectRef{Table: "transactions", ObjectID: "txn-1"}))
	assert.False(t, sc.CanCarryEntity(core.ObjectRef{Table: "accounts", ObjectID: "acc-1"}))
	assert.True(t, sc.CanCarryEntity(core.ObjectRef{Table: "unknown", ObjectID: "x"}), "unknown semantic: nothing assumed")
}

// The structured context carries, for each auto-added object, the object it was
// reached from, so that a format can follow the chain up to the analyst's choice.
func TestStructuredContextCarriesTheReachedFromChain(t *testing.T) {
	txn := agentSelection("transactions", "txn-1", map[string]any{"object_id": "txn-1"})
	acc := agentSelection("accounts", "acc-1", map[string]any{"object_id": "acc-1"})
	acc.AutoAdded = true
	acc.ReachedFrom = &models.SarReachedFrom{TableName: "transactions", ObjectId: "txn-1", Link: "account"}
	holder := agentSelection("persons", "p-1", map[string]any{"object_id": "p-1"})
	holder.AutoAdded = true
	holder.ReachedFrom = &models.SarReachedFrom{TableName: "accounts", ObjectId: "acc-1", Link: "holder"}

	sc := StructuredContextFor([]models.SarSelectedObject{txn, acc, holder}, toolsDataModel())

	assert.Equal(t, []core.ObjectRef{{Table: "transactions", ObjectID: "txn-1"}}, sc.ChoicesBehind(core.ObjectRef{Table: "accounts", ObjectID: "acc-1"}))
	assert.Equal(t, core.ObjectRef{Table: "accounts", ObjectID: "acc-1"}, sc.ReachedFrom[core.ObjectRef{Table: "persons", ObjectID: "p-1"}])
	_, known := sc.ReachedFrom[core.ObjectRef{Table: "transactions", ObjectID: "txn-1"}]
	assert.False(t, known, "an analyst object has no reached-from")
}

// Two choices lead to the same holder and only one is recorded on its row: both are
// behind it, also when the recorded one was removed from the selection.
func TestStructuredContextFindsEveryChoiceBehindAParent(t *testing.T) {
	dm := models.DataModel{Tables: map[string]models.Table{
		"persons": {Name: "persons", LinksToSingle: map[string]models.LinkToSingle{}},
		"accounts": {Name: "accounts", LinksToSingle: map[string]models.LinkToSingle{"holder": {
			Name: "holder", ChildTableName: "accounts", ChildFieldName: "person_id", ParentTableName: "persons", ParentFieldName: "object_id",
		}}},
	}}
	account := func(id string, auto bool) models.SarSelectedObject {
		o := agentSelection("accounts", id, map[string]any{"object_id": id, "person_id": "p-1"})
		o.AutoAdded = auto
		return o
	}
	holder := agentSelection("persons", "p-1", map[string]any{"object_id": "p-1"})
	holder.AutoAdded = true
	holder.ReachedFrom = &models.SarReachedFrom{TableName: "accounts", ObjectId: "acc-1", Link: "holder"}
	ref := func(table, id string) core.ObjectRef { return core.ObjectRef{Table: table, ObjectID: id} }

	sc := StructuredContextFor([]models.SarSelectedObject{account("acc-1", false), account("acc-2", false), account("acc-3", true), holder}, dm)
	assert.ElementsMatch(t, []core.ObjectRef{ref("accounts", "acc-1"), ref("accounts", "acc-2")}, sc.ChoicesBehind(ref("persons", "p-1")),
		"never through an object added automatically")

	sc = StructuredContextFor([]models.SarSelectedObject{account("acc-2", false), holder}, dm)
	assert.Equal(t, []core.ObjectRef{ref("accounts", "acc-2")}, sc.ChoicesBehind(ref("persons", "p-1")))
	assert.Empty(t, sc.ChoicesBehind(ref("accounts", "acc-2")), "an analyst object has no choice behind it")
}
