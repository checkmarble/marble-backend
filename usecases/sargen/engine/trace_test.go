package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgent_ProviderAndModelKeptWhenFirstTurnFails(t *testing.T) {
	llm := newScriptedLLM(ErrStep(errors.New("boum")))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.Error(t, err)
	entries := agTraceOf(t, out)
	assert.Equal(t, "fake", entries[0].Provider)
	assert.Equal(t, "fake-model", entries[0].Model)
}

func TestAgent_TraceBoundsArgsAndTotalsUsage(t *testing.T) {
	huge := `{"table":"persons","object_id":"` + strings.Repeat("x", 30000) + `"}`
	steps := []ScriptedStep{
		{Step: AgentStep{ToolCalls: []ToolCall{{Name: "read_object", Args: []byte(huge)}}, Usage: AgentUsage{InputTokens: 10, OutputTokens: 1}}},
		{Step: AgentStep{Final: []byte(agFinal(agNomFillValid)), Usage: AgentUsage{InputTokens: 20, OutputTokens: 2}}},
	}
	out, err := agRun(t, newScriptedLLM(steps...), fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	entries := agTraceOf(t, out)
	assert.EqualValues(t, 30, entries[0].InputTokens)
	assert.EqualValues(t, 3, entries[0].OutputTokens)
	for _, e := range entries {
		if e.Type == TraceToolCall {
			assert.LessOrEqual(t, len([]rune(e.Args)), TraceResultMax+len("… [truncated]"))
			assert.Contains(t, e.Args, "truncated")
		}
	}
}

func TestAgent_CacheReadsReachTheTraceAndTheHeaderTotal(t *testing.T) {
	steps := []ScriptedStep{
		{Step: AgentStep{ToolCalls: []ToolCall{{Name: "read_object", Args: []byte(`{"table":"persons","object_id":"x"}`)}},
			Usage: AgentUsage{InputTokens: 10, OutputTokens: 1, CachedInputTokens: 4}}},
		{Step: AgentStep{Final: []byte(agFinal(agNomFillValid)), Usage: AgentUsage{InputTokens: 20, OutputTokens: 2, CachedInputTokens: 15}}},
	}
	out, err := agRun(t, newScriptedLLM(steps...), fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)
	entries := agTraceOf(t, out)
	assert.EqualValues(t, 19, entries[0].CachedInputTokens, "the header sums the cache reads")
	var perStep []int64
	for _, e := range entries[1:] {
		if e.CachedInputTokens != 0 {
			perStep = append(perStep, e.CachedInputTokens)
		}
	}
	assert.Equal(t, []int64{4, 15}, perStep, "each step's cache reads reach its entry")
}

func TestTraceEntry_NoCacheReadsOmitsTheKey(t *testing.T) {
	b, err := json.Marshal(TraceEntry{Type: TraceOutput, InputTokens: 5})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "cached_input_tokens")
	b, err = json.Marshal(TraceEntry{Type: TraceOutput, InputTokens: 5, CachedInputTokens: 3})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"cached_input_tokens":3`)
}

func TestCleanJSON_KeepsLargeIntegersExact(t *testing.T) {
	got := cleanJSON(json.RawMessage(`{"value":9007199254740993,"d":1.50,"s":"a\u0000b"}`))
	assert.JSONEq(t, `{"value":9007199254740993,"d":1.50,"s":"ab"}`, string(got))
	assert.Contains(t, string(got), "9007199254740993")
}
