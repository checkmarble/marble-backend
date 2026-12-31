package engine

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
	"github.com/google/uuid"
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

// A group the analyst set aside is not asked again, unless the export needs it.
func TestBackendQuestions_NotAskedTwice(t *testing.T) {
	leave := []core.QuestionOption{{Label: "Laisser"}}
	write := []core.QuestionOption{{Label: "Oui", Fills: []core.Fill{{Path: lpsPath, Value: "true"}}}}
	for name, tc := range map[string]struct {
		blocking bool
		status   models.SarQuestionStatus
		kind     models.SarQuestionKind
		model    bool // asked by the model (or the review)
		options  []core.QuestionOption
		asked    bool
	}{
		"left as it is by the analyst":        {status: models.SarQuestionStatusResolved, options: append(write, leave...)},
		"dismissed":                           {status: models.SarQuestionStatusDismissed},
		"already open":                        {blocking: true, status: models.SarQuestionStatusOpen},
		"blocking, and the document needs it": {blocking: true, status: models.SarQuestionStatusResolved, options: leave, asked: true},
		// The value written is not there any more: the fields are not settled.
		"settled by a value":                {status: models.SarQuestionStatusResolved, options: write, asked: true},
		"settled by a value, by the review": {status: models.SarQuestionStatusResolved, kind: models.SarQuestionKindReviewFinding, model: true, options: write, asked: true},
		"left as it is, by the review":      {status: models.SarQuestionStatusResolved, kind: models.SarQuestionKindReviewFinding, model: true, options: leave},
		"dismissed finding with a choice":   {status: models.SarQuestionStatusDismissed, kind: models.SarQuestionKindReviewFinding, model: true, options: write},
		"open finding without any choice":   {status: models.SarQuestionStatusOpen, kind: models.SarQuestionKindReviewFinding, model: true},
		// The analyst who does not know has nothing to choose there.
		"open, but it offers no choice":            {status: models.SarQuestionStatusOpen, model: true, asked: true},
		"dismissed, but it offered no choice":      {status: models.SarQuestionStatusDismissed, model: true, asked: true},
		"dismissed finding that offered no choice": {status: models.SarQuestionStatusDismissed, kind: models.SarQuestionKindReviewFinding, model: true, asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			o, f := newTestOrchestrator(t)
			seedDocument(t, f, nil)
			f.Format.DocQuestionsFn = func(doc *core.Document) []core.QuestionDraft {
				d := lpsDraft(doc)
				d[0].Blocking = tc.blocking
				return d
			}
			kind := tc.kind
			if kind == "" {
				kind = models.SarQuestionKindQuestion
			}
			q := models.SarQuestion{
				DeclarationId: f.DeclId, Kind: kind, Status: tc.status,
				Paths: []string{"context.general.numeroProcedure", string(lpsPath)}, Text: "avant",
			}
			if len(tc.options) > 0 {
				raw, err := json.Marshal(tc.options)
				require.NoError(t, err)
				q.Options = raw
			}
			if tc.model {
				task := uuid.New()
				q.TaskId = &task
			}
			require.NoError(t, f.Repo.CreateSarQuestions(ctx, nil, []models.SarQuestion{q}))
			require.NoError(t, o.RunJob(ctx, f.JobId))
			want := 1
			if tc.asked {
				want = 2
			}
			assert.Len(t, questionsOf(t, f, ""), want)
		})
	}
}

// The backend question offers a choice on fields the model asked about without
// proposing any: only the backend one stays open. A question of the model that
// says something more is kept.
func TestBackendQuestions_ReplaceTheModelOnesWithoutChoice(t *testing.T) {
	const procedure = "context.general.numeroProcedure"
	for name, tc := range map[string]struct {
		paths    []string
		options  []core.QuestionOption
		kind     models.SarQuestionKind
		severity models.SarQuestionSeverity
		want     models.SarQuestionStatus
	}{
		"same fields":         {paths: []string{procedure, string(lpsPath)}, want: models.SarQuestionStatusReplaced},
		"some of the fields":  {paths: []string{procedure}, want: models.SarQuestionStatusReplaced},
		"another field too":   {paths: []string{procedure, "context.general.refInterne"}, want: models.SarQuestionStatusOpen},
		"no field":            {want: models.SarQuestionStatusOpen},
		"it offers a choice":  {paths: []string{procedure}, options: []core.QuestionOption{{Label: "12", Fills: []core.Fill{{Path: procedure, Value: "12"}}}}, want: models.SarQuestionStatusOpen},
		"finding of a review": {paths: []string{procedure}, kind: models.SarQuestionKindReviewFinding, want: models.SarQuestionStatusOpen},
		"it blocks the export, the backend one does not": {paths: []string{procedure}, severity: models.SarQuestionSeverityBlocking, want: models.SarQuestionStatusOpen},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			o, f := newTestOrchestrator(t)
			seedDocument(t, f, nil)
			f.Format.DocQuestionsFn = func(doc *core.Document) []core.QuestionDraft {
				d := lpsDraft(doc)
				d[0].Blocking = false
				return d
			}
			task := uuid.New()
			q := models.SarQuestion{
				Id: uuid.New(), DeclarationId: f.DeclId, TaskId: &task, Kind: tc.kind, Severity: tc.severity,
				Status: models.SarQuestionStatusOpen, Paths: tc.paths, Text: "question du modèle",
			}
			if q.Kind == "" {
				q.Kind = models.SarQuestionKindQuestion
			}
			if len(tc.options) > 0 {
				raw, err := json.Marshal(tc.options)
				require.NoError(t, err)
				q.Options = raw
			}
			require.NoError(t, f.Repo.CreateSarQuestions(ctx, nil, []models.SarQuestion{q}))
			require.NoError(t, o.RunJob(ctx, f.JobId))

			all := questionsOf(t, f, "")
			require.Len(t, all, 2)
			for _, got := range all {
				if got.Id == q.Id {
					assert.Equal(t, tc.want, got.Status)
				} else {
					assert.Equal(t, models.SarQuestionStatusOpen, got.Status, "the backend question")
				}
			}
		})
	}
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
