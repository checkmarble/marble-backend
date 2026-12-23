package sargen

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

const (
	frameworkNew = core.Path("context.natureSoupcon.cadreLegal[+a]")
	offenceNew   = core.Path("context.natureSoupcon.natureSoupconPenale[+a]")
)

// An edit asks at once what it makes necessary: the analyst does not discover it
// when the export is refused.

// generatedWith is a declaration whose generation is done, with these transactions.
func generatedWith(t *testing.T, txs ...map[string]string) (*Usecase, *fakes, models.SarDeclaration, []core.Path) {
	t.Helper()
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	items := seedTransactions(t, uc, f, d, txs...)
	f.SeedJob(t, d.Id, models.SarJobKindGenerate, models.SarJobStatusDone)
	return uc, f, d, items
}

func editFields(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration, values map[core.Path]string) {
	t.Helper()
	var fills []core.Fill
	for p, v := range values {
		fills = append(fills, core.Fill{Path: p, Value: v})
	}
	_, err := uc.UpdateFields(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, fills)
	require.NoError(t, err)
}

func chooseFirst(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration, q models.SarQuestion) {
	t.Helper()
	_, err := uc.ChooseQuestionOption(f.Ctx, q.Id, f.Repo.Declarations[d.Id].Version, 0)
	require.NoError(t, err)
}

func TestEdit_AsksWhatItMakesNecessary(t *testing.T) {
	uc, f, d, txs := generatedWith(t, map[string]string{"montant": "500", "devise": ""})
	require.Empty(t, openOn(f, amountTotal))

	editFields(t, uc, f, d, map[core.Path]string{txs[0].Child("devise"): "EUR"})

	qs := openOn(f, amountTotal)
	require.Len(t, qs, 1, "the transaction counts now, its direction is not known")
	requireExportBlockedBy(t, uc, f, d, qs[0].Text)

	// The case comes back after it was settled another way: it is asked again.
	editFields(t, uc, f, d, map[core.Path]string{txs[0].Child("sens"): "credit"})
	require.Empty(t, openOn(f, amountTotal))
	editFields(t, uc, f, d, map[core.Path]string{txs[0].Child("sens"): ""})
	assert.Len(t, openOn(f, amountTotal), 1)
}

// Before the first generation the document is empty: nothing is asked yet.
func TestEdit_AsksNothingBeforeTheGeneration(t *testing.T) {
	uc, f := newTestUsecase(t)
	d := seedValidDeclaration(t, uc, f)
	txs := seedTransactions(t, uc, f, d, map[string]string{"montant": "500", "devise": ""})
	editFields(t, uc, f, d, map[core.Path]string{txs[0].Child("devise"): "EUR"})
	assert.Empty(t, f.Gen.Questions)
}

// Answering a question may call for another one on the same list.
func TestChooseQuestionOption_AsksWhatTheAnswerMakesNecessary(t *testing.T) {
	uc, f, d, _ := generatedWith(t, map[string]string{"montant": "100", "sens": "credit"})
	genEditDoc(t, f, d.Id, func(doc *core.Document) {
		for _, container := range []core.Path{"context.natureSoupcon.cadreLegal", "context.natureSoupcon.natureSoupconPenale", "context.natureSoupcon.natureFraudeFiscale"} {
			for _, k := range doc.ItemKeys(container) {
				doc.RemoveItem(container.Key(k))
			}
		}
	})
	task := uuid.New()
	model := f.SeedQuestion(t, d.Id, []core.Path{frameworkNew}, "Quel cadre légal ?",
		[]core.QuestionOption{{Label: "CL04", Fills: []core.Fill{{Path: frameworkNew, Value: "CL04"}}}})
	model.TaskId = &task
	f.Gen.Questions[model.Id] = model

	chooseFirst(t, uc, f, d, model)
	main := openOn(f, frameworkNew)
	require.Len(t, main, 1, "CL04 alone is not enough")

	q, err := questionFromModel(main[0])
	require.NoError(t, err)
	require.Equal(t, "CL02", q.Options[1].Fills[0].Value)
	_, err = uc.ChooseQuestionOption(f.Ctx, q.Id, f.Repo.Declarations[d.Id].Version, 1)
	require.NoError(t, err)
	assert.Empty(t, openOn(f, frameworkNew))
	offence := openOn(f, offenceNew)
	require.Len(t, offence, 1)

	chooseFirst(t, uc, f, d, offence[0])
	assert.Empty(t, openOn(f, offenceNew))
	_, err = uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
	require.NoError(t, err)
}

// The declared person is put on its side: the question on both sides gives way to
// one per side, and no option left writes over that person.
func TestEdit_ReplacesAQuestionWhoseObjectChanged(t *testing.T) {
	nobody := map[string]string{"emetteurLibre": "", "beneficiaireLibre": "", "refEmission": "", "refReception": "", "paysOrigine": "", "paysArrivee": ""}
	uc, f, d, txs := generatedWith(t, nobody, nobody)
	editFields(t, uc, f, d, map[core.Path]string{"context.general.serviceEmetteur": "x"})
	both := openOn(f, txs[0].Child("emetteurLibre"))
	require.Len(t, both, 1)
	require.Len(t, both[0].Paths, 12)

	editFields(t, uc, f, d, map[core.Path]string{
		txs[0].Child("beneficiairePersonne"): string(removedItem), txs[1].Child("beneficiairePersonne"): string(removedItem),
	})
	assert.NotEqual(t, models.SarQuestionStatusOpen, f.Gen.Questions[both[0].Id].Status)
	assert.Empty(t, openOn(f, txs[0].Child("beneficiaireLibre")))
	for _, p := range []core.Path{txs[0].Child("emetteurLibre"), txs[1].Child("refReception")} {
		qs := openOn(f, p)
		require.Len(t, qs, 1, p)
		chooseFirst(t, uc, f, d, qs[0])
	}
	for _, q := range f.Gen.Questions {
		assert.False(t, q.Status == models.SarQuestionStatusOpen && q.Severity != models.SarQuestionSeverityBlocking, q.Text)
	}
}

// What the analyst set aside is not asked again, even on fewer transactions.
func TestEdit_DoesNotAskAgainWhatTheAnalystSetAside(t *testing.T) {
	t.Run("dismissed", func(t *testing.T) {
		noIssuer := map[string]string{"sens": "credit", "emetteurLibre": "", "refEmission": "", "paysOrigine": ""}
		uc, f, d, txs := generatedWith(t, noIssuer, noIssuer)
		editFields(t, uc, f, d, map[core.Path]string{"context.general.serviceEmetteur": "x"})
		qs := openOn(f, txs[0].Child("emetteurLibre"))
		require.Len(t, qs, 1)
		require.NoError(t, uc.DismissQuestion(f.Ctx, qs[0].Id))

		editFields(t, uc, f, d, map[core.Path]string{txs[0].Child("emetteurLibre"): "Payer"})
		assert.Empty(t, openOn(f, txs[1].Child("emetteurLibre")))
	})
	t.Run("left as free text", func(t *testing.T) {
		const iban = "FR1420041010050500013M02606"
		transfer := map[string]string{"sens": "credit", "refEmission": iban}
		uc, f, d, txs := generatedWith(t, transfer, transfer)
		genEditDoc(t, f, d.Id, func(doc *core.Document) {
			ref := doc.AddItem(removedItem.Child("referencesFinancieres.referenceFinanciereIban"), "referenceFinanciereIban")
			doc.Values[ref.Child("iban")] = core.Value{Value: iban, Origin: core.OriginLLM}
		})
		editFields(t, uc, f, d, map[core.Path]string{"context.general.serviceEmetteur": "x"})
		qs := openOn(f, txs[0].Child("emetteurPersonne"))
		require.Len(t, qs, 1)
		_, err := uc.ChooseQuestionOption(f.Ctx, qs[0].Id, f.Repo.Declarations[d.Id].Version, 1)
		require.NoError(t, err)

		_, err = uc.RemoveItem(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version, txs[1])
		require.NoError(t, err)
		assert.Empty(t, openOn(f, txs[0].Child("emetteurPersonne")))
	})
}

// The same transfers now match the account of somebody else: the option that links
// them to the first person must not be left to choose.
func TestEdit_ReplacesAnOptionThatNoLongerMatches(t *testing.T) {
	const iban, other = "FR1420041010050500013M02606", "GB82WEST12345698765432"
	uc, f, d, txs := generatedWith(t, map[string]string{"montant": "10", "sens": "credit", "refEmission": iban})
	var persons, ibans []core.Path
	genEditDoc(t, f, d.Id, func(doc *core.Document) {
		for _, v := range []string{iban, other} {
			p := doc.AddItem("personnes.pp", "pp")
			doc.Values[p.Child("etatCivil.nomNaissance")] = core.Value{Value: "Martin", Origin: core.OriginLLM}
			ref := doc.AddItem(p.Child("referencesFinancieres.referenceFinanciereIban"), "referenceFinanciereIban")
			doc.Values[ref.Child("iban")] = core.Value{Value: v, Origin: core.OriginLLM}
			persons, ibans = append(persons, p), append(ibans, ref.Child("iban"))
		}
	})
	issuer := txs[0].Child("emetteurPersonne")
	seedDocumentQuestions(t, uc, f, d)
	first := openOn(f, issuer)
	require.Len(t, first, 1)

	editFields(t, uc, f, d, map[core.Path]string{"context.general.refInterne": "REF-2"})
	require.Equal(t, models.SarQuestionStatusOpen, f.Gen.Questions[first[0].Id].Status, "nothing changed for this question")

	editFields(t, uc, f, d, map[core.Path]string{ibans[0]: other, ibans[1]: iban})
	assert.Equal(t, models.SarQuestionStatusReplaced, f.Gen.Questions[first[0].Id].Status)
	now := openOn(f, issuer)
	require.Len(t, now, 1)
	chooseFirst(t, uc, f, d, now[0])
	doc := decodeDoc(t, f.Repo.Declarations[d.Id].Document)
	assert.Equal(t, string(persons[1]), doc.Values[issuer].Value)
	assert.Equal(t, iban, doc.Values[core.Path(doc.Values[txs[0].Child("refEmission")].Value).Child("iban")].Value)
}

// The question an edit raises takes the place of the one of the model that offers
// no choice on the same fields.
func TestEdit_ReplacesTheModelQuestionWithoutChoice(t *testing.T) {
	uc, f, d, txs := generatedWith(t, map[string]string{"montant": "100", "sens": "credit", "emetteurLibre": "", "refEmission": "", "paysOrigine": ""})
	task := uuid.New()
	model := models.SarQuestion{
		Id: uuid.New(), DeclarationId: d.Id, TaskId: &task, Kind: models.SarQuestionKindQuestion,
		Status: models.SarQuestionStatusOpen, Paths: []string{string(txs[0].Child("refEmission"))}, Text: "Quel est l'IBAN ?",
	}
	f.Gen.Questions[model.Id] = model

	editFields(t, uc, f, d, map[core.Path]string{"context.general.serviceEmetteur": "x"})

	assert.Equal(t, models.SarQuestionStatusReplaced, f.Gen.Questions[model.Id].Status)
	assert.Len(t, openOn(f, txs[0].Child("refEmission")), 1)
}

// The review replaced the question about the issuers with a finding (case D of
// the demo). What the analyst does with the finding does not settle the names
// the finding left aside: the question about them is asked again, and its
// answer opens the export.
func TestReviewFinding_DoesNotStandForTheFieldsItLeftEmpty(t *testing.T) {
	noIssuer := map[string]string{"montant": "100", "sens": "credit", "emetteurLibre": "", "refEmission": "", "paysOrigine": ""}
	// replacedByFinding asks about the issuers, then puts in its place a finding
	// of the review on the same fields, with these options.
	replacedByFinding := func(t *testing.T, opts func(txs []core.Path) []core.QuestionOption) (*Usecase, *fakes, models.SarDeclaration, []core.Path, models.SarQuestion) {
		t.Helper()
		uc, f, d, txs := generatedWith(t, noIssuer, noIssuer)
		editFields(t, uc, f, d, map[core.Path]string{"context.general.serviceEmetteur": "x"})
		qs := openOn(f, txs[0].Child("emetteurLibre"))
		require.Len(t, qs, 1)
		backend := qs[0]
		backend.Status = models.SarQuestionStatusReplaced
		f.Gen.Questions[backend.Id] = backend
		finding := f.SeedReviewFinding(t, d.Id, pathsOf(backend), models.SarQuestionSeverityMajor, "The data give the reference.")
		task := uuid.New()
		finding.TaskId = &task
		if o := opts(txs); len(o) > 0 {
			raw, err := json.Marshal(o)
			require.NoError(t, err)
			finding.Options = raw
		}
		f.Gen.Questions[finding.Id] = finding
		return uc, f, d, txs, finding
	}
	answerUnknown := func(t *testing.T, uc *Usecase, f *fakes, d models.SarDeclaration, txs []core.Path) {
		t.Helper()
		qs := openOn(f, txs[0].Child("emetteurLibre"))
		require.Len(t, qs, 1, "the names are asked again")
		require.Equal(t, models.SarQuestionKindQuestion, qs[0].Kind)
		chooseFirst(t, uc, f, d, qs[0])
		_, err := uc.Export(f.Ctx, d.Id, f.Repo.Declarations[d.Id].Version)
		require.NoError(t, err)
	}

	t.Run("its option fills the reference, not the name", func(t *testing.T) {
		uc, f, d, txs, finding := replacedByFinding(t, func(txs []core.Path) []core.QuestionOption {
			var fills []core.Fill
			for _, tx := range txs {
				fills = append(fills, core.Fill{Path: tx.Child("refEmission"), Value: "FR4730999100850004281736215"},
					core.Fill{Path: tx.Child("paysOrigine"), Value: "FR"})
			}
			return []core.QuestionOption{{Label: "Fill in the IBAN", Fills: fills}}
		})
		chooseFirst(t, uc, f, d, finding)
		answerUnknown(t, uc, f, d, txs)
	})
	t.Run("it offers nothing and is dismissed", func(t *testing.T) {
		uc, f, d, txs, finding := replacedByFinding(t, func([]core.Path) []core.QuestionOption { return nil })
		require.NoError(t, uc.DismissQuestion(f.Ctx, finding.Id))
		editFields(t, uc, f, d, map[core.Path]string{"context.general.serviceEmetteur": "y"})
		answerUnknown(t, uc, f, d, txs)
	})
}

func pathsOf(q models.SarQuestion) []core.Path {
	out := make([]core.Path, len(q.Paths))
	for i, p := range q.Paths {
		out[i] = core.Path(p)
	}
	return out
}
