package mcp

import (
	"encoding/json"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/models/analytics"
	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnalyticsQueryInputSchemaIsPortable(t *testing.T) {
	raw, err := json.Marshal(analyticsQueryInputSchema)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"null"`)
	assert.NotContains(t, string(raw), `"items":true`)

	resolved, err := analyticsQueryInputSchema.Resolve(nil)
	require.NoError(t, err)
	var args map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
		"scenario_id": "x", "start": "x", "end": "x", "scenario_versions": [1],
		"filters": [{"source": "trigger_object", "field": "a", "op": "in", "values": ["x", 1, true]}]
	}`), &args))
	assert.NoError(t, resolved.Validate(args))
	assert.Error(t, resolved.Validate(map[string]any{
		"scenario_id": "x", "start": "x", "end": "x",
		"filters": []any{map[string]any{"source": "s", "field": "a", "op": "=", "values": []any{map[string]any{}}}},
	}))
}

func TestAnalyticsQueryInputToFilters(t *testing.T) {
	orgId := uuid.New()
	valid := AnalyticsQueryInput{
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

	invalid := map[string]func(AnalyticsQueryInput) AnalyticsQueryInput{
		"bad scenario id": func(i AnalyticsQueryInput) AnalyticsQueryInput { i.ScenarioId = "nope"; return i },
		"bad start":       func(i AnalyticsQueryInput) AnalyticsQueryInput { i.Start = "yesterday"; return i },
		"bad end":         func(i AnalyticsQueryInput) AnalyticsQueryInput { i.End = "tomorrow"; return i },
		"end before start": func(i AnalyticsQueryInput) AnalyticsQueryInput {
			i.Start, i.End = i.End, i.Start
			return i
		},
		"unknown timezone": func(i AnalyticsQueryInput) AnalyticsQueryInput { i.Timezone = "Mars/Base"; return i },
		"unknown operator": func(i AnalyticsQueryInput) AnalyticsQueryInput {
			i.Filters = []analytics.QueryObjectFilter{{Source: models.AnalyticsSourceTriggerObject, Field: "a", Op: "like", Values: []any{"x"}}}
			return i
		},
		"unknown source": func(i AnalyticsQueryInput) AnalyticsQueryInput {
			i.Filters = []analytics.QueryObjectFilter{{Source: "x", Field: "a", Op: analytics.Eq, Values: []any{"x"}}}
			return i
		},
		"object value": func(i AnalyticsQueryInput) AnalyticsQueryInput {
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
