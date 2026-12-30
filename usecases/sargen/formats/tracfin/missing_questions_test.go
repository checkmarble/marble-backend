package tracfin_test

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// bareTx is a transaction with an amount, a date and a currency, plus vals.
func bareTx(doc *core.Document, id string, vals map[string]string) core.Path {
	tx := doc.AddItem("work.transactions", "transactions", core.ObjectRef{Table: "transaction", ObjectID: id})
	all := map[string]string{"montant": "10", "date": "2026-03-01", "devise": "EUR", "typeOperation": "OT10"}
	maps.Copy(all, vals)
	for name, v := range all {
		if v != "" {
			doc.Values[tx.Child(name)] = core.Value{Value: v, Origin: core.OriginLLM}
		}
	}
	return tx
}

// counterpartyQuestions keeps the questions that offer to write « Inconnu ».
func counterpartyQuestions(t *testing.T, doc *core.Document) []core.QuestionDraft {
	t.Helper()
	return slices.DeleteFunc(questionsOf(t, doc), func(q core.QuestionDraft) bool {
		return len(q.Options) != 1 || q.Options[0].Label != "Inconnu"
	})
}

func fillsOf(o core.QuestionOption) map[core.Path]string {
	out := map[core.Path]string{}
	for _, f := range o.Fills {
		out[f.Path] = f.Value
	}
	return out
}

func TestMissingCounterparty_OneQuestionPerSideForAllTheTransactions(t *testing.T) {
	issuer := map[string]string{"emetteurLibre": "Payer", "refEmission": "ref", "paysOrigine": "FR"}
	doc := core.NewDocument()
	tx1 := bareTx(doc, "T-1", issuer)
	withCountry := maps.Clone(issuer)
	withCountry["paysArrivee"] = "DE"
	tx2 := bareTx(doc, "T-2", withCountry)

	qs := counterpartyQuestions(t, doc)
	require.Len(t, qs, 1)
	assert.Equal(t, map[core.Path]string{
		tx1.Child("beneficiaireLibre"): "Inconnu", tx1.Child("refReception"): "Inconnue", tx1.Child("paysArrivee"): "XX",
		tx2.Child("beneficiaireLibre"): "Inconnu", tx2.Child("refReception"): "Inconnue",
	}, fillsOf(qs[0].Options[0]), "only what is empty")
	assert.ElementsMatch(t, slices.Collect(maps.Keys(fillsOf(qs[0].Options[0]))), qs[0].Paths)
	assert.Contains(t, qs[0].Text, "beneficiary")
	assert.Contains(t, qs[0].Text, "transaction/T-1, transaction/T-2")
	assert.False(t, qs[0].Blocking)

	f := compFormat(t)
	compApply(t, f, doc, core.ComputeResult{Fills: qs[0].Options[0].Fills})
	compApply(t, f, doc, f.Compute(doc))
	assert.Empty(t, counterpartyQuestions(t, doc), "nothing left to ask")
	for _, i := range f.Validate(doc) {
		assert.False(t, i.Blocks() && i.Path.HasPrefix("operations.operation"), "the operation line is complete: %s %s", i.Path, i.Message)
	}
}

// Nobody known on either side (the direction is not known): one question for both.
func TestMissingCounterparty_NeitherSideKnownIsOneQuestion(t *testing.T) {
	doc := core.NewDocument()
	tx := bareTx(doc, "T-1", nil)
	qs := counterpartyQuestions(t, doc)
	require.Len(t, qs, 1)
	assert.Len(t, qs[0].Options[0].Fills, 6)
	assert.Contains(t, qs[0].Text, "neither the issuer nor the beneficiary")

	// The declared person is put on its side: what is left to know is asked.
	person := doc.AddItem("personnes.pp", "pp")
	doc.Values[tx.Child("beneficiairePersonne")] = core.Value{Value: string(person), Origin: core.OriginManual}
	qs = counterpartyQuestions(t, doc)
	require.Len(t, qs, 2)
	assert.Equal(t, map[core.Path]string{
		tx.Child("emetteurLibre"): "Inconnu", tx.Child("refEmission"): "Inconnue", tx.Child("paysOrigine"): "XX",
	}, fillsOf(qs[0].Options[0]))
	assert.Equal(t, map[core.Path]string{tx.Child("refReception"): "Inconnue", tx.Child("paysArrivee"): "XX"},
		fillsOf(qs[1].Options[0]), "the person is known: no free text")
}

// Cash has one side only.
func TestMissingCounterparty_CashHasNoOtherSide(t *testing.T) {
	for typeOperation, side := range map[string]string{"OT06": "emetteurLibre", "OT07": "beneficiaireLibre"} {
		doc := core.NewDocument()
		tx := bareTx(doc, "T-1", map[string]string{"typeOperation": typeOperation})
		qs := counterpartyQuestions(t, doc)
		require.Len(t, qs, 1, typeOperation)
		assert.Len(t, qs[0].Paths, 3)
		assert.Contains(t, qs[0].Paths, tx.Child(side))
	}
}

// Choosing a legal framework makes other fields required: each gets its question.
func TestNatureQuestions_FollowTheLegalFramework(t *testing.T) {
	const ns = "context.natureSoupcon."
	for name, tc := range map[string]struct {
		codes   []string
		values  map[core.Path]string
		path    core.Path
		options int // -1: no question
	}{
		"criminal offence":            {codes: []string{"CL02"}, path: ns + "natureSoupconPenale[+a]", options: 17},
		"tax fraud":                   {codes: []string{"CL03"}, path: ns + "natureFraudeFiscale[+a]", options: 10},
		"no main framework":           {codes: []string{"CL04"}, path: ns + "cadreLegal[+a]", options: 3},
		"nothing more needed":         {codes: []string{"CL01", "CL05"}, options: -1},
		"no framework yet":            {options: -1},
		"other offence, not detailed": {codes: []string{"CL02"}, values: map[core.Path]string{ns + "natureSoupconPenale": "NSP15"}, path: ns + "autreNatureSoupconPenale"},
		"other fraud, not detailed":   {codes: []string{"CL03"}, values: map[core.Path]string{ns + "natureFraudeFiscale": "NFF10"}, path: ns + "autreNatureFraudeFiscale"},
	} {
		t.Run(name, func(t *testing.T) {
			doc := core.NewDocument()
			add := func(container core.Path, v string) {
				doc.Values[doc.AddItem(container, "x")] = core.Value{Value: v, Origin: core.OriginManual}
			}
			for _, c := range tc.codes {
				add(ns+"cadreLegal", c)
			}
			for container, v := range tc.values {
				add(container, v)
			}
			qs := questionsOf(t, doc)
			if tc.options < 0 {
				assert.Empty(t, qs)
				return
			}
			require.Len(t, qs, 1)
			assert.Equal(t, []core.Path{tc.path}, qs[0].Paths)
			require.Len(t, qs[0].Options, tc.options)
			for _, o := range qs[0].Options {
				require.Len(t, o.Fills, 1)
				assert.Equal(t, tc.path, o.Fills[0].Path)
				assert.NotEmpty(t, o.Label)
			}
		})
	}
}
