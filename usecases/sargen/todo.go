package sargen

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// TodoCodeComputedToConfirm is the stable Code of the "computed value to
// confirm" item.
const TodoCodeComputedToConfirm = "computed_to_confirm"

// TodoCodeLowConfidence is the stable Code of the low-confidence value item.
const TodoCodeLowConfidence = "low_confidence"

// TodoCodeShortAnalysis is the stable Code of the nearly empty analysis item.
const TodoCodeShortAnalysis = "short_analysis"

// minAnalysisLength is the length (in characters) below which an analysis says
// next to nothing: one short sentence is about twice as long.
const minAnalysisLength = 40

// buildTodoBase: issues and low-confidence values, sorted blocking, review, warning.
func buildTodoBase(issues []core.Issue, doc *core.Document) []core.TodoItem {
	var todo []core.TodoItem
	for _, i := range issues {
		sev := core.TodoWarning
		if i.Severity == core.SeverityBlocking {
			sev = core.TodoBlocking
		}
		paths, msg, params := []core.Path{i.Path}, i.Message, i.Params
		if inputs := computedSources(doc, i.Path); inputs != nil && i.Severity == core.SeverityBlocking {
			// A computed value cannot be corrected itself: its source fields can.
			paths = append(paths, inputs...)
			msg += "; fix the source transactions"
			params = maps.Clone(params)
			if params == nil {
				params = map[string]string{}
			}
			params["fix"] = "source_transactions"
		}
		todo = append(todo, core.TodoItem{Kind: core.TodoIssue, Severity: sev, Code: i.Code, Paths: paths, Message: msg, Params: params})
	}
	if doc != nil {
		var low []core.Path
		for p, v := range doc.Values {
			if v.Confidence == core.ConfidenceLow && !v.Reviewed {
				low = append(low, p)
			}
		}
		slices.Sort(low)
		for _, p := range low {
			todo = append(todo, core.TodoItem{
				Kind: core.TodoLowConfidence, Severity: core.TodoReview, Paths: []core.Path{p},
				Code: TodoCodeLowConfidence, Message: "low-confidence value, to review",
			})
		}
	}
	rank := map[core.TodoSeverity]int{core.TodoBlocking: 0, core.TodoReview: 1, core.TodoWarning: 2}
	slices.SortStableFunc(todo, func(a, b core.TodoItem) int { return cmp.Compare(rank[a.Severity], rank[b.Severity]) })
	return todo
}

// buildTodo returns one core.TodoIssue entry per issue, one core.TodoLowConfidence entry per unreviewed
// low-confidence value, plus, from the open questions and the
// spec: one core.TodoQuestion per open question (blocking exactly when the export refuses
// because of it, i.e. it is stored with the blocking severity, else warning), one core.TodoReviewFinding
// (review) per open review finding, and one review entry "computed value to
// confirm" per NatureComputed field outside a repeatable item that has a
// value which is not Reviewed.
func buildTodo(spec *core.Spec, confirm []core.Path, issues []core.Issue, doc *core.Document, open []models.SarQuestion) []core.TodoItem {
	todo := buildTodoBase(issues, doc)
	for _, q := range open {
		id := q.Id
		paths := make([]core.Path, len(q.Paths))
		for i, p := range q.Paths {
			paths[i] = core.Path(p)
		}
		switch q.Kind {
		case models.SarQuestionKindReviewFinding:
			sev := core.TodoReview
			if q.Severity == models.SarQuestionSeverityBlocking {
				sev = core.TodoBlocking // it replaced a blocking question
			}
			todo = append(todo, core.TodoItem{Kind: core.TodoReviewFinding, Severity: sev, Paths: paths, Message: q.Text, RefId: &id})
		default:
			sev := core.TodoWarning
			if q.Severity == models.SarQuestionSeverityBlocking {
				sev = core.TodoBlocking
			}
			todo = append(todo, core.TodoItem{Kind: core.TodoQuestion, Severity: sev, Paths: paths, Message: q.Text, RefId: &id})
		}
	}
	if doc != nil && spec != nil && spec.Root != nil {
		// The confirmed templates outside any list are their own value path.
		var computed []core.Path
		for _, p := range confirm {
			if v := doc.Values[p]; v.Value == "" || v.Reviewed || strings.Contains(p.Template(), "[]") {
				continue
			}
			if n := spec.NodeAt(p.Template()); n != nil && n.EffectiveNature() == core.NatureComputed {
				computed = append(computed, p)
			}
		}
		slices.Sort(computed)
		computed = slices.Compact(computed)
		for _, p := range computed {
			todo = append(todo, core.TodoItem{
				Kind: core.TodoIssue, Severity: core.TodoReview, Code: TodoCodeComputedToConfirm, Paths: []core.Path{p},
				Message: "computed value to confirm",
			})
		}
	}
	rank := map[core.TodoSeverity]int{core.TodoBlocking: 0, core.TodoReview: 1, core.TodoWarning: 2}
	slices.SortStableFunc(todo, func(a, b core.TodoItem) int { return cmp.Compare(rank[a.Severity], rank[b.Severity]) })
	return todo
}

// withShortAnalysis adds a warning when the analysis the analyst wrote, sent as
// it is, holds only a few characters. It never blocks: the analyst decides.
func withShortAnalysis(todo []core.TodoItem, spec *core.Spec, sc models.SarStructuredContext) ([]core.TodoItem, error) {
	if !core.AnalysisHumanWritten(sc) {
		return todo, nil
	}
	n := utf8.RuneCountInString(strings.TrimSpace(sc.Analysis.Text))
	if n == 0 || n >= minAnalysisLength {
		return todo, nil
	}
	path, err := spec.AnalystLeaf()
	if err != nil || path == "" {
		return todo, err
	}
	return append(todo, core.TodoItem{
		Kind: core.TodoIssue, Severity: core.TodoWarning, Code: TodoCodeShortAnalysis, Paths: []core.Path{path},
		Message: "the analysis is very short and goes into the declaration as it is: check that it explains the suspicion",
	}), nil
}

// computedNoter is an optional capability of a Format: the analyst message that
// goes with a computed value to confirm, in place of the generic one (e.g. what a
// total is made of). Empty: keep the generic message.
type computedNoter interface {
	ComputedNote(doc *core.Document, p core.Path) string
}

// withComputedNotes replaces the generic message of the "computed value to
// confirm" items by the note of the format, when it has one.
func withComputedNotes(todo []core.TodoItem, f core.Format, doc *core.Document) []core.TodoItem {
	noter, ok := f.(computedNoter)
	if !ok {
		return todo
	}
	for i, t := range todo {
		if t.Code != TodoCodeComputedToConfirm || len(t.Paths) == 0 {
			continue
		}
		if note := noter.ComputedNote(doc, core.Path(t.Paths[0].Template())); note != "" {
			todo[i].Message = note
		}
	}
	return todo
}

// confirmComputedOf returns the computed values the format wants the analyst to
// confirm (core.ConfirmComputer); none by default.
func confirmComputedOf(f core.Format) []core.Path {
	if c, ok := f.(core.ConfirmComputer); ok {
		return c.ConfirmComputed()
	}
	return nil
}

// computedSources returns the source paths of a computed value: those of the
// value at p, or, when p is a missing field of a computed line, those of the
// line's other computed values (the same transactions fed them).
func computedSources(doc *core.Document, p core.Path) []core.Path {
	if v, ok := doc.ValueAt(p); ok && v.Computation != nil {
		return v.Computation.Inputs
	}
	if doc == nil || p.Parent() == "" || !strings.HasSuffix(string(p.Parent()), "]") {
		return nil
	}
	line := p.Parent()
	var names []string
	for q, v := range doc.Values {
		if v.Computation != nil && q.Parent() == line {
			names = append(names, string(q))
		}
	}
	slices.Sort(names)
	for _, q := range names {
		if in := doc.Values[core.Path(q)].Computation.Inputs; len(in) > 0 {
			return in
		}
	}
	return nil
}
