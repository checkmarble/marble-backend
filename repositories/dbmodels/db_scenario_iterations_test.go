package dbmodels

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/checkmarble/marble-backend/models"
)

func TestAdaptScenarioIterationMutableFieldsWithRules(t *testing.T) {
	str := func(s string) *string { return &s }

	iterationFields, ruleFields := AdaptScenarioIterationMutableFields([]DBScenarioIterationMutableFieldsRow{
		{Archived: true, RuleId: str("rule-1"), AiDescription: str("ai 1"), SnoozeGroupId: str("group-1")},
		{Archived: true, RuleId: str("rule-2"), AiDescription: str(""), SnoozeGroupId: nil},
	})

	assert.Equal(t, models.ScenarioIterationMutableFields{Archived: true}, iterationFields)
	assert.Equal(t, map[string]models.RuleMutableFields{
		"rule-1": {AiDescription: "ai 1", SnoozeGroupId: str("group-1")},
		"rule-2": {AiDescription: "", SnoozeGroupId: nil},
	}, ruleFields)
}

// An iteration without rules yields a single row whose rule columns are null (left join).
func TestAdaptScenarioIterationMutableFieldsWithoutRules(t *testing.T) {
	iterationFields, ruleFields := AdaptScenarioIterationMutableFields([]DBScenarioIterationMutableFieldsRow{
		{Archived: false},
	})

	assert.Equal(t, models.ScenarioIterationMutableFields{Archived: false}, iterationFields)
	assert.Equal(t, map[string]models.RuleMutableFields{}, ruleFields)
}
