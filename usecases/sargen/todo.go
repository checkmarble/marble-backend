package sargen

import (
	"cmp"
	"slices"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// buildTodo returns one core.TodoIssue entry per issue plus one core.TodoLowConfidence
// entry (severity review) per ConfidenceLow value that is not Reviewed.
// Sorted: blocking, review, warning.
func buildTodo(issues []core.Issue, doc *core.Document) []core.TodoItem {
	var todo []core.TodoItem
	for _, i := range issues {
		sev := core.TodoWarning
		if i.Severity == core.SeverityBlocking {
			sev = core.TodoBlocking
		}
		todo = append(todo, core.TodoItem{Kind: core.TodoIssue, Severity: sev, Paths: []core.Path{i.Path}, Message: i.Message})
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
				Message: "low-confidence value, to review",
			})
		}
	}
	rank := map[core.TodoSeverity]int{core.TodoBlocking: 0, core.TodoReview: 1, core.TodoWarning: 2}
	slices.SortStableFunc(todo, func(a, b core.TodoItem) int { return cmp.Compare(rank[a.Severity], rank[b.Severity]) })
	return todo
}
