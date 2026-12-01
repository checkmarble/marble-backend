package dto

import (
	"encoding/json"
	"testing"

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
