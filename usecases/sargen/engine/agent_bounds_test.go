package engine

// Bounds and output guarantees of the agent loop and of the orchestrator:
// token budget, limit question, essential steps that produce nothing, review
// findings and their options, the grace turn.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	assert.Contains(t, out.Questions[len(out.Questions)-1].Text, "volume maximum de données lues atteint")
}

// The defaults are high: a light task gets 1 500 000 input tokens, a heavy
// one 3 000 000.
func TestInputTokenBudgetDefaults(t *testing.T) {
	assert.EqualValues(t, 1_500_000, AgentLimits{}.forTier(models.AiModelTierLight).MaxInputTokens)
	assert.EqualValues(t, 3_000_000, AgentLimits{}.forTier(models.AiModelTierHeavy).MaxInputTokens)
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

func TestAgent_BudgetExhaustedAnswersPendingCallsAndGrantsOneFinalTurn(t *testing.T) {
	// MaxToolCalls 1: the second call of a step is refused, answered with the
	// budget message, and the next turn (the only extra one) rends the final.
	step := ScriptedStep{Step: AgentStep{ToolCalls: []ToolCall{
		{ID: "a", Name: "read_object", Args: []byte(agReadP1Args)},
		{ID: "b", Name: "read_object", Args: []byte(agReadP1Args)},
	}}}
	llm := newScriptedLLM(step, FinalStep(agFinal(agNomFillValid)))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxToolCalls: 1}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)

	require.Equal(t, 2, llm.Calls())
	hist := llm.Requests[1].History
	require.Len(t, hist, 3)
	assert.NotContains(t, hist[1].Text, "budget exhausted")
	assert.Equal(t, `{"error":"budget exhausted: give your final answer"}`, hist[2].Text)
	require.Len(t, out.Fills, 1, "the final of the extra turn is accepted")
	assert.Equal(t, "Dupont", out.Fills[0].Value)
}

func TestAgent_TurnBudgetExhaustedAllowsExactlyOneMoreTurn(t *testing.T) {
	llm := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		FinalStep(agFinal(agNomFillValid)),
	)
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 2, llm.Calls())
	assert.Equal(t, "budget exhausted: give your final answer", agLastIsCorrection(t, llm.Requests[1]))
	require.Len(t, out.Fills, 1)

	// Still no final in the extra turn: the limit path, no third turn.
	llm = newScriptedLLM(ToolCallStep("read_object", agReadP1Args), ToolCallStep("read_object", agReadP1Args))
	out, err = agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 2, llm.Calls())
	require.NotEmpty(t, out.Questions)
}

func TestAgent_EmptyAnswersCorrectedThenQualityLimit(t *testing.T) {
	llm := newScriptedLLM(ScriptedStep{}, ScriptedStep{})
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err, "a blocked or empty answer is not a technical error")
	assert.Equal(t, 2, llm.Calls())
	assert.Contains(t, agLastIsCorrection(t, llm.Requests[1]), "empty answer")
	require.NotEmpty(t, out.Questions)
	assert.Empty(t, out.Fills)
}

func TestAgent_TruncatedAnswerEndsOnQualityLimitWithoutCorrection(t *testing.T) {
	step := FinalStep(`{"fills":[{"path":"` + agNomPath + `","value":"Dup`)
	step.Step.Truncated = true
	llm := newScriptedLLM(step, FinalStep(`{"fills":[],"questions":[]}`))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err, "a cut answer is a quality limit, not a technical error")
	assert.Equal(t, 1, llm.Calls(), "the cut answer is not sent back for correction")
	require.NotEmpty(t, out.Questions)
	assert.Empty(t, out.Fills)
	assert.Contains(t, string(out.Trace), "answer cut by the model's output limit")
}

func TestAgentLimits_HeavyTierHasLargerBudgets(t *testing.T) {
	l := AgentLimits{}.forTier(models.AiModelTierLight)
	assert.Equal(t, 15, l.MaxTurns)
	assert.Equal(t, 30, l.MaxToolCalls)
	h := AgentLimits{}.forTier(models.AiModelTierHeavy)
	assert.Equal(t, 20, h.MaxTurns)
	assert.Equal(t, 40, h.MaxToolCalls)
	assert.Equal(t, 6*60*1e9, float64(h.Timeout))
	assert.Equal(t, 7, AgentLimits{MaxTurns: 7}.forTier(models.AiModelTierHeavy).MaxTurns, "explicit values win")
}

func TestAgent_OutputIsBounded(t *testing.T) {
	long := strings.Repeat("é", 800)
	var qs, opts []string
	for i := 0; i < 30; i++ {
		opts = append(opts, `{"label":"`+long+`","fills":[{"path":"`+agNomPath+`","value":"Dupont","source":null}]}`)
	}
	for i := 0; i < 30; i++ {
		qs = append(qs, `{"paths":["`+agNomPath+`"],"text":"`+long+`","options":[`+strings.Join(opts, ",")+`]}`)
	}
	final := `{"fills":[],"questions":[` + strings.Join(qs, ",") + `]}`
	out, err := agRun(t, newScriptedLLM(FinalStep(final)), fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	require.Len(t, out.Questions, 20)
	assert.Equal(t, 500, len([]rune(out.Questions[0].Text)))
	assert.True(t, strings.HasSuffix(out.Questions[0].Text, "…"))
	require.Len(t, out.Questions[0].Options, 20)
	assert.Equal(t, 500, len([]rune(out.Questions[0].Options[0].Label)))
}

func TestAgent_ReviewFindingsAreBounded(t *testing.T) {
	var fs []string
	for i := 0; i < 30; i++ {
		fs = append(fs, `{"paths":[],"severity":"minor","message":"`+strings.Repeat("m", 700)+`"}`)
	}
	llm := newScriptedLLM(FinalStep(`{"findings":[` + strings.Join(fs, ",") + `]}`))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec(core.TaskKindReview, agentPersonPath))
	require.NoError(t, err)
	require.Len(t, out.Findings, 20)
	assert.Equal(t, 500, len([]rune(out.Findings[0].Message)))
}

func TestAgent_LimitQuestionIsPathlessNamingTargetWhenNothingRequiredIsLeft(t *testing.T) {
	// A target holding only an optional unfilled field: no path, the target is named.
	spec := agentSpec("fill", "personnes.pp[pp-1].etatCivil.lieuNaissance")
	spec.AllowedPaths = []core.Path{"personnes.pp[pp-1].etatCivil.lieuNaissance"}
	llm := newScriptedLLM(ScriptedStep{}, ScriptedStep{})
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), spec)
	require.NoError(t, err)
	require.Len(t, out.Questions, 1)
	assert.Empty(t, out.Questions[0].Paths)
	assert.Contains(t, out.Questions[0].Text, "personnes.pp[pp-1].etatCivil.lieuNaissance")
}

// blockingLLM never answers: it waits for its context. It records whether the
// context ended by its deadline; a 10 s safety net keeps a missing timeout from
// hanging the suite.
type blockingLLM struct {
	mu          sync.Mutex
	calls       int
	deadlineHit bool
}

func (b *blockingLLM) Step(ctx context.Context, _ AgentRequest) (AgentStep, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		b.mu.Lock()
		b.deadlineHit = errors.Is(ctx.Err(), context.DeadlineExceeded)
		b.mu.Unlock()
		return AgentStep{}, ctx.Err()
	case <-time.After(10 * time.Second):
		return AgentStep{}, errors.New("safety net: the per-call timeout never fired")
	}
}

// slowLLM sleeps before answering, ignoring the context, like a provider that
// does not honour cancellation.
type slowLLM struct {
	inner LLM
	delay time.Duration
}

func (s slowLLM) Step(ctx context.Context, req AgentRequest) (AgentStep, error) {
	time.Sleep(s.delay)
	return s.inner.Step(ctx, req)
}

// A provider call that outlives its own per-call timeout is a technical error:
// the task fails (River retries it) and is not done with an empty output.
func TestAgent_ProviderCallPastItsTimeoutIsTechnicalError(t *testing.T) {
	b := &blockingLLM{}
	limits := AgentLimits{Timeout: time.Minute, CallTimeout: 50 * time.Millisecond}
	out, err := agRun(t, b, fakeAgentPrompts{}, limits, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.True(t, b.deadlineHit, "the call was cut by its own per-call deadline (calls=%d)", b.calls)
	require.Error(t, err, "a call past its per-call timeout is a technical error, not a quality limit")
	assert.Empty(t, out.Fills)
	assert.Empty(t, out.Questions, "no limit output: the task is not done")
}

// The task time budget is checked before each turn: once the time left is under
// one call, the run gets the grace turn (an answer, no tool run) and then ends
// on the limit path.
func TestAgent_BudgetCheckedBeforeEachTurn(t *testing.T) {
	scripted := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
	)
	// The first call takes longer than the whole task budget.
	llm := slowLLM{inner: scripted, delay: 100 * time.Millisecond}
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{Timeout: 30 * time.Millisecond}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err, "a budget exhausted before a turn is a quality limit")
	assert.Equal(t, 2, scripted.Calls(), "one grace turn, then no LLM call once the budget is exhausted")
	assert.Empty(t, out.Fills)
	assert.NotEmpty(t, out.Questions, "the unfilled required paths become questions")
}

// delayFirstLLM delays only its first call.
type delayFirstLLM struct {
	inner LLM
	delay time.Duration
	mu    sync.Mutex
	calls int
}

func (d *delayFirstLLM) Step(ctx context.Context, req AgentRequest) (AgentStep, error) {
	d.mu.Lock()
	d.calls++
	first := d.calls == 1
	d.mu.Unlock()
	if first {
		time.Sleep(d.delay)
	}
	return d.inner.Step(ctx, req)
}

// The grace turn granted by the time bound is the last provider call: when its
// answer is empty, the loop does not go round and call the provider again just
// because the (now fast) grace call made the time left look sufficient.
func TestAgent_EmptyGraceAnswerOnTheTimeBoundEndsTheRun(t *testing.T) {
	scripted := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		ScriptedStep{}, // empty answer on the grace turn
		ScriptedStep{},
	)
	llm := &delayFirstLLM{inner: scripted, delay: 200 * time.Millisecond}
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{Timeout: 300 * time.Millisecond}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 2, scripted.Calls(), "the tool call turn and the grace turn, nothing past the time bound")
	assert.Empty(t, out.Fills)
}

// agentPlaceSpec is a structured task (no fills), like the TRACFIN placement.
func agentPlaceSpec() core.TaskSpec {
	return core.TaskSpec{
		Kind: "place", PromptPath: "prompts/place.md", Tier: models.AiModelTierLight,
		ToolNames:    []string{"read_object"},
		OutputSchema: &jsonschema.Schema{Type: "object"},
	}
}

// A flagged task that ends on the turn limit with no structured output is an
// error (the job must fail), not a done task with an empty output.
func TestAgent_FailJobOnLimitWithoutOutputIsAnError(t *testing.T) {
	spec := agentPlaceSpec()
	spec.FailJobOnLimit = true
	llm := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
	)
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1}, agentToolContext(t), spec)
	require.Error(t, err, "a flagged task ending on a limit with no usable output fails")
	assert.Empty(t, out.Structured)
}

// Control: the same limit on an unflagged task stays a quality limit (done, with
// no structured output).
func TestAgent_LimitWithoutFailJobOnLimitIsNotAnError(t *testing.T) {
	spec := agentPlaceSpec()
	llm := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
	)
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1}, agentToolContext(t), spec)
	require.NoError(t, err)
	assert.Empty(t, out.Structured)
}

// A flagged structured task that ends on the turn limit with no usable output
// fails the job (River job cancelled), instead of being done empty.
func TestRunJob_FailJobOnLimitFailsTheJob(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	spec := Spec("place", "")
	spec.ToolNames = []string{"read_object"}
	spec.OutputSchema = &jsonschema.Schema{Type: "object"}
	spec.FailJobOnLimit = true
	f.Format.Waves = [][]core.TaskSpec{{spec}}

	// Real agent loop, scripted provider: it keeps reading past MaxTurns.
	llm := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
	)
	o.runner = NewAgentRunner(llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1})
	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)

	err := w.Work(ctx, workerJob(f, 1))
	var cancelErr *river.JobCancelError
	require.True(t, errors.As(err, &cancelErr), "the River job is cancelled, got %v", err)

	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	assert.NotEmpty(t, j.Error)
	require.NotEqual(t, models.SarJobStatusDone, f.Repo.Task(t, "place", "").Status,
		"the limited task is not done with an empty output")
}

// Control: the same limit on an unflagged structured task leaves the job done
// (quality limit, nothing applied).
func TestRunJob_LimitWithoutFailJobOnLimitJobIsDone(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	spec := Spec("place", "")
	spec.ToolNames = []string{"read_object"}
	spec.OutputSchema = &jsonschema.Schema{Type: "object"}
	f.Format.Waves = [][]core.TaskSpec{{spec}}

	llm := newScriptedLLM(
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
		ToolCallStep("read_object", agReadP1Args),
	)
	o.runner = NewAgentRunner(llm, fakeAgentPrompts{}, AgentLimits{MaxTurns: 1})

	require.NoError(t, o.RunJob(ctx, f.JobId))
	require.Equal(t, models.SarJobStatusDone, jobOf(t, f).Status)
}

// In a parallel wave, the limit failure of a FailJobOnLimit task must not be
// shadowed by the technical error of another task that finished first: the job
// fails and the River job is cancelled (no retry), and the job error names the
// limit reason.
func TestRunJob_LimitErrorNotShadowedByOtherTaskError(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	f.Format.Waves = [][]core.TaskSpec{{Spec("other", ""), Spec("critical", "")}}

	// The wave starts no new task after a failure: "other" fails only once
	// "critical" has started, so both run whatever the scheduling.
	criticalStarted := make(chan struct{})
	otherFailed := make(chan struct{})
	var onceOther, onceCritical sync.Once
	f.Runner.On("other", "", Step{
		Before: func() {
			<-criticalStarted
			onceOther.Do(func() { close(otherFailed) })
		},
		Err: errors.New("erreur technique"),
	})
	f.Runner.On("critical", "", Step{
		Before: func() {
			onceCritical.Do(func() { close(criticalStarted) })
			<-otherFailed
			time.Sleep(100 * time.Millisecond) // let the other error be recorded first
		},
		Err: errors.Mark(errors.New(limitReachedMessage("maximum number of turns reached")), ErrTaskLimitReached),
	})
	w := NewWorker(o, f.Repo, fakeExecFactory{}, time.Minute)

	err := w.Work(ctx, workerJob(f, 1))
	var cancelErr *river.JobCancelError
	require.True(t, errors.As(err, &cancelErr), "the River job is cancelled, not retried, got %v", err)

	j := jobOf(t, f)
	require.Equal(t, models.SarJobStatusFailed, j.Status)
	assert.Contains(t, j.Error, "limit reached")
	assert.Equal(t, "an essential generation step did not complete (limit reached: maximum number of turns reached). "+
		"Reduce the selection or restart the generation.", j.Error, "reason before the advice")
}
