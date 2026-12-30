package sargen

import (
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/sargen/core"
)

// issuesCarrier is what a refused write must expose: its structured issues.
type issuesCarrier interface {
	error
	SarIssues() []core.Issue
}

// A field write refused by validation exposes its issues
// (path, code, message) instead of one concatenated string.
func TestUpdateFields_RefusalExposesStructuredIssues(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	_, err := uc.UpdateFields(f.Ctx, st.Declaration.Id, st.Declaration.Version, []core.Fill{
		{Path: "declarant.coordonnees.nom", Value: strings.Repeat("x", 5000)},
	})
	require.ErrorIs(t, err, models.BadParameterError)
	assertCleanRefusal(t, err)

	var carrier issuesCarrier
	require.True(t, errors.As(err, &carrier), "the refusal must expose its issues, got %v", err)
	issues := carrier.SarIssues()
	require.Len(t, issues, 1)
	assert.Equal(t, core.Path("declarant.coordonnees.nom"), issues[0].Path)
	assert.NotEmpty(t, issues[0].Code)
	assert.NotEmpty(t, issues[0].Message)
}

// The analysis write is refused the same way (max_length of the analysis).
func TestWriteAnalysis_RefusalExposesStructuredIssues(t *testing.T) {
	uc, f := newTestUsecase(t)
	st := createFresh(t, uc, f)

	_, err := writeAnalysis(f.Ctx, uc, st.Declaration.Id, st.Declaration.Version, strings.Repeat("a", 23001))
	require.ErrorIs(t, err, models.BadParameterError)
	assertCleanRefusal(t, err)

	var carrier issuesCarrier
	require.True(t, errors.As(err, &carrier), "the refusal must expose its issues, got %v", err)
	issues := carrier.SarIssues()
	require.NotEmpty(t, issues)
	assert.Equal(t, core.Path("structured_context.analysis"), issues[0].Path)
}

// assertCleanRefusal: the message of the refusal (what presentSarError writes,
// whatever the transaction wrapped around it) has no transaction wrapper and no
// sentinel suffix, it is what the analyst reads.
func assertCleanRefusal(t *testing.T, err error) {
	t.Helper()
	var carrier issuesCarrier
	require.True(t, errors.As(err, &carrier), "the refusal must expose its issues, got %v", err)
	msg := carrier.Error()
	assert.NotContains(t, msg, "Error executing transaction")
	assert.False(t, strings.HasSuffix(msg, models.BadParameterError.Error()),
		"the message must not end with the sentinel text: %q", msg)
	assert.NotEmpty(t, strings.TrimSpace(msg))
}
