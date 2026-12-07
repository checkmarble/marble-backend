package dto

import (
	"encoding/json"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/stretchr/testify/require"
)

// Org export marshals ImportOrg, which embeds UpdateOrganizationBodyDto, and import unmarshals it again.
func TestImportOrgOmitsUnsetSessionDurations(t *testing.T) {
	out, err := json.Marshal(ImportOrg{Name: "org"})
	require.NoError(t, err)
	require.NotContains(t, string(out), "session_")

	var back ImportOrg
	require.NoError(t, json.Unmarshal(out, &back))
	require.False(t, back.SessionMaxAgeSeconds.Set)
	require.False(t, back.SessionIdleTimeoutSeconds.Set)
}

func TestImportOrgRoundTripsSessionDurations(t *testing.T) {
	maxAge := 7200
	exported := AdaptImportOrgDto(models.Organization{Name: "org", SessionMaxAgeSeconds: &maxAge})

	out, err := json.Marshal(exported)
	require.NoError(t, err)
	require.Contains(t, string(out), `"session_max_age_seconds":7200`)
	require.Contains(t, string(out), `"session_idle_timeout_seconds":null`)

	var back ImportOrg
	require.NoError(t, json.Unmarshal(out, &back))
	require.True(t, back.SessionMaxAgeSeconds.Valid)
	require.Equal(t, 7200, back.SessionMaxAgeSeconds.Value())
	// An exported NULL resets the imported organization to the instance default.
	require.True(t, back.SessionIdleTimeoutSeconds.Set)
	require.False(t, back.SessionIdleTimeoutSeconds.Valid)
}
