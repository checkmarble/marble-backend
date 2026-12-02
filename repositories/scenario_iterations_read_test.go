package repositories

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/models"
)

func cacheTestIteration() models.ScenarioIteration {
	version := 2
	snoozeGroup := "group-1"

	return models.ScenarioIteration{
		ScenarioIterationImmutable: models.ScenarioIterationImmutable{
			Id:         "iteration-1",
			ScenarioId: "scenario-1",
			Version:    &version,
			Schedule:   "0 * * * *",
		},
		ScenarioIterationMutableFields: models.ScenarioIterationMutableFields{Archived: true},
		Rules: []models.Rule{
			{
				RuleImmutable:     models.RuleImmutable{Id: "rule-1", Name: "first"},
				RuleMutableFields: models.RuleMutableFields{AiDescription: "ai 1", SnoozeGroupId: &snoozeGroup},
			},
			{
				RuleImmutable:     models.RuleImmutable{Id: "rule-2", Name: "second"},
				RuleMutableFields: models.RuleMutableFields{AiDescription: "ai 2"},
			},
		},
	}
}

func TestCachedScenarioIterationRoundTrip(t *testing.T) {
	iteration := cacheTestIteration()

	ruleFields := map[string]models.RuleMutableFields{
		"rule-1": iteration.Rules[0].RuleMutableFields,
		"rule-2": iteration.Rules[1].RuleMutableFields,
	}

	assert.Equal(t, iteration,
		toCachedScenarioIteration(iteration).withMutableFields(iteration.ScenarioIterationMutableFields, ruleFields))
}

// The mutable fields of the result come from the arguments only, never from what was cached.
func TestCachedScenarioIterationTakesMutableFieldsByRuleId(t *testing.T) {
	cached := toCachedScenarioIteration(cacheTestIteration())

	newGroup := "group-2"
	result := cached.withMutableFields(
		models.ScenarioIterationMutableFields{Archived: false},
		map[string]models.RuleMutableFields{"rule-2": {AiDescription: "fresh ai 2", SnoozeGroupId: &newGroup}},
	)

	assert.False(t, result.Archived)
	assert.Equal(t, models.RuleMutableFields{}, result.Rules[0].RuleMutableFields)
	assert.Equal(t, models.RuleMutableFields{AiDescription: "fresh ai 2", SnoozeGroupId: &newGroup},
		result.Rules[1].RuleMutableFields)
	assert.Equal(t, []string{"first", "second"}, []string{result.Rules[0].Name, result.Rules[1].Name})
}

// A caller mutating the Rules it got must neither alter the cached value nor what other callers get.
func TestCachedScenarioIterationResultsDoNotShareRules(t *testing.T) {
	cached := toCachedScenarioIteration(cacheTestIteration())

	first := cached.withMutableFields(models.ScenarioIterationMutableFields{}, nil)
	first.Rules[0].Name = "mutated by a caller"
	aiDescription := "set by a caller"
	first.Rules[0].AiDescription = aiDescription

	second := cached.withMutableFields(models.ScenarioIterationMutableFields{}, nil)

	assert.Equal(t, "first", second.Rules[0].Name)
	assert.Equal(t, "", second.Rules[0].AiDescription)
	assert.Equal(t, "first", cached.Rules[0].Name)
}
