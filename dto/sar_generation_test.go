package dto

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

func TestAdaptSarDocumentDto_ItemsAndSources(t *testing.T) {
	doc := core.NewDocument()
	withSources := doc.AddItem("personnes.pp", "pp", core.ObjectRef{Table: "accounts", ObjectID: "a1"})
	withoutSources := doc.AddItem("personnes.pp", "pp")

	out := AdaptSarDocumentDto(doc)

	assert.Equal(t, map[string][]string{"personnes.pp": {"pp-1", "pp-2"}}, out.Items)
	assert.Equal(t, map[string][]SarObjectRefDto{
		string(withSources): {{Table: "accounts", ObjectId: "a1"}},
	}, out.ItemSources)
	assert.NotContains(t, out.ItemSources, string(withoutSources))
}

// A corrected computed value shows the result of its computation next to the
// value the analyst entered.
func TestAdaptSarValueDto_ComputationResult(t *testing.T) {
	out := adaptSarValueDto(core.Value{
		Value: "950", Origin: core.OriginManual,
		Computation: &core.Computation{Name: "total", Inputs: []core.Path{"a"}, Result: "1000"},
	})
	assert.Equal(t, &SarComputationDto{Name: "total", Inputs: []string{"a"}, Result: "1000"}, out.Computation)
}

// Every value the analyst clears, from the form or with a question option,
// has the manual origin and an empty value: the DTO shows it as cleared.
func TestAdaptSarValueDto_ManualClearIsCleared(t *testing.T) {
	assert.True(t, adaptSarValueDto(core.Value{Origin: core.OriginManual, Reviewed: true}).Cleared)
	assert.False(t, adaptSarValueDto(core.Value{Value: "x", Origin: core.OriginManual}).Cleared)
	assert.False(t, adaptSarValueDto(core.Value{Origin: core.OriginLLM}).Cleared)
}
