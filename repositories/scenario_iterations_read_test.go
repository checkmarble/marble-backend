package repositories

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
)

// A caller mutating the Rules of an iteration it got from the cache (as the snooze usecases do before their
// transaction commits) must neither alter the cached entry nor what other callers get afterwards.
func TestGetScenarioIterationCacheHitDoesNotShareRules(t *testing.T) {
	const iterationId = "test-iteration-cache-hit-does-not-share-rules"
	version := 1

	scenarioIterationCache.Add(iterationId, models.ScenarioIteration{
		Id:      iterationId,
		Version: &version,
		Rules:   []models.Rule{{Id: "rule-1"}, {Id: "rule-2"}},
	})
	t.Cleanup(func() { scenarioIterationCache.Remove(iterationId) })

	repo := NewMarbleDbRepository(true, 0)

	// A cache hit never touches the executor, hence nil.
	first, err := repo.GetScenarioIteration(context.Background(), nil, iterationId)
	require.NoError(t, err)

	uncommittedGroupId := "uncommitted-snooze-group"
	first.Rules[0].SnoozeGroupId = &uncommittedGroupId

	second, err := repo.GetScenarioIteration(context.Background(), nil, iterationId)
	require.NoError(t, err)

	assert.Nil(t, second.Rules[0].SnoozeGroupId)
	assert.Equal(t, []string{"rule-1", "rule-2"}, []string{second.Rules[0].Id, second.Rules[1].Id})

	cached, ok := scenarioIterationCache.Peek(iterationId)
	require.True(t, ok)
	assert.Nil(t, cached.Rules[0].SnoozeGroupId)
}

// The stored copy must not alias the slice of the iteration handed back to the caller of the DB read either.
func TestWithClonedRulesGivesAnIndependentBackingArray(t *testing.T) {
	original := models.ScenarioIteration{Rules: []models.Rule{{Id: "rule-1"}}}

	clone := withClonedRules(original)

	groupId := "group"
	clone.Rules[0].SnoozeGroupId = &groupId

	assert.Nil(t, original.Rules[0].SnoozeGroupId)
	assert.Equal(t, "rule-1", clone.Rules[0].Id)
}
