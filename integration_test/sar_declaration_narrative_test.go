package integration

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/repositories"
)

// The narrative the Case Agent drafted is stored on the declaration without
// bumping its version, and read back with its timestamp.
func TestSarDeclaration_NarrativeDraft(t *testing.T) {
	ctx := t.Context()
	organizationID, caseID := sarDeclarationTestFixture(t)
	repo := repositories.NewMarbleDbRepository(false, 0)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	declaration := newSarTestDeclaration(organizationID, caseID)
	require.NoError(t, repo.CreateSarDeclaration(ctx, exec, declaration))

	before, err := repo.GetSarDeclaration(ctx, exec, declaration.Id)
	require.NoError(t, err)
	require.Empty(t, before.NarrativeDraft)
	require.Nil(t, before.NarrativeDraftedAt)

	require.NoError(t, repo.UpdateSarDeclarationNarrative(ctx, exec, declaration.Id, "Un récit."))

	after, err := repo.GetSarDeclaration(ctx, exec, declaration.Id)
	require.NoError(t, err)
	require.Equal(t, "Un récit.", after.NarrativeDraft)
	require.NotNil(t, after.NarrativeDraftedAt)
	require.Equal(t, before.Version, after.Version, "the draft does not bump the version")
}
