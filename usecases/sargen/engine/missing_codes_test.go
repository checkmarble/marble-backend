package engine

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pmRegistrePay = "personnes.pm[pm-1].activiteCoordonnee.paysAutreTypeRegistre"
)

// withForeignRegister seeds a legal entity whose register is foreign (RN6): the
// format then requires the country of the register (paysAutreTypeRegistre, a
// country code, list with an unknown code).
func withForeignRegister(country string) func(d *core.Document) {
	return func(d *core.Document) {
		pm := d.AddItem("personnes.pm", "pm")
		d.Values[pm.Child("activiteCoordonnee").Child("numeroIdentification").Child("type")] = core.Value{Value: "RN6", Origin: core.OriginLLM}
		if country != "" {
			d.Values[core.Path(pmRegistrePay)] = core.Value{Value: country, Origin: core.OriginLLM}
		}
	}
}

func finishJob(t *testing.T, seed func(d *core.Document)) *fakes {
	t.Helper()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, seed)
	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	require.Equal(t, models.SarJobStatusDone, jobOf(t, f).Status)
	return f
}

func questionOn(t *testing.T, f *fakes, path string) (models.SarQuestion, []core.QuestionOption, bool) {
	t.Helper()
	for _, q := range questionsOf(t, f, "") {
		for _, p := range q.Paths {
			if p == path {
				var opts []core.QuestionOption
				require.NoError(t, json.Unmarshal(q.Options, &opts))
				return q, opts, true
			}
		}
	}
	return models.SarQuestion{}, nil, false
}

// An empty required country of a list with an unknown code gets a question whose
// option fills the unknown code (here the country of a foreign register, required
// by a conditional rule).
func TestFinish_EmptyRequiredCountryOffersTheUnknownCode(t *testing.T) {
	f := finishJob(t, withForeignRegister(""))

	q, opts, ok := questionOn(t, f, pmRegistrePay)
	require.True(t, ok, "a question on the empty country")
	assert.Equal(t, models.SarQuestionKindQuestion, q.Kind)
	require.Len(t, opts, 1)
	assert.Equal(t, "Inconnu", opts[0].Label)
	require.Len(t, opts[0].Fills, 1)
	assert.Equal(t, core.Path(pmRegistrePay), opts[0].Fills[0].Path)
	assert.Equal(t, "XX", opts[0].Fills[0].Value)
	assert.Contains(t, q.Text, "missing value")
}

func TestFinish_FilledCountryGetsNoQuestion(t *testing.T) {
	f := finishJob(t, withForeignRegister("FR"))
	_, _, ok := questionOn(t, f, pmRegistrePay)
	assert.False(t, ok)
}

// A field the analyst cleared by hand is left alone, and a field that already has
// an open question is not asked twice.
func TestFinish_ClearedOrAlreadyAskedFieldGetsNoQuestion(t *testing.T) {
	f := finishJob(t, func(d *core.Document) {
		withForeignRegister("")(d)
		d.Values[pmRegistrePay] = core.Value{Value: "", Origin: core.OriginManual}
	})
	_, _, ok := questionOn(t, f, pmRegistrePay)
	assert.False(t, ok, "cleared by hand")

	o, f2 := newTestOrchestrator(t)
	seedDocument(t, f2, withForeignRegister(""))
	require.NoError(t, f2.Repo.CreateSarQuestions(context.Background(), nil, []models.SarQuestion{{
		DeclarationId: f2.DeclId, Kind: models.SarQuestionKindQuestion, Paths: []string{pmRegistrePay},
		Text: "pays ?", Status: models.SarQuestionStatusOpen,
	}}))
	require.NoError(t, o.RunJob(context.Background(), f2.JobId))
	assert.Len(t, questionsOf(t, f2, ""), 1, "no second question on the same path")
}

// A coded field whose list has no unknown code is never asked about.
func TestFinish_ListWithoutUnknownCodeGetsNoQuestion(t *testing.T) {
	f := finishJob(t, func(d *core.Document) {
		tx := d.AddItem("work.transactions", "transactions")
		d.Values[tx.Child("montant")] = core.Value{Value: "10", Origin: core.OriginLLM}
		// devise (required, a list without unknown code) is empty.
	})
	for _, q := range questionsOf(t, f, "") {
		assert.NotContains(t, q.Paths, "work.transactions[transactions-1].devise")
	}
}

// A question that removes an item: the item must be one of the question's paths
// and exist; the keep option (no fill) survives; blocking is stored.
func TestRunJob_RemoveOptionKeptWithItsKeepSiblingAndBlockingSeverity(t *testing.T) {
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
	f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{{
		Paths: []core.Path{tgtPP1}, Text: "Déclarer ?", Blocking: true,
		Options: []core.QuestionOption{{Label: "Déclarer"}, {Label: "Ne pas déclarer", RemoveItem: tgtPP1}},
	}}}})
	require.NoError(t, o.RunJob(context.Background(), f.JobId))

	q, opts, ok := questionOn(t, f, tgtPP1)
	require.True(t, ok)
	assert.Equal(t, models.SarQuestionSeverityBlocking, q.Severity)
	require.Len(t, opts, 2)
	assert.Empty(t, opts[0].RemoveItem)
	assert.Equal(t, core.Path(tgtPP1), opts[1].RemoveItem)
}

// A question whose removing option is refused is dropped as a whole: no blocking
// question is ever left without its options.
func TestRunJob_QuestionWithARefusedRemovalOptionIsDropped(t *testing.T) {
	for name, remove := range map[string]core.Path{"not a path of the question": tgtPP2, "missing item": "personnes.pp[pp-9]"} {
		t.Run(name, func(t *testing.T) {
			o, f := newTestOrchestrator(t)
			seedDocument(t, f, withTwoPersons)
			f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
			f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{{
				Paths: []core.Path{tgtPP1}, Text: "Déclarer ?", Blocking: true,
				Options: []core.QuestionOption{{Label: "Déclarer"}, {Label: "Ne pas déclarer", RemoveItem: remove}},
			}}}})
			require.NoError(t, o.RunJob(context.Background(), f.JobId))

			assert.Empty(t, questionsOf(t, f, ""), "no question at all")
		})
	}
}

type codeEnv struct {
	f    *fakes
	list string
}

func codeFixture(t *testing.T, semantic models.FieldSemanticType, snapshot map[string]any) (*Orchestrator, codeEnv) {
	t.Helper()
	o, f := newTestOrchestrator(t)
	node := f.Format.Spec().NodeAt("personnes.pm[].activiteCoordonnee.paysAutreTypeRegistre")
	require.NotNil(t, node)
	seedDocument(t, f, func(d *core.Document) {
		withForeignRegister("")(d)
		mustSetItemSources(d, "personnes.pm[pm-1]", []core.ObjectRef{{Table: "companies", ObjectID: "c1"}})
	})
	snapshot["object_id"] = "c1"
	f.Repo.selection = []models.SarSelectedObject{agentSelection("companies", "c1", snapshot)}
	fields := map[string]models.Field{"object_id": {Name: "object_id", DataType: models.String}}
	for k := range snapshot {
		if k != "object_id" {
			fields[k] = models.Field{Name: k, DataType: models.String, SemanticType: semantic}
		}
	}
	f.Repo.dataModel = models.DataModel{Tables: map[string]models.Table{"companies": {Name: "companies", Fields: fields}}}
	f.Format.CodeSemantics = map[string][]models.FieldSemanticType{node.CodeList: {models.FieldSemanticTypeCountry, models.FieldSemanticTypeIban}}
	f.Format.CodeFromValueFn = func(raw string) (string, bool) {
		switch raw {
		case "HK", "Hong Kong":
			return "HK", true
		case "FR7630006000011234567890189":
			return "FR", true
		}
		return "", false
	}
	return o, codeEnv{f: f, list: node.CodeList}
}

func TestMissingCode_CandidateInTheDataReplacesTheUnknownOption(t *testing.T) {
	for name, snap := range map[string]map[string]any{
		"country code":  {"country": "HK"},
		"country label": {"country": "Hong Kong"},
	} {
		t.Run(name, func(t *testing.T) {
			o, e := codeFixture(t, models.FieldSemanticTypeCountry, snap)
			require.NoError(t, o.RunJob(context.Background(), e.f.JobId))
			q, opts, ok := questionOn(t, e.f, pmRegistrePay)
			require.True(t, ok)
			require.Len(t, opts, 1, "one option for the candidate, no unknown code")
			assert.Equal(t, "HK", opts[0].Fills[0].Value)
			require.Len(t, opts[0].Fills[0].Sources, 1)
			assert.Equal(t, "companies", opts[0].Fills[0].Sources[0].Object.Table)
			assert.Equal(t, "country", opts[0].Fills[0].Sources[0].Field)
			assert.Contains(t, opts[0].Fills[0].Justification, "companies.country")
			assert.Contains(t, q.Text, "the selection contains")
			assert.Contains(t, q.Text, "companies/c1, field country")
			for _, op := range opts {
				assert.NotEqual(t, "Inconnu", op.Label)
			}
		})
	}
}

func TestMissingCode_ValidIbanGivesItsCountryPrefix(t *testing.T) {
	o, e := codeFixture(t, models.FieldSemanticTypeIban, map[string]any{"iban": "FR7630006000011234567890189"})
	require.NoError(t, o.RunJob(context.Background(), e.f.JobId))
	_, opts, ok := questionOn(t, e.f, pmRegistrePay)
	require.True(t, ok)
	require.Len(t, opts, 1)
	assert.Equal(t, "FR", opts[0].Fills[0].Value)
}

func TestMissingCode_UnmappableValueIsCitedWithoutOption(t *testing.T) {
	o, e := codeFixture(t, models.FieldSemanticTypeCountry, map[string]any{"country": "Atlantis"})
	require.NoError(t, o.RunJob(context.Background(), e.f.JobId))
	var q models.SarQuestion
	for _, c := range questionsOf(t, e.f, "") {
		if len(c.Paths) == 1 && c.Paths[0] == pmRegistrePay {
			q = c
		}
	}
	require.NotEmpty(t, q.Text)
	assert.Empty(t, optionsOf(t, q), "no option, no unknown code")
	assert.Contains(t, q.Text, "Atlantis")
}

func TestMissingCode_NoSemanticTypeKeepsTheUnknownOption(t *testing.T) {
	o, e := codeFixture(t, models.FieldSemanticTypeUnset, map[string]any{"country": "HK"})
	require.NoError(t, o.RunJob(context.Background(), e.f.JobId))
	_, opts, ok := questionOn(t, e.f, pmRegistrePay)
	require.True(t, ok)
	require.Len(t, opts, 1)
	assert.Equal(t, "Inconnu", opts[0].Label)
}

// ownObjectFixture seeds a legal entity whose sources are its own row (companies/c1)
// and the account it points to (accounts/a1, the parent of a belongs-to link held
// by the company row). The account has an IBAN, the company a country.
func ownObjectFixture(t *testing.T, company map[string]any, withLink bool) (*Orchestrator, *fakes) {
	t.Helper()
	o, f := newTestOrchestrator(t)
	node := f.Format.Spec().NodeAt("personnes.pm[].activiteCoordonnee.paysAutreTypeRegistre")
	require.NotNil(t, node)
	seedDocument(t, f, func(d *core.Document) {
		withForeignRegister("")(d)
		mustSetItemSources(d, "personnes.pm[pm-1]", []core.ObjectRef{{Table: "companies", ObjectID: "c1"}, {Table: "accounts", ObjectID: "a1"}})
	})
	company["object_id"] = "c1"
	company["account_id"] = "a1"
	f.Repo.selection = []models.SarSelectedObject{
		agentSelection("companies", "c1", company),
		agentSelection("accounts", "a1", map[string]any{"object_id": "a1", "iban": "FR7630006000011234567890189"}),
	}
	cf := map[string]models.Field{"object_id": {Name: "object_id", DataType: models.String}, "account_id": {Name: "account_id", DataType: models.String}}
	for k := range company {
		if k != "object_id" && k != "account_id" {
			cf[k] = models.Field{Name: k, DataType: models.String, SemanticType: models.FieldSemanticTypeCountry}
		}
	}
	company2 := models.Table{Name: "companies", Fields: cf}
	if withLink {
		company2.LinksToSingle = map[string]models.LinkToSingle{"account": {
			Name: "account", LinkType: models.LinkTypeBelongsTo,
			ParentTableName: "accounts", ParentFieldName: "object_id", ChildTableName: "companies", ChildFieldName: "account_id",
		}}
	}
	f.Repo.dataModel = models.DataModel{Tables: map[string]models.Table{
		"companies": company2,
		"accounts": {Name: "accounts", Fields: map[string]models.Field{
			"object_id": {Name: "object_id", DataType: models.String},
			"iban":      {Name: "iban", DataType: models.String, SemanticType: models.FieldSemanticTypeIban},
		}},
	}}
	f.Format.CodeSemantics = map[string][]models.FieldSemanticType{node.CodeList: {models.FieldSemanticTypeCountry, models.FieldSemanticTypeIban}}
	f.Format.CodeFromValueFn = func(raw string) (string, bool) {
		switch raw {
		case "HK":
			return "HK", true
		case "NZ":
			return "NZ", true
		case "FR7630006000011234567890189":
			return "FR", true
		}
		return "", false
	}
	return o, f
}

// A source reached through a link (the account of the item's own row) is not
// searched: only the own row's country is offered.
func TestMissingCode_LinkedParentObjectIsNotSearched(t *testing.T) {
	o, f := ownObjectFixture(t, map[string]any{"country": "HK"}, true)
	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	q, opts, ok := questionOn(t, f, pmRegistrePay)
	require.True(t, ok)
	require.Len(t, opts, 1)
	assert.Equal(t, "HK", opts[0].Fills[0].Value)
	assert.NotContains(t, q.Text, "accounts/a1")
}

// Several columns of the own row are all candidates.
func TestMissingCode_OwnRowKeepsItsCountryAndNationality(t *testing.T) {
	o, f := ownObjectFixture(t, map[string]any{"country": "HK", "nationality": "NZ"}, true)
	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	_, opts, ok := questionOn(t, f, pmRegistrePay)
	require.True(t, ok)
	var got []string
	for _, op := range opts {
		got = append(got, op.Fills[0].Value)
	}
	assert.ElementsMatch(t, []string{"HK", "NZ"}, got)
}

// Nothing in the own row: the unknown code, not the linked account's IBAN.
func TestMissingCode_OnlyLinkedObjectHasAValueKeepsTheUnknownOption(t *testing.T) {
	o, f := ownObjectFixture(t, map[string]any{}, true)
	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	_, opts, ok := questionOn(t, f, pmRegistrePay)
	require.True(t, ok)
	require.Len(t, opts, 1)
	assert.Equal(t, "Inconnu", opts[0].Label)
}

// The own object does not depend on the order of the sources: the source that is
// not the parent of another source of the item.
func TestMissingCode_OwnObjectDoesNotDependOnSourceOrder(t *testing.T) {
	for name, order := range map[string][]core.ObjectRef{
		"company first": {{Table: "companies", ObjectID: "c1"}, {Table: "accounts", ObjectID: "a1"}},
		"account first": {{Table: "accounts", ObjectID: "a1"}, {Table: "companies", ObjectID: "c1"}},
	} {
		t.Run(name, func(t *testing.T) {
			o, f := ownObjectFixture(t, map[string]any{"country": "HK"}, true)
			seedDocument(t, f, func(d *core.Document) {
				withForeignRegister("")(d)
				mustSetItemSources(d, "personnes.pm[pm-1]", order)
			})
			require.NoError(t, o.RunJob(context.Background(), f.JobId))
			_, opts, ok := questionOn(t, f, pmRegistrePay)
			require.True(t, ok)
			require.Len(t, opts, 1)
			assert.Equal(t, "HK", opts[0].Fills[0].Value)
		})
	}
}

// Several sources that are not parents of one another, or a cycle: no own
// object, no candidate.
func TestOwnObjects_AmbiguousGivesNone(t *testing.T) {
	sc := newScope([]models.SarSelectedObject{
		agentSelection("a", "1", map[string]any{"object_id": "1"}),
		agentSelection("b", "2", map[string]any{"object_id": "2"}),
	})
	got := ownObjects(sc, models.DataModel{}, []core.ObjectRef{{Table: "a", ObjectID: "1"}, {Table: "b", ObjectID: "2"}})
	assert.Empty(t, got)
	one := []core.ObjectRef{{Table: "a", ObjectID: "1"}}
	assert.Equal(t, one, ownObjects(sc, models.DataModel{}, one))
}
