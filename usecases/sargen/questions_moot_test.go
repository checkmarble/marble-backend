package sargen

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// seedTransactions replaces the transactions of the document, then computes.
// The counterparties are free text, so no direction is derived.
func seedTransactions(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration, txs ...map[string]string) []core.Path {
	t.Helper()
	format, err := uc.formatOf(d)
	require.NoError(t, err)
	var items []core.Path
	genEditDoc(t, f, d.Id, func(doc *core.Document) {
		for _, k := range doc.ItemKeys("work.transactions") {
			doc.RemoveItem(core.Path("work.transactions").Key(k))
		}
		delete(doc.Values, "operations.montantTotal")
		for _, tx := range txs {
			item := doc.AddItem("work.transactions", "transactions")
			vals := map[string]string{
				"devise": "EUR", "date": "2026-03-01", "typeOperation": "OT10", "paysOrigine": "FR", "paysArrivee": "DE",
				"emetteurLibre": "Payer", "beneficiaireLibre": "Payee", "refEmission": "ref 1", "refReception": "ref 2",
			}
			for name, v := range tx {
				vals[name] = v
			}
			for name, v := range vals {
				doc.Values[item.Child(name)] = core.Value{Value: v, Origin: core.OriginLLM}
			}
			items = append(items, item)
		}
		core.ComputeInto(format, doc)
	})
	return items
}

// seedDocumentQuestions stores what the format asks about the document, as a
// generation does.
func seedDocumentQuestions(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration) []models.SarQuestion {
	t.Helper()
	format, err := uc.formatOf(d)
	require.NoError(t, err)
	var out []models.SarQuestion
	for _, draft := range format.(core.DocumentQuestioner).DocumentQuestions(decodeDoc(t, f.Repo.Declarations[d.Id].Document)) {
		q := f.SeedQuestion(t, d.Id, draft.Paths, draft.Text, draft.Options)
		if draft.Blocking {
			q.Severity = models.SarQuestionSeverityBlocking
			f.Gen.Questions[q.Id] = q
		}
		out = append(out, q)
	}
	return out
}

// The analyst settles the amount at stake without answering the question itself:
// the question has no object any more, it must not keep the export closed.
func TestEdit_ClosesTheAmountQuestionTheDocumentNoLongerRaises(t *testing.T) {
	credit := map[string]string{"montant": "100", "sens": "credit"}
	debit := map[string]string{"montant": "40", "sens": "debit"}
	setField := func(path func(txs []core.Path) core.Path, value string) func(*Usecase, *fakes, models.SarDeclaration, []core.Path) error {
		return func(uc *Usecase, f *fakes, d models.SarDeclaration, txs []core.Path) error {
			_, err := uc.UpdateFields(f.Ctx, d.Id, d.Version, []core.Fill{{Path: path(txs), Value: value}})
			return err
		}
	}
	for name, tc := range map[string]struct {
		txs     []map[string]string
		edit    func(*Usecase, *fakes, models.SarDeclaration, []core.Path) error
		total   string
		finding bool // the review contested the question: a blocking finding stands for it
	}{
		"the direction of the transaction is set": {
			txs:  []map[string]string{{"montant": "500"}},
			edit: setField(func(txs []core.Path) core.Path { return txs[0].Child("sens") }, "credit"), total: "500",
		},
		"the total is typed": {
			txs:  []map[string]string{credit, debit},
			edit: setField(func([]core.Path) core.Path { return "operations.montantTotal" }, "75"), total: "75",
		},
		"the only debit is removed": {
			txs: []map[string]string{credit, debit},
			edit: func(uc *Usecase, f *fakes, d models.SarDeclaration, txs []core.Path) error {
				_, err := uc.RemoveItem(f.Ctx, d.Id, d.Version, txs[1])
				return err
			}, total: "100",
		},
		"a blocking finding stands for the question": {
			txs:  []map[string]string{credit, debit},
			edit: setField(func([]core.Path) core.Path { return "operations.montantTotal" }, "75"), total: "75", finding: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			uc, f := newTestUsecase(t)
			d := seedValidDeclaration(t, uc, f)
			txs := seedTransactions(t, uc, f, d, tc.txs...)
			qs := seedDocumentQuestions(t, uc, f, d)
			require.Len(t, qs, 1)
			if tc.finding {
				q := qs[0]
				q.Kind = models.SarQuestionKindReviewFinding
				f.Gen.Questions[q.Id] = q
			}
			requireExportBlockedBy(t, uc, f, d, qs[0].Text)

			require.NoError(t, tc.edit(uc, f, f.Repo.Declarations[d.Id], txs))

			assert.Equal(t, models.SarQuestionStatusResolved, f.Gen.Questions[qs[0].Id].Status)
			_, err := uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
			require.NoError(t, err)
			assert.Equal(t, tc.total, decodeDoc(t, f.Repo.Declarations[d.Id].Document).Values["operations.montantTotal"].Value)
		})
	}
}

// Only the questions of the format are closed that way, and only once the
// document stops raising them.
func TestEdit_KeepsTheQuestionsThatStillHaveAnObject(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	seedTransactions(t, uc, f, d, map[string]string{"montant": "100", "sens": "credit"}, map[string]string{"montant": "40", "sens": "debit"})
	amount := seedDocumentQuestions(t, uc, f, d)[0]
	// A question of the model on the same field is its own question.
	task := uuid.New()
	model := f.SeedQuestion(t, d.Id, []core.Path{"work.sensMontantTotal"}, "Which flows carry the suspicion?", nil)
	model.TaskId = &task
	f.Gen.Questions[model.Id] = model

	_, err := uc.UpdateFields(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, []core.Fill{{Path: "context.general.refInterne", Value: "REF-2"}})
	require.NoError(t, err)
	assert.Equal(t, models.SarQuestionStatusOpen, f.Gen.Questions[amount.Id].Status, "both directions are still there")

	_, err = uc.UpdateFields(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, []core.Fill{{Path: "operations.montantTotal", Value: "75"}})
	require.NoError(t, err)
	assert.Equal(t, models.SarQuestionStatusResolved, f.Gen.Questions[amount.Id].Status)
	assert.Equal(t, models.SarQuestionStatusOpen, f.Gen.Questions[model.Id].Status)
}

// Once the question is closed, undoing what closed it leaves the export closed:
// the total is empty again and it is required.
func TestEdit_TheExportStaysClosedWhenTheAmountIsUndeterminedAgain(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	txs := seedTransactions(t, uc, f, d, map[string]string{"montant": "100", "sens": "credit"}, map[string]string{"montant": "40", "sens": "debit"})
	seedDocumentQuestions(t, uc, f, d)
	for _, direction := range []string{"credit", "debit"} {
		_, err := uc.UpdateFields(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, []core.Fill{{Path: txs[1].Child("sens"), Value: direction}})
		require.NoError(t, err)
	}
	_, err := uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
	var ie *IssuesError
	require.ErrorAs(t, err, &ie)
	require.Len(t, ie.SarIssues(), 1)
	assert.Equal(t, core.Path("operations.montantTotal"), ie.SarIssues()[0].Path)
}

// A question that proposes to link transactions to a declared person has no object
// once that person is removed, and no option may point to a removed item.
func TestRemoveItem_LeavesNoOptionPointingToTheRemovedPerson(t *testing.T) {
	const iban = "FR1420041010050500013M02606"
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	var person core.Path
	genEditDoc(t, f, d.Id, func(doc *core.Document) {
		person = doc.AddItem("personnes.pp", "pp")
		doc.Values[person.Child("etatCivil.nomNaissance")] = core.Value{Value: "Martin", Origin: core.OriginLLM}
		ref := doc.AddItem(person.Child("referencesFinancieres.referenceFinanciereIban"), "referenceFinanciereIban")
		doc.Values[ref.Child("iban")] = core.Value{Value: iban, Origin: core.OriginLLM}
	})
	txs := seedTransactions(t, uc, f, d, map[string]string{"montant": "10", "sens": "credit", "refEmission": iban})
	link := seedDocumentQuestions(t, uc, f, d)
	require.Len(t, link, 1)
	beneficiary := txs[0].Child("beneficiairePersonne")
	task := uuid.New()
	model := f.SeedQuestion(t, d.Id, []core.Path{beneficiary}, "Who is the beneficiary?", []core.QuestionOption{
		{Label: "Martin", Fills: []core.Fill{{Path: beneficiary, Value: string(person), Origin: core.OriginManual}}},
		{Label: "Pp 1", Fills: []core.Fill{{Path: beneficiary, Value: string(removedItem), Origin: core.OriginManual}}},
	})
	model.TaskId = &task
	f.Gen.Questions[model.Id] = model

	_, err := uc.RemoveItem(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, person)
	require.NoError(t, err)

	assert.Empty(t, openOn(f, txs[0].Child("emetteurPersonne")), "nobody to link the transfer to")
	left := openOn(f, beneficiary)
	require.Len(t, left, 1)
	q, err := questionFromModel(left[0])
	require.NoError(t, err)
	require.Len(t, q.Options, 1)
	assert.Equal(t, "Pp 1", q.Options[0].Label)
}
