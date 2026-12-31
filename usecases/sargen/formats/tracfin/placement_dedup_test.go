package tracfin_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// The placement dedupes on the transaction object and
// merges identical persons and references only.

func TestApplyPlacement_SameTransactionListedTwiceIsOneTransaction(t *testing.T) {
	f := planFormat(t)
	doc := core.NewDocument()
	raw := json.RawMessage(`{"persons":[],"financial_refs":[],"transactions":[
	  {"object":{"table":"transactions","object_id":"t-1"}},
	  {"object":{"table":"transactions","object_id":"t-1"}}]}`)
	require.NoError(t, f.ApplyStructured(stepPlacement, doc, raw, core.StructuredContext{}))

	require.Len(t, doc.ItemKeys("work.transactions"), 1, "one transaction object is one working transaction")
	tx := core.Path("work.transactions[" + doc.ItemKeys("work.transactions")[0] + "]")
	assert.Contains(t, doc.ItemSources(tx), core.ObjectRef{Table: "transactions", ObjectID: "t-1"})
}

func TestApplyPlacement_IdenticalPersonEntriesAreOnePerson(t *testing.T) {
	f := planFormat(t)
	doc := core.NewDocument()
	raw := json.RawMessage(`{"persons":[
	  {"kind":"pp","objects":[{"table":"clients","object_id":"c-1"}]},
	  {"kind":"pp","objects":[{"table":"clients","object_id":"c-1"}]}],
	 "financial_refs":[],"transactions":[]}`)
	require.NoError(t, f.ApplyStructured(stepPlacement, doc, raw, core.StructuredContext{}))

	assert.Len(t, doc.ItemKeys("personnes.pp"), 1, "two identical entries describe one person")
}

// Guard: an object may describe two different persons (a company and its
// manager, or two persons sharing a client object).
func TestApplyPlacement_ObjectSharedByDistinctPersonsStaysAllowed(t *testing.T) {
	f := planFormat(t)
	doc := core.NewDocument()
	raw := json.RawMessage(`{"persons":[
	  {"kind":"pm","objects":[{"table":"companies","object_id":"co-1"}]},
	  {"kind":"pp","objects":[{"table":"companies","object_id":"co-1"}]},
	  {"kind":"pp","objects":[{"table":"clients","object_id":"c-1"}]},
	  {"kind":"pp","objects":[{"table":"clients","object_id":"c-1"},{"table":"clients","object_id":"c-2"}]}],
	 "financial_refs":[],"transactions":[]}`)
	require.NoError(t, f.ApplyStructured(stepPlacement, doc, raw, core.StructuredContext{}))

	assert.Len(t, doc.ItemKeys("personnes.pm"), 1)
	assert.Len(t, doc.ItemKeys("personnes.pp"), 3, "a shared object does not merge distinct persons")
}

func TestApplyPlacement_IdenticalFinancialReferencesAreOne(t *testing.T) {
	f := planFormat(t)
	doc := core.NewDocument()
	ref := `{"ref_kind":"Iban","owners":[{"person_index":0,"lien":"titulaire"}],"objects":[{"table":"accounts","object_id":"a-1"}]}`
	raw := json.RawMessage(`{"persons":[{"kind":"pp","objects":[{"table":"clients","object_id":"c-1"}]}],
	 "financial_refs":[` + ref + `,` + ref + `],"transactions":[]}`)
	require.NoError(t, f.ApplyStructured(stepPlacement, doc, raw, core.StructuredContext{}))

	assert.Len(t, doc.ItemKeys("personnes.pp[pp-1].referencesFinancieres.referenceFinanciereIban"), 1,
		"two identical references under the same owner are one")
}

// Guard: the same account declared under two owners is one reference per owner.
func TestApplyPlacement_SameObjectsUnderTwoOwnersStayTwoReferences(t *testing.T) {
	f := planFormat(t)
	doc := core.NewDocument()
	raw := json.RawMessage(`{"persons":[
	  {"kind":"pp","objects":[{"table":"clients","object_id":"c-1"}]},
	  {"kind":"pp","objects":[{"table":"clients","object_id":"c-2"}]}],
	 "financial_refs":[
	  {"ref_kind":"Iban","owners":[{"person_index":0,"lien":"titulaire"}],"objects":[{"table":"accounts","object_id":"a-1"}]},
	  {"ref_kind":"Iban","owners":[{"person_index":1,"lien":"co-titulaire"}],"objects":[{"table":"accounts","object_id":"a-1"}]}],
	 "transactions":[]}`)
	require.NoError(t, f.ApplyStructured(stepPlacement, doc, raw, core.StructuredContext{}))

	assert.Len(t, doc.ItemKeys("personnes.pp[pp-1].referencesFinancieres.referenceFinanciereIban"), 1)
	assert.Len(t, doc.ItemKeys("personnes.pp[pp-2].referencesFinancieres.referenceFinanciereIban"), 1)
}

// An object listed twice does not make another list the same one, whatever the order.
func TestApplyPlacement_AnObjectListedTwiceHidesNoOther(t *testing.T) {
	repeated := `{"kind":"pp","objects":[{"table":"clients","object_id":"A"},{"table":"clients","object_id":"A"}]}`
	both := `{"kind":"pp","objects":[{"table":"clients","object_id":"A"},{"table":"clients","object_id":"B"}]}`
	for _, persons := range []string{repeated + "," + both, both + "," + repeated} {
		doc := core.NewDocument()
		raw := json.RawMessage(`{"persons":[` + persons + `],"financial_refs":[],"transactions":[]}`)
		require.NoError(t, planFormat(t).ApplyStructured(stepPlacement, doc, raw, core.StructuredContext{}))
		assert.Len(t, doc.ItemKeys("personnes.pp"), 2)
	}
}

// A list the model forgot is not an empty list: nothing would say that the
// transactions are missing, and the generation cannot be run again.
func TestApplyPlacement_AMissingListIsRefused(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{"persons":[],"financial_refs":[],"transactions":[]}`:   true,
		`{"persons":[],"financial_refs":[]}`:                     false,
		`{"persons":[],"financial_refs":[],"transactions":null}`: false,
	} {
		err := planFormat(t).ApplyStructured(stepPlacement, core.NewDocument(), json.RawMessage(raw), core.StructuredContext{})
		assert.Equal(t, ok, err == nil, "%s: %v", raw, err)
	}
}
