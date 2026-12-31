package engine

import (
	"github.com/checkmarble/marble-backend/models"
	"strings"
	"testing"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelationError_CopiedBoolean(t *testing.T) {
	n := &core.Node{Type: core.TypeBoolean}
	cases := []struct {
		name, value, raw, just string
		ok                     bool
	}{
		{"oui to true", "true", "OUI", "", true},
		{"non to false", "false", "non", "", true},
		{"1 to true", "true", "1", "", true},
		{"0 to false", "false", "0", "", true},
		{"yes to false is wrong", "false", "Yes", "", false},
		{"false to true is wrong", "true", "false", "peu importe", false},
		{"non-literal needs justification", "true", "client à risque", "", false},
		{"non-literal with justification", "true", "client à risque", "le texte dit risque", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg, _ := relationError(n, nil, c.value, c.raw, c.just, core.ConfidenceLow, false)
			if c.ok {
				require.Empty(t, msg)
			} else {
				require.NotEmpty(t, msg)
			}
		})
	}
}

func TestRelationError_NumbersFromNonNumericRaw(t *testing.T) {
	for _, typ := range []core.FieldType{core.TypeInteger, core.TypeDecimal} {
		n := &core.Node{Type: typ}
		cases := []struct {
			name, value, raw string
			ok               bool
		}{
			{"token of an address", "12", "12 rue du Test", true},
			{"token inside text", "75", "Paris 75009", false},
			{"token among several", "9", "12 rue du Test, 9 bis", true},
			{"thousands space", "1000", "1 000", true},
			{"thousands nbsp", "1000", "1 000", true},
			{"thousands narrow nbsp decimal", "1000.5", "1 000,50", true},
			{"plain equal", "10.5", "10,50", true},
			{"other number", "13", "12 rue du Test", false},
			{"no number", "12", "rue du Test", false},
		}
		for _, c := range cases {
			t.Run(string(typ)+"/"+c.name, func(t *testing.T) {
				msg, _ := relationError(n, nil, c.value, c.raw, "", core.ConfidenceNone, false)
				if c.ok {
					require.Empty(t, msg)
				} else {
					require.NotEmpty(t, msg)
				}
			})
		}
	}
}

func TestParisDay_NaiveTimestampIsParisTime(t *testing.T) {
	// 23:30 without zone is 23:30 in Paris, not 23:30 UTC (which would be the
	// next Paris day).
	d, ok := parisDay("2026-03-01T23:30:00")
	require.True(t, ok)
	require.Equal(t, "2026-03-01", d)
	d, ok = parisDay("2026-03-01 23:30:00")
	require.True(t, ok)
	require.Equal(t, "2026-03-01", d)
	// With a zone: converted.
	d, ok = parisDay("2026-03-01T23:30:00Z")
	require.True(t, ok)
	require.Equal(t, "2026-03-02", d)
	day, ok := calendarDay("2026-03-01T23:30:00")
	require.True(t, ok)
	require.Equal(t, "2026-03-01", day)
}

func TestRelationError_CodeOrText(t *testing.T) {
	n := &core.Node{Type: core.TypeCode, CodeList: "pays", CodeOrText: true, MaxLength: 40}
	codes := []core.Code{{Value: "FR", Label: "France"}, {Value: "DE", Label: "Allemagne"}}
	cases := []struct {
		name, value, raw string
		wantMsg          string // substring of the correction, "" when accepted
	}{
		{"listed code proved by its label", "FR", "France", ""},
		{"label instead of the code", "France", "France", "write the code FR"},
		{"label folded", "allemagne", "Allemagne", "write the code DE"},
		{"code in another case", "fr", "France", "write the code FR"},
		{"free text derived from the raw value", "Pérou", "Pérou", ""},
		{"free text token of the raw value", "Pérou", "Lima, Pérou", ""},
		{"free text not derived", "Chili", "Pérou", "does not match"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg, _ := relationError(n, codes, c.value, c.raw, "", core.ConfidenceNone, false)
			if c.wantMsg == "" {
				require.Empty(t, msg)
				return
			}
			require.Contains(t, msg, c.wantMsg)
		})
	}
}

// agentBirthCountryContext: the default person context, with persons/p1 holding
// a birth_country (the source of paysNaissance).
func agentBirthCountryContext(t *testing.T, country string) core.ToolContext {
	t.Helper()
	return agentToolContext(t,
		agentSelection("persons", "p1", map[string]any{"object_id": "p1", "last_name": "Dupont", "birth_date": "1980-04-01", "birth_country": country}),
	)
}

// agentTransactionContext: one work transaction (item source transactions/t1)
// whose source amount is amount, in EUR.
func agentTransactionContext(t *testing.T, amount any) (core.ToolContext, core.Path) {
	t.Helper()
	tc := agentToolContext(t, agentSelection("transactions", "t1", map[string]any{"object_id": "t1", "amount": amount, "currency": "EUR"}))
	tx := tc.Doc.AddItem("work.transactions", "transactions", core.ObjectRef{Table: "transactions", ObjectID: "t1"})
	return tc, tx
}

const (
	agPaysNaissancePath = "personnes.pp[pp-1].etatCivil.paysNaissance"
	agPolitiqueePath    = "personnes.pp[pp-1].ppe.politiquementExpose"
	agConnexionPath     = "personnes.pp[pp-1].donneesConnexion"
)

// A code whose value matches neither the raw value nor its label, justified but
// without confidence, is sent back: confidence is required for a judgment-like
// correspondence.
func TestAgent_CopiedCodeMismatchWithoutConfidenceIsCorrected(t *testing.T) {
	const noConfidence = `{"path":"` + agPaysNaissancePath + `","value":"FR","source":{"field":"birth_country","raw_value":"Russie"},"justification":"pays cité par le dossier"}`
	const withConfidence = `{"path":"` + agPaysNaissancePath + `","value":"FR","source":{"field":"birth_country","raw_value":"Russie"},"justification":"pays cité par le dossier","confidence":"medium"}`
	llm := newScriptedLLM(FinalStep(agFinal(noConfidence)), FinalStep(agFinal(withConfidence)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentBirthCountryContext(t, "Russie"), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	require.Equal(t, 2, llm.Calls(), "the answer without confidence is sent back once")
	agLastIsCorrection(t, llm.Requests[1])
	require.Len(t, out.Fills, 1)
	assert.Equal(t, core.ConfidenceLow, out.Fills[0].Confidence, "the engine forces low on an exported judgment-like copy")
}

// A literal match is accepted without justification nor confidence (guard: it
// already holds today).
func TestAgent_CopiedCodeLiteralMatchAccepted(t *testing.T) {
	const literal = `{"path":"` + agPaysNaissancePath + `","value":"RU","source":{"field":"birth_country","raw_value":"RU"}}`
	llm := newScriptedLLM(FinalStep(agFinal(literal)), FinalStep(agFinal(literal)), FinalStep(agFinal(literal)), FinalStep(agFinal(literal)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentBirthCountryContext(t, "RU"), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 1, llm.Calls(), "a literal match is not sent back")
	require.Len(t, out.Fills, 1)
	assert.Equal(t, "RU", out.Fills[0].Value)
}

// A label match (code RU, label « Russie » in liste_ref_pays.csv) is a mechanical
// conversion: accepted without justification nor confidence.
func TestAgent_CopiedCodeLabelMatchAccepted(t *testing.T) {
	const byLabel = `{"path":"` + agPaysNaissancePath + `","value":"RU","source":{"field":"birth_country","raw_value":"Russie"}}`
	llm := newScriptedLLM(FinalStep(agFinal(byLabel)), FinalStep(agFinal(byLabel)), FinalStep(agFinal(byLabel)), FinalStep(agFinal(byLabel)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentBirthCountryContext(t, "Russie"), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 1, llm.Calls(), "a label match is not sent back")
	require.Len(t, out.Fills, 1)
	assert.Equal(t, "RU", out.Fills[0].Value)
}

// A code that mismatches its source, with justification and confidence, is
// accepted, and the engine forces the confidence to low whatever the model said.
func TestAgent_CopiedCodeMismatchWithConfidenceAcceptedForcedLow(t *testing.T) {
	const fill = `{"path":"` + agPaysNaissancePath + `","value":"FR","source":{"field":"birth_country","raw_value":"Russie"},"justification":"pays cité par le dossier","confidence":"high"}`
	llm := newScriptedLLM(FinalStep(agFinal(fill)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentBirthCountryContext(t, "Russie"), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 1, llm.Calls())
	require.Len(t, out.Fills, 1)
	assert.Equal(t, core.ConfidenceLow, out.Fills[0].Confidence)
	assert.Equal(t, "pays cité par le dossier", out.Fills[0].Justification)
}

// A copied boolean whose source is not a boolean literal: justification alone is
// not enough (sent back); with a confidence it is accepted and forced to low.
func TestAgent_CopiedBooleanNeedsConfidenceAndIsForcedLow(t *testing.T) {
	const noConfidence = `{"path":"` + agConnexionPath + `","value":"true","source":{"field":"last_name","raw_value":"Dupont"},"justification":"déduit du nom"}`
	const withConfidence = `{"path":"` + agConnexionPath + `","value":"true","source":{"field":"last_name","raw_value":"Dupont"},"justification":"déduit du nom","confidence":"high"}`
	llm := newScriptedLLM(FinalStep(agFinal(noConfidence)), FinalStep(agFinal(withConfidence)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	require.Equal(t, 2, llm.Calls(), "the boolean without confidence is sent back once")
	agLastIsCorrection(t, llm.Requests[1])
	require.Len(t, out.Fills, 1)
	assert.Equal(t, core.ConfidenceLow, out.Fills[0].Confidence)
}

// raw 123456 (cents) -> 1234.56 (euros) with a justification is accepted, with
// the confidence forced to low.
func TestAgent_DecimalCentsConvertedWithJustificationAcceptedForcedLow(t *testing.T) {
	tc, tx := agentTransactionContext(t, 123456)
	fill := `{"path":"` + string(tx) + `.montant","value":"1234.56","source":{"field":"amount","raw_value":"123456"},"justification":"montant en centimes, divisé par 100","confidence":"high"}`
	llm := newScriptedLLM(FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, tc, agentSpec("fill_transaction", tx))
	require.NoError(t, err)
	assert.Equal(t, 1, llm.Calls(), "a cents conversion with justification is not sent back")
	require.Len(t, out.Fills, 1)
	assert.Equal(t, "1234.56", out.Fills[0].Value)
	assert.Equal(t, core.ConfidenceLow, out.Fills[0].Confidence)
}

// The same conversion without justification stays refused (the rule is the
// justification plus the forced low confidence).
func TestAgent_DecimalCentsWithoutJustificationRefused(t *testing.T) {
	tc, tx := agentTransactionContext(t, 123456)
	fill := `{"path":"` + string(tx) + `.montant","value":"1234.56","source":{"field":"amount","raw_value":"123456"}}`
	llm := newScriptedLLM(FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, tc, agentSpec("fill_transaction", tx))
	require.NoError(t, err)
	assert.Empty(t, out.Fills)
	assert.NotEmpty(t, out.Questions)
}

// 12345.6 for raw 123456 is not the cents conversion (x100 is 1234560): refused
// even with a justification.
func TestAgent_DecimalWrongScaleRefusedEvenWithJustification(t *testing.T) {
	tc, tx := agentTransactionContext(t, 123456)
	fill := `{"path":"` + string(tx) + `.montant","value":"12345.6","source":{"field":"amount","raw_value":"123456"},"justification":"montant en centimes, divisé par 100","confidence":"low"}`
	llm := newScriptedLLM(FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, tc, agentSpec("fill_transaction", tx))
	require.NoError(t, err)
	assert.Empty(t, out.Fills, "the wrong scale is never applied")
	assert.NotEmpty(t, out.Questions)
}

// Cents are integers: a fractional raw value (1234.5) is not a count of cents,
// whatever the justification.
func TestAgent_DecimalCentsRawMustBeInteger(t *testing.T) {
	tc, tx := agentTransactionContext(t, 1234.5)
	fill := `{"path":"` + string(tx) + `.montant","value":"12.345","source":{"field":"amount","raw_value":"1234.5"},"justification":"montant en centimes, divisé par 100","confidence":"low"}`
	llm := newScriptedLLM(FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)), FinalStep(agFinal(fill)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, tc, agentSpec("fill_transaction", tx))
	require.NoError(t, err)
	assert.Empty(t, out.Fills, "a fractional raw value is never a cents amount")
	assert.NotEmpty(t, out.Questions)
}

func TestProves_TruncatedRawValueOfALongText(t *testing.T) {
	long := strings.Repeat("é", maxStringChars) + " fin du texte"
	o := models.SarSelectedObject{Snapshot: map[string]any{"memo": long, "short": "abc"}}
	// What read_object shows for the field.
	shown := boundedSnapshot(o)["memo"].(string)
	require.True(t, strings.HasSuffix(shown, truncationMark))
	assert.True(t, proves(o, "memo", shown), "the truncated text read by the model proves the field")
	assert.True(t, proves(o, "memo", long))
	// Not a prefix of the real value.
	assert.False(t, proves(o, "memo", strings.Repeat("a", maxStringChars)+truncationMark))
	// A real prefix, but not the cut the tool emits (maxStringChars runes).
	longer := strings.Repeat("é", maxStringChars) + strings.Repeat("x", 500)
	o2 := models.SarSelectedObject{Snapshot: map[string]any{"memo": longer}}
	assert.False(t, proves(o2, "memo", "é… [truncated]"))
	assert.False(t, proves(o2, "memo", strings.Repeat("é", maxStringChars-1)+truncationMark))
	assert.True(t, proves(o2, "memo", strings.Repeat("é", maxStringChars)+truncationMark), "the exact cut of the tool")
	// A field that is not longer than the bound is not "truncated".
	assert.False(t, proves(o, "short", "ab"+truncationMark))
}

// A model that copies a text may alter its edges, its case or its accents: the
// exact text of the source object is written, instead of sending the answer back.
func TestCheckFills_MiscopiedTextTakesTheSourceText(t *testing.T) {
	const (
		tel   = "personnes.pp[pp-1].coordonnees.tel[+a]"
		job   = "personnes.pp[pp-1].activite.profession"
		road  = "personnes.pp[pp-1].coordonnees.adresse.nomVoie"
		phone = "+33 6 52 18 74 39"
	)
	for _, tc := range []struct {
		name, path, stored, cited, value string
		want                             string // empty: refused
	}{
		{"trailing space", job, "chauffeur VTC (indépendant)", "chauffeur VTC (indépendant) ", "chauffeur VTC (indépendant) ", "chauffeur VTC (indépendant)"},
		{"leading space", tel, phone, " " + phone, " " + phone, phone},
		{"lost plus sign", tel, phone, "33 6 52 18 74 39", "33 6 52 18 74 39", phone},
		{"added apostrophe", tel, phone, "'" + phone, "'" + phone, phone},
		{"case and accent", job, "Étudiante", "etudiante", "etudiante", "Étudiante"},
		{"part of a miscopied text", road, "23 rue Antonin Perrin", "23 rue Antonin Perrin ", "Antonin Perrin", "Antonin Perrin"},
		{"space around a part", road, "23 rue Antonin Perrin", "23 rue Antonin Perrin", "Antonin Perrin ", "Antonin Perrin"},
		{"another digit", tel, phone, "+33 6 52 18 74 38", "+33 6 52 18 74 38", ""},
		{"missing word", job, "chauffeur VTC", "chauffeur", "chauffeur", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := agentToolContext(t, agentSelection("persons", "p1", map[string]any{"object_id": "p1", "f": tc.stored}))
			c := newChecker(ctx, agentSpec("fill", agentPersonPath), uuid.New(), []core.Path{agentPersonPath})

			res := c.checkFills([]byte(agFinal(agFill(tc.path, tc.value, agSrc("f", tc.cited)))))

			if tc.want == "" {
				assert.Empty(t, res.Fills)
				assert.Len(t, res.Corrections, 1)
				return
			}
			require.Empty(t, res.Corrections)
			require.Len(t, res.Fills, 1)
			assert.Equal(t, tc.want, res.Fills[0].Value)
			assert.Equal(t, tc.stored, res.Fills[0].Sources[0].RawValue)
		})
	}
}

// The options of a question and of a review finding take the same path.
func TestOptionFills_MiscopiedTextTakesTheSourceText(t *testing.T) {
	const tel = "personnes.pp[pp-1].coordonnees.tel[+a]"
	ctx := agentToolContext(t, agentSelection("persons", "p1", map[string]any{"object_id": "p1", "f": "+33 6 52 18 74 39"}))
	c := newChecker(ctx, agentSpec("fill", agentPersonPath), uuid.New(), []core.Path{agentPersonPath})

	fills, note := c.optionFills([]wireFill{{
		Path: tel, Value: "'+33 6 52 18 74 39", Source: &wireSource{Field: "f", RawValue: "'+33 6 52 18 74 39"},
	}}, []core.Path{tel}, ctx.Doc)

	require.Empty(t, note)
	require.Len(t, fills, 1)
	assert.Equal(t, "+33 6 52 18 74 39", fills[0].Value)
}
