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

const lpsPath = core.Path("context.information.activiteLPS")

func lpsDraft(doc *core.Document) []core.QuestionDraft {
	return []core.QuestionDraft{{
		Paths: []core.Path{lpsPath, "context.general.numeroProcedure"}, Text: "Rattacher ?", Blocking: true,
		Options: []core.QuestionOption{
			{Label: "Oui", Fills: []core.Fill{{Path: lpsPath, Value: "true"}}, Clear: []core.Path{"context.general.numeroProcedure"}},
			{Label: "Laisser"},
		},
	}}
}

func optionsOf(t *testing.T, q models.SarQuestion) []core.QuestionOption {
	t.Helper()
	var opts []core.QuestionOption
	if len(q.Options) > 0 {
		require.NoError(t, json.Unmarshal(q.Options, &opts))
	}
	return opts
}

// The backend questions of the format exist before the review task runs, are
// never written to the document, and the draft options are kept.
func TestBackendQuestions_ExistBeforeTheReviewAndWriteNothing(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, nil)
	f.Format.DocQuestionsFn = lpsDraft
	f.Format.Waves = [][]core.TaskSpec{{Spec(core.TaskKindReview, tgtPP1)}}
	var seenAtReview []models.SarQuestion
	f.Runner.On(core.TaskKindReview, tgtPP1, Step{Before: func() {
		seenAtReview = questionsOf(t, f, models.SarQuestionStatusOpen)
	}})

	require.NoError(t, o.RunJob(ctx, f.JobId))

	require.Len(t, seenAtReview, 1, "asked before the review ran")
	q := seenAtReview[0]
	assert.Equal(t, models.SarQuestionKindQuestion, q.Kind)
	assert.Equal(t, models.SarQuestionSeverityBlocking, q.Severity)
	opts := optionsOf(t, q)
	require.Len(t, opts, 2)
	assert.Equal(t, []core.Path{"context.general.numeroProcedure"}, opts[0].Clear)
	_, has := valueOf(t, f, string(lpsPath))
	assert.False(t, has, "the question writes nothing by itself")
	assert.Len(t, questionsOf(t, f, ""), 1, "the job-end pass does not ask again")
}

// A group that already has a question (closed too) is not asked again.
func TestBackendQuestions_NotAskedTwice(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, nil)
	f.Format.DocQuestionsFn = lpsDraft
	require.NoError(t, f.Repo.CreateSarQuestions(ctx, nil, []models.SarQuestion{{
		DeclarationId: f.DeclId, Kind: models.SarQuestionKindQuestion, Status: models.SarQuestionStatusResolved,
		Paths: []string{"context.general.numeroProcedure", string(lpsPath)}, Text: "avant",
	}}))
	require.NoError(t, o.RunJob(ctx, f.JobId))
	assert.Len(t, questionsOf(t, f, ""), 1)
}

// An option that writes a setting is dropped; a draft whose writing options all
// fail is dropped as a whole.
func TestBackendQuestions_OptionsAreCheckedLikeAFill(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, nil)
	f.Format.DocQuestionsFn = func(*core.Document) []core.QuestionDraft {
		return []core.QuestionDraft{
			{
				Paths: []core.Path{"organisme.libelle"}, Text: "réglage ?",
				Options: []core.QuestionOption{{Label: "x", Fills: []core.Fill{{Path: "organisme.libelle", Value: "Pirate"}}}, {Label: "non"}},
			},
			{
				Paths: []core.Path{lpsPath}, Text: "hors périmètre ?",
				Options: []core.QuestionOption{
					{Label: "ok", Fills: []core.Fill{{Path: lpsPath, Value: "true"}}},
					{Label: "dehors", Fills: []core.Fill{{Path: "context.general.numeroProcedure", Value: "x"}}},
				},
			},
		}
	}
	require.NoError(t, o.RunJob(ctx, f.JobId))
	qs := questionsOf(t, f, "")
	require.Len(t, qs, 1, "the first draft is dropped")
	assert.Equal(t, "hors périmètre ?", qs[0].Text)
	require.Len(t, optionsOf(t, qs[0]), 1, "the option outside the paths is dropped")
}

func TestBackendQuestions_BlockingQuestionNobodyCanAnswerIsNotCreated(t *testing.T) {
	ctx := context.Background()
	o, f := newTestOrchestrator(t)
	seedDocument(t, f, withTwoPersons)
	f.Format.DocQuestionsFn = func(*core.Document) []core.QuestionDraft {
		return []core.QuestionDraft{
			{Paths: []core.Path{itemPP1}, Text: "bloquant sans issue", Blocking: true},
			{Paths: []core.Path{nomPP1}, Text: "bloquant avec un champ", Blocking: true},
		}
	}
	require.NoError(t, o.RunJob(ctx, f.JobId))
	var texts []string
	for _, q := range questionsOf(t, f, "") {
		texts = append(texts, q.Text)
	}
	assert.Equal(t, []string{"bloquant avec un champ"}, texts)
}
