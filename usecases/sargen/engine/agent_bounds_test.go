package engine

// Bounds and output guarantees of the agent loop and of the orchestrator:
// token budget, limit question, essential steps that produce nothing, review
// findings and their options, the grace turn.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// A normal object goes whole to the model; only a result past the high
// bound (maxToolResultChars) is cut, with a mark that says why.
func TestToolResultSentToTheModelIsBounded(t *testing.T) {
	huge := map[string]any{"object_id": "p1", "last_name": "Dupont"}
	for i := range 150 {
		huge[fmt.Sprintf("comment_%03d", i)] = strings.Repeat("x", 1999)
	}
	for _, c := range []struct {
		name string
		snap map[string]any
		cut  bool
	}{
		{"normal object", map[string]any{"object_id": "p1", "last_name": "Dupont", "birth_date": "1980-04-01"}, false},
		{"huge object", huge, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tc := agentToolContext(t, agentSelection("persons", "p1", c.snap))
			llm := newScriptedLLM(ToolCallStep("read_object", agReadP1Args), FinalStep(agFinal(agNomFillValid)))
			_, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, tc, agentSpec("fill", agentPersonPath))
			require.NoError(t, err)
			result := llm.Requests[1].History[1].Text
			t.Logf("result sent to the model: %d chars", len([]rune(result)))
			assert.Equal(t, c.cut, strings.HasSuffix(result, toolResultCutMark))
			assert.LessOrEqual(t, len([]rune(result)), maxToolResultChars+len([]rune(toolResultCutMark)))
		})
	}
}

// The input tokens of a task are bounded: once the sum reported by the
// provider reaches MaxInputTokens, one grace turn is given, then the run ends
// on the limit question instead of resending the conversation again.
func TestInputTokenBudgetEndsTheRun(t *testing.T) {
	read := func() ScriptedStep {
		s := ToolCallStep("read_object", agReadP1Args)
		s.Step.Usage = AgentUsage{InputTokens: 400_000}
		return s
	}
	llm := newScriptedLLM(read(), read(), read(), read(), read(), read())
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxInputTokens: 1_000_000}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err, "a token budget reached is a quality limit, not a technical error")
	t.Logf("calls=%d questions=%v", llm.Calls(), out.Questions)
	assert.Equal(t, 4, llm.Calls(), "3 turns reach 1 200 000 tokens, then one grace turn")
	require.NotEmpty(t, out.Questions)
	assert.Contains(t, out.Questions[len(out.Questions)-1].Text, "maximum number of input tokens reached")
}

// The defaults are high: a light task gets 1 500 000 input tokens, a heavy
// one 3 000 000.
func TestInputTokenBudgetDefaults(t *testing.T) {
	assert.EqualValues(t, 1_500_000, AgentLimits{}.forTier(core.TierLight).MaxInputTokens)
	assert.EqualValues(t, 3_000_000, AgentLimits{}.forTier(core.TierHeavy).MaxInputTokens)
}

// End to end: a run that ends on a limit stores the "did not complete"
// question even when the model already asked 20 questions.
func TestLimitQuestionSurvivesTheQuestionCap(t *testing.T) {
	qs := make([]string, 20)
	for i := range qs {
		qs[i] = fmt.Sprintf(`{"paths":[],"text":"question %d","options":[]}`, i)
	}
	first := `{"fills":[` + agNomFillBad + `],"questions":[` + strings.Join(qs, ",") + `]}`
	llm := newScriptedLLM(FinalStep(first), ToolCallStep("read_object", agReadP1Args))
	o, f := e2eOrchestrator(t, llm)
	o.runner = NewAgentRunner(llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1})

	require.NoError(t, o.RunJob(context.Background(), f.JobId))
	stored := questionsOf(t, f, models.SarQuestionStatusOpen)
	limit := 0
	for _, q := range stored {
		if strings.Contains(q.Text, "did not complete") {
			limit++
		}
	}
	t.Logf("stored questions: %d, limit questions: %d", len(stored), limit)
	assert.Equal(t, 1, limit, "the analyst is told the step did not complete")
}

// End to end: an essential task (FailJobOnLimit) whose model answers an
// empty JSON fails the job like a task that hit a limit with no output.
func TestEmptyAnswerOfAnEssentialTaskFailsTheJob(t *testing.T) {
	for _, final := range []string{`{}`, `{"fills":[],"questions":[]}`} {
		t.Run(final, func(t *testing.T) {
			llm := newScriptedLLM(FinalStep(final))
			o, f := e2eOrchestrator(t, llm)
			spec := f.Format.Waves[0][0]
			spec.FailJobOnLimit = true
			f.Format.Waves = [][]core.TaskSpec{{spec}}

			err := o.RunJob(context.Background(), f.JobId)
			t.Logf("RunJob err=%v job status=%s questions=%d", err, jobOf(t, f).Status, len(questionsOf(t, f, "")))
			assert.True(t, errors.Is(err, ErrTaskLimitReached), "marked as an essential step that did not complete, got %v", err)
			j := jobOf(t, f)
			assert.Equal(t, models.SarJobStatusFailed, j.Status)
			assert.Equal(t, emptyAnswerMessage, j.Error)
		})
	}
}

// An essential task that only asks a question is not failed: the model
// said what it could not establish. A structured output whose members are all
// empty (an empty placement) counts as nothing.
func TestEssentialTaskEmptinessRules(t *testing.T) {
	spec := agentSpec("fill", agentPersonPath)
	spec.FailJobOnLimit = true
	llm := newScriptedLLM(FinalStep(`{"fills":[],"questions":[{"paths":[],"text":"Which person is the client?","options":[]}]}`))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), spec)
	require.NoError(t, err)
	assert.Len(t, out.Questions, 1)

	for raw, empty := range map[string]bool{
		``: true, `null`: true, `{}`: true,
		`{"persons":[],"financial_refs":[],"transactions":[]}`: true,
		`{"persons":[{}],"note":""}`:                           true,
		`{"persons":[{"kind":"pp"}]}`:                          false,
		`{"done":false}`:                                       false,
	} {
		assert.Equal(t, empty, emptyJSON(json.RawMessage(raw)), raw)
		assert.Equal(t, !empty, hasUsableOutput(core.TaskOutput{Structured: json.RawMessage(raw)}), raw)
	}
}

// End to end: an open question on a whole person does not swallow a major
// review finding on one of its fields.
func TestMajorFindingNotDroppedByAQuestionOnTheWholeItem(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	reviewJob(t, f)
	require.NoError(t, f.Repo.CreateSarQuestions(ctx, nil, []models.SarQuestion{{
		Id: uuid.New(), DeclarationId: f.DeclId, Kind: models.SarQuestionKindQuestion,
		Paths: []string{tgtPP1}, Text: "Is this the right person?", Status: models.SarQuestionStatusOpen,
	}}))
	f.Runner.On(core.TaskKindReview, tgtPP1, Step{Out: core.TaskOutput{Findings: []core.ReviewFinding{
		{Paths: []core.Path{pathNomPP1}, Severity: models.SarQuestionSeverityMajor, Message: "the birth name contradicts the ID document"},
	}}})
	require.NoError(t, o.RunJob(ctx, f.JobId))

	var findings []string
	for _, q := range questionsOf(t, f, models.SarQuestionStatusOpen) {
		if q.Kind == models.SarQuestionKindReviewFinding {
			findings = append(findings, q.Text)
		}
	}
	assert.Equal(t, []string{"the birth name contradicts the ID document"}, findings)
}

// End to end: the orchestrator checks the options of a review finding again,
// like those of a question. An option outside the finding's fields, over an
// analyst value or citing an object outside the allowed sources is dropped and
// reported; the finding and its valid option are kept.
func TestFindingOptionsCheckedByTheOrchestrator(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, func(d *core.Document) {
		withTwoPersons(d)
		d.Values[core.Path(pathImplPP1)] = core.Value{Value: implicationValue, Origin: core.OriginManual}
	})
	reviewJob(t, f)
	foreign := Fill(pathNomPP1, "MARTIN")
	foreign.Sources = []core.SourceRef{{Object: core.ObjectRef{Table: "persons", ObjectID: "p9"}, Field: "last_name", RawValue: "MARTIN"}}
	f.Runner.On(core.TaskKindReview, tgtPP1, Step{Out: core.TaskOutput{Findings: []core.ReviewFinding{{
		Paths:    []core.Path{pathNomPP1, pathImplPP1},
		Severity: models.SarQuestionSeverityMajor, Message: "the birth name contradicts the ID document",
		Options: []core.QuestionOption{
			{Label: "Dupont", Fills: []core.Fill{Fill(pathNomPP1, "DUPONT")}},
			{Label: "Martin", Fills: []core.Fill{foreign}},
			{Label: "Other person", Fills: []core.Fill{Fill(pathNomPP2, "DURAND")}},
			{Label: "Not involved", Fills: []core.Fill{Fill(pathImplPP1, "Personne impliquée")}},
		},
	}}}})
	require.NoError(t, o.RunJob(ctx, f.JobId))

	open := questionsOf(t, f, models.SarQuestionStatusOpen)
	require.Len(t, open, 1, "the finding is kept")
	opts := optionsOf(t, open[0])
	require.Len(t, opts, 1)
	assert.Equal(t, "Dupont", opts[0].Label)
	assert.Equal(t, core.OriginLLM, opts[0].Fills[0].Origin, "the model never picks the origin")

	var res taskResult
	require.NoError(t, json.Unmarshal(f.Repo.Task(t, core.TaskKindReview, tgtPP1).Output, &res))
	var codes []string
	for _, r := range res.Rejected {
		codes = append(codes, string(r.Path)+"|"+r.Code)
	}
	assert.ElementsMatch(t, []string{
		pathNomPP1 + "|" + core.CodeSourceOutOfScope,
		pathNomPP2 + "|" + core.CodeOutOfScope,
		pathImplPP1 + "|" + core.CodeOriginNotAllowed,
	}, codes)
}

// The grace-turn answer of a fill task: a value still invalid is not
// dropped silently, it becomes an "unverifiable value" question.
func TestInvalidOptionalFillOnTheGraceTurnBecomesAQuestion(t *testing.T) {
	tc := agentToolContext(t)
	optional := optionalCopiedTextLeaf(t, tc)
	bad := `{"path":"` + string(optional) + `","value":"Durand","source":{"field":"last_name","raw_value":"Durand"}}`
	llm := newScriptedLLM(ToolCallStep("read_object", agReadP1Args), FinalStep(agFinal(agNomFillValid, bad)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1}, tc, agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	asked := false
	for _, q := range out.Questions {
		for _, p := range q.Paths {
			asked = asked || p == optional
		}
	}
	t.Logf("optional path %s, calls=%d fills=%d questions=%d", optional, llm.Calls(), len(out.Fills), len(out.Questions))
	assert.True(t, asked, "the invalid value of %s gets a question", optional)
}

// The grace-turn answer of a review task: its valid findings are kept when
// another finding of the same answer is invalid.
func TestValidFindingsOfTheGraceTurnAreKept(t *testing.T) {
	final := `{"findings":[` +
		`{"paths":["` + agNomPath + `"],"severity":"major","message":"the birth name contradicts the ID document"},` +
		`{"paths":[],"severity":"critical","message":"bad severity"}]}`
	llm := newScriptedLLM(ToolCallStep("read_object", agReadP1Args), FinalStep(final))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1}, agentToolContext(t), agentSpec(core.TaskKindReview, agentPersonPath))
	require.NoError(t, err)
	t.Logf("calls=%d findings=%d", llm.Calls(), len(out.Findings))
	require.Len(t, out.Findings, 1)
	assert.Equal(t, "the birth name contradicts the ID document", out.Findings[0].Message)
}

// optionalCopiedTextLeaf returns an optional free-text copied leaf of person
// pp-1 (no code list), so that the limit question does not list it anyway.
func optionalCopiedTextLeaf(t *testing.T, tc core.ToolContext) core.Path {
	t.Helper()
	spec := tc.Format.Spec()
	for _, leaf := range spec.Leaves(agentPersonPath, tc.Doc) {
		n := spec.NodeAt(leaf.Template())
		if n != nil && n.Kind == core.NodeField && n.Min == 0 && n.Type == core.TypeString && n.CodeList == "" &&
			!n.ExportID && n.EffectiveNature() == core.NatureCopied && leaf != agNomPath {
			return leaf
		}
	}
	t.Fatal("no optional copied text field under the person")
	return ""
}
