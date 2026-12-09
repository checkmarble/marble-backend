package integration

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

func TestSarMappingsRepository(t *testing.T) {
	ctx := t.Context()
	orgId, _ := sarDeclarationTestFixture(t)
	repo := repositories.NewMarbleDbRepository(false, 0)
	exec := testUsecases.NewExecutorFactory().NewExecutor()

	got, err := repo.ListSarTableMappings(ctx, exec, orgId)
	require.NoError(t, err)
	assert.Empty(t, got)

	customers := models.SarTableMapping{TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{
		{FieldName: "email", ItemKind: "natural_person", FactPath: "contact_details.email"},
		{FieldName: "iban", ItemKind: "iban_reference", FactPath: "iban"},
	}}
	require.NoError(t, repo.ReplaceSarTableMapping(ctx, exec, orgId, customers))
	require.NoError(t, repo.ReplaceSarTableMapping(ctx, exec, orgId, models.SarTableMapping{TableName: "events"}))

	got, err = repo.ListSarTableMappings(ctx, exec, orgId)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "customers", got[0].TableName)
	assert.Equal(t, customers.Fields, got[0].Fields)
	assert.Equal(t, "events", got[1].TableName)
	assert.Empty(t, got[1].Fields)

	// A replacement drops the fields that are no longer mapped.
	customers.Fields = customers.Fields[:1]
	require.NoError(t, repo.ReplaceSarTableMapping(ctx, exec, orgId, customers))
	got, err = repo.ListSarTableMappings(ctx, exec, orgId)
	require.NoError(t, err)
	assert.Equal(t, customers.Fields, got[0].Fields)

	require.NoError(t, repo.DeleteSarTableMapping(ctx, exec, orgId, "customers"))
	got, err = repo.ListSarTableMappings(ctx, exec, orgId)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "events", got[0].TableName)
}
