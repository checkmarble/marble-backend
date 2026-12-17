package dto

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

func TestScenarioIterationDto_commit_fields(t *testing.T) {
	t.Run("versions committed before they were recorded return null", func(t *testing.T) {
		out, err := json.Marshal(AdaptScenarioIterationMetadataDto(models.ScenarioIterationMetadata{}))
		require.NoError(t, err)

		var fields map[string]any
		require.NoError(t, json.Unmarshal(out, &fields))
		for _, field := range []string{"version_note", "committed_at", "committed_by"} {
			value, ok := fields[field]
			assert.True(t, ok, "%s should be present", field)
			assert.Nil(t, value, "%s should be null", field)
		}
	})

	t.Run("committed version", func(t *testing.T) {
		committedAt := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
		iteration := models.ScenarioIteration{
			ScenarioIterationCommit: models.ScenarioIterationCommit{
				VersionNote: utils.Ptr("note"),
				CommittedAt: &committedAt,
				CommittedBy: &models.UserRef{UserId: "user_id", Name: "Jane Doe"},
			},
		}
		iterationDto, err := AdaptScenarioIterationWithBodyDto(iteration)
		require.NoError(t, err)

		out, err := json.Marshal(iterationDto)
		require.NoError(t, err)
		assert.Contains(t, string(out), `"version_note":"note"`)
		assert.Contains(t, string(out), `"committed_at":"2026-12-14T10:00:00Z"`)
		assert.Contains(t, string(out), `"committed_by":{"user_id":"user_id","name":"Jane Doe"}`)
	})
}

func TestScenarioPublicationDto_published_by(t *testing.T) {
	out, err := json.Marshal(AdaptScenarioPublicationDto(models.ScenarioPublication{}))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"published_by":null`)

	out, err = json.Marshal(AdaptScenarioPublicationDto(models.ScenarioPublication{
		PublishedBy: &models.UserRef{UserId: "user_id", Name: "Jane Doe"},
	}))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"published_by":{"user_id":"user_id","name":"Jane Doe"}`)
}
