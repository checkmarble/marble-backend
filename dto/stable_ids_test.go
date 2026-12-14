package dto

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
)

func TestAdaptRuleDto_stable_rule_id(t *testing.T) {
	rule, err := AdaptRuleDto(models.Rule{StableRuleId: "stable-rule"})
	require.NoError(t, err)

	out, err := json.Marshal(rule)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"stable_rule_id":"stable-rule"`)
	assert.Contains(t, string(out), `"stable_id":"stable-rule"`)
}

func TestAdaptScreeningConfig_stable_screening_config_id(t *testing.T) {
	config, err := AdaptScreeningConfig(models.ScreeningConfig{StableId: "stable-config"})
	require.NoError(t, err)

	out, err := json.Marshal(config)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"stable_screening_config_id":"stable-config"`)
	assert.Contains(t, string(out), `"stable_id":"stable-config"`)
}

// A config created from a request body, such as a duplicated config, must get a new stable id.
func TestAdaptScreeningConfigInputDto_ignores_stable_ids(t *testing.T) {
	input, err := AdaptScreeningConfigInputDto(ScreeningConfig{StableId: "copied", StableScreeningConfigId: "copied"})
	require.NoError(t, err)
	assert.Nil(t, input.StableId)
}
