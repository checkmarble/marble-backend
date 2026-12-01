package dto

import (
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/analytics"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMcpAnalyticsQueryInputToFilters(t *testing.T) {
	orgId := uuid.New()
	valid := McpAnalyticsQueryInput{
		ScenarioId: uuid.NewString(),
		Start:      "2026-01-01T00:00:00Z",
		End:        "2026-02-01T00:00:00Z",
	}

	t.Run("defaults timezone to UTC", func(t *testing.T) {
		filters, err := valid.ToFilters(orgId)
		require.NoError(t, err)
		assert.Equal(t, orgId, filters.OrgId)
		assert.Equal(t, "UTC", filters.Timezone.String())
	})

	invalid := map[string]func(McpAnalyticsQueryInput) McpAnalyticsQueryInput{
		"bad scenario id": func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput { i.ScenarioId = "nope"; return i },
		"bad start":       func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput { i.Start = "yesterday"; return i },
		"bad end":         func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput { i.End = "tomorrow"; return i },
		"end before start": func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput {
			i.Start, i.End = i.End, i.Start
			return i
		},
		"unknown timezone": func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput { i.Timezone = "Mars/Base"; return i },
		"unknown operator": func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput {
			i.Filters = []analytics.QueryObjectFilter{{Source: models.AnalyticsSourceTriggerObject, Field: "a", Op: "like", Values: []any{"x"}}}
			return i
		},
		"unknown source": func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput {
			i.Filters = []analytics.QueryObjectFilter{{Source: "x", Field: "a", Op: analytics.Eq, Values: []any{"x"}}}
			return i
		},
		"object value": func(i McpAnalyticsQueryInput) McpAnalyticsQueryInput {
			i.Filters = []analytics.QueryObjectFilter{{Source: models.AnalyticsSourceTriggerObject, Field: "a", Op: analytics.Eq, Values: []any{map[string]any{"a": 1}}}}
			return i
		},
	}

	for name, mutate := range invalid {
		t.Run(name, func(t *testing.T) {
			_, err := mutate(valid).ToFilters(orgId)
			require.Error(t, err)
			assert.True(t, errors.Is(err, models.BadParameterError))
		})
	}
}
