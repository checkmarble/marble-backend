package engine

// The paths of questions and review findings must name something of the
// declaration the analyst can act on: a field, a group, an existing element or
// a list of the format. A path the model invents (a field the format does not
// have, an element that does not exist) gives a question nobody can answer.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

const (
	unknownFieldPP1 = "personnes.pp[pp-1].etatCivil.surnom"       // no such field in the format
	missingItemPath = "personnes.pp[pp-9].etatCivil.nomNaissance" // no such person in the document
)

func TestPathInSpec(t *testing.T) {
	tc := agentToolContext(t)
	spec := tc.Format.Spec()
	existing := tc.Doc.AddItem("personnes.pp[pp-1].etatCivil.prenom", "prenom")
	require.Equal(t, core.Path("personnes.pp[pp-1].etatCivil.prenom[prenom-1]"), existing)
	for p, want := range map[core.Path]bool{
		agNomPath:                      true, // field
		agentPersonPath:                true, // existing element
		"personnes.pp[pp-1].etatCivil": true, // group
		"personnes.pp":                 true, // list
		"personnes.pp[+a].etatCivil.nomNaissance": true, // element created by the same answer
		existing: true, // existing repeated field instance
		"personnes.pp[pp-1].etatCivil.prenom[prenom-7]": false, // repeated field instance that does not exist
		unknownFieldPP1:     false,
		missingItemPath:     false,
		"personnes.inconnu": false,
	} {
		assert.Equal(t, want, pathInSpec(spec, tc.Doc, p), p)
	}
	assert.True(t, pathInSpec(nil, tc.Doc, unknownFieldPP1), "without a spec nothing is refused")
}

// In the agent: a question keeps its known paths; a question left with none is
// dropped, with a note in the trace.
func TestAgent_QuestionPathsUnknownToTheFormatAreDropped(t *testing.T) {
	final := `{"fills":[],"questions":[` +
		`{"paths":["` + agNomPath + `","` + unknownFieldPP1 + `"],"text":"Birth name?","options":[]},` +
		`{"paths":["` + unknownFieldPP1 + `"],"text":"Nickname?","options":[]},` +
		`{"paths":["` + string(agentPersonPath) + `"],"text":"Is this the right person?","options":[]}]}`
	llm := newScriptedLLM(FinalStep(final))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec("fill", agentPersonPath))
	require.NoError(t, err)

	got := map[string][]core.Path{}
	for _, q := range out.Questions {
		got[q.Text] = q.Paths
	}
	assert.Equal(t, map[string][]core.Path{
		"Birth name?":               {agNomPath},
		"Is this the right person?": {agentPersonPath},
	}, got)
	assert.Contains(t, string(out.Trace), "path unknown to the format or to the document ignored: "+unknownFieldPP1)
}

// In the agent: a review finding on a path the format does not have is sent
// back for a correction, like a malformed path.
func TestAgent_FindingOnAnUnknownPathIsCorrected(t *testing.T) {
	bad := `{"findings":[{"paths":["` + unknownFieldPP1 + `"],"severity":"minor","message":"the nickname is missing"}]}`
	good := `{"findings":[{"paths":["` + agNomPath + `"],"severity":"minor","message":"the birth name looks truncated"}]}`
	llm := newScriptedLLM(FinalStep(bad), FinalStep(good))
	out, err := agRun(t, llm, fakeAgentPrompts{}, AgentLimits{}, agentToolContext(t), agentSpec(core.TaskKindReview, agentPersonPath))
	require.NoError(t, err)
	assert.Equal(t, 2, llm.Calls(), "one correction")
	correction := llm.Requests[1].History[len(llm.Requests[1].History)-1].Text
	assert.Contains(t, correction, unknownFieldPP1+" is not a field, group or existing element of the declaration")
	require.Len(t, out.Findings, 1)
	assert.Equal(t, []core.Path{agNomPath}, out.Findings[0].Paths)
}

// In the orchestrator: whatever the runner returns, an unknown path is removed
// from a question and from a finding, and reported.
func TestRunJob_UnknownQuestionAndFindingPathsAreRejected(t *testing.T) {
	t.Run("question", func(t *testing.T) {
		ctx := context.Background()
		o, f := newTestOrchestrator(t)
		seedDocument(t, f, withTwoPersons)
		f.Format.Waves = [][]core.TaskSpec{{Spec("a", tgtPP1)}}
		f.Runner.On("a", tgtPP1, Step{Out: core.TaskOutput{Questions: []core.QuestionDraft{{
			Paths: []core.Path{pathImplPP1, unknownFieldPP1}, Text: "Implication ?",
		}}}})
		require.NoError(t, o.RunJob(ctx, f.JobId))

		qs := questionsOf(t, f, models.SarQuestionStatusOpen)
		require.Len(t, qs, 1)
		assert.Equal(t, []string{pathImplPP1}, qs[0].Paths)
		assert.Contains(t, rejectedCodes(t, f, "a", tgtPP1), unknownFieldPP1+"|"+core.CodeUnknownPath)
	})
	t.Run("finding", func(t *testing.T) {
		ctx := context.Background()
		o, f := newTestOrchestrator(t)
		seedDocument(t, f, withTwoPersons)
		reviewJob(t, f)
		f.Runner.On(core.TaskKindReview, tgtPP1, Step{Out: core.TaskOutput{Findings: []core.ReviewFinding{{
			Paths:    []core.Path{pathNomPP1, missingItemPath},
			Severity: models.SarQuestionSeverityMinor, Message: "the birth name looks truncated",
		}}}})
		require.NoError(t, o.RunJob(ctx, f.JobId))

		qs := questionsOf(t, f, models.SarQuestionStatusOpen)
		require.Len(t, qs, 1)
		assert.Equal(t, []string{pathNomPP1}, qs[0].Paths)
		assert.Contains(t, rejectedCodes(t, f, core.TaskKindReview, tgtPP1), missingItemPath+"|"+core.CodeUnknownPath)
	})
}

func rejectedCodes(t *testing.T, f *fakes, kind core.TaskKind, target core.Path) []string {
	t.Helper()
	var res taskResult
	require.NoError(t, json.Unmarshal(f.Repo.Task(t, kind, string(target)).Output, &res))
	var codes []string
	for _, r := range res.Rejected {
		codes = append(codes, string(r.Path)+"|"+r.Code)
	}
	return codes
}
