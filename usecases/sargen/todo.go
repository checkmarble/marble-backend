package sargen

import (
	"cmp"
	"slices"
	"strings"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// TodoCodeComputedToConfirm is the stable Code of the "computed value to
// confirm" item.
const TodoCodeComputedToConfirm = "computed_to_confirm"

// TodoCodeLowConfidence is the stable Code of the low-confidence value item.
const TodoCodeLowConfidence = "low_confidence"

// buildTodoBase: issues and low-confidence values, sorted blocking, review, warning.
func buildTodoBase(issues []core.Issue, doc *core.Document) []TodoItem {
	var todo []TodoItem
	for _, i := range issues {
		sev := TodoWarning
		if i.Severity == core.SeverityBlocking {
			sev = TodoBlocking
		}
		todo = append(todo, TodoItem{Kind: TodoIssue, Severity: sev, Code: i.Code, Paths: []core.Path{i.Path}, Message: i.Message, Params: i.Params})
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
			todo = append(todo, TodoItem{
				Kind: TodoLowConfidence, Severity: TodoReview, Paths: []core.Path{p},
				Code: TodoCodeLowConfidence, Message: "low-confidence value, to review",
			})
		}
	}
	rank := map[TodoSeverity]int{TodoBlocking: 0, TodoReview: 1, TodoWarning: 2}
	slices.SortStableFunc(todo, func(a, b TodoItem) int { return cmp.Compare(rank[a.Severity], rank[b.Severity]) })
	return todo
}

// buildTodo returns one TodoIssue entry per issue, one TodoLowConfidence entry per unreviewed
// low-confidence value, plus, from the open questions and the
// spec: one TodoQuestion per open question (blocking when one of its paths is
// required, i.e. Min >= 1 in the spec, else warning), one TodoReviewFinding
// (review) per open review finding, and one review entry "computed value to
// confirm" per NatureComputed field outside a repeatable item that has a
// value which is not Reviewed.
func buildTodo(spec *core.Spec, issues []core.Issue, doc *core.Document, open []models.SarQuestion) []TodoItem {
	todo := buildTodoBase(issues, doc)
	for _, q := range open {
		id := q.Id
		paths := make([]core.Path, len(q.Paths))
		for i, p := range q.Paths {
			paths[i] = core.Path(p)
		}
		switch q.Kind {
		case models.SarQuestionKindReviewFinding:
			todo = append(todo, TodoItem{Kind: TodoReviewFinding, Severity: TodoReview, Paths: paths, Message: q.Text, RefId: &id})
		default:
			sev := TodoWarning
			for _, p := range paths {
				if spec == nil {
					break
				}
				if n := spec.NodeAt(p.Template()); n != nil && n.Min >= 1 {
					sev = TodoBlocking
					break
				}
			}
			todo = append(todo, TodoItem{Kind: TodoQuestion, Severity: sev, Paths: paths, Message: q.Text, RefId: &id})
		}
	}
	if doc != nil && spec != nil && spec.Root != nil {
		var computed []core.Path
		for p, v := range doc.Values {
			if v.Value == "" || v.Reviewed || strings.Contains(p.Template(), "[]") {
				continue
			}
			if n := spec.NodeAt(p.Template()); n != nil && n.EffectiveNature() == core.NatureComputed {
				computed = append(computed, p)
			}
		}
		slices.Sort(computed)
		for _, p := range computed {
			todo = append(todo, TodoItem{
				Kind: TodoIssue, Severity: TodoReview, Code: TodoCodeComputedToConfirm, Paths: []core.Path{p},
				Message: "computed value to confirm",
			})
		}
	}
	rank := map[TodoSeverity]int{TodoBlocking: 0, TodoReview: 1, TodoWarning: 2}
	slices.SortStableFunc(todo, func(a, b TodoItem) int { return cmp.Compare(rank[a.Severity], rank[b.Severity]) })
	return todo
}
