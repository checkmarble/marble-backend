package integration

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

func sarTestFixture(t *testing.T) (uuid.UUID, uuid.UUID) {
	t.Helper()
	ctx := t.Context()
	tenantID, orgID, inboxID, caseID := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	_, err := pgPool.Exec(ctx, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantID, tenantID.String())
	require.NoError(t, err)
	_, err = pgPool.Exec(ctx, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)", orgID, orgID.String(), tenantID)
	require.NoError(t, err)
	_, err = pgPool.Exec(ctx, "INSERT INTO inboxes (id, name, organization_id) VALUES ($1, $2, $3)", inboxID, "sar-inbox-"+inboxID.String(), orgID)
	require.NoError(t, err)

	repo := repositories.NewMarbleDbRepository(false, 0)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	require.NoError(t, repo.CreateCase(ctx, exec, models.CreateCaseAttributes{
		InboxId: inboxID, Name: "sar case", OrganizationId: orgID, Type: models.CaseTypeDecision,
	}, caseID.String()))

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pgPool.Exec(bg, "DELETE FROM sar_declarations WHERE organization_id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM cases WHERE org_id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM inboxes WHERE organization_id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM organizations WHERE id = $1", orgID)
		_, _ = pgPool.Exec(bg, "DELETE FROM tenants WHERE id = $1", tenantID)
	})
	return orgID, caseID
}

func TestSarDeclaration_NarrativeDraft(t *testing.T) {
	ctx := t.Context()
	orgID, caseID := sarTestFixture(t)
	repo := repositories.NewMarbleDbRepository(false, 0)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	declaration := models.SarDeclaration{
		Id: uuid.New(), OrganizationId: orgID, CaseId: caseID,
		FormatKey: "tracfin:FR:1.4.0", Document: []byte(`{}`), Version: 1,
	}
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

func TestSarMappingsRepository(t *testing.T) {
	ctx := t.Context()
	orgID, _ := sarTestFixture(t)
	repo := repositories.NewMarbleDbRepository(false, 0)
	exec := testUsecases.NewExecutorFactory().NewExecutor()

	got, err := repo.ListSarTableMappings(ctx, exec, orgID)
	require.NoError(t, err)
	assert.Empty(t, got)

	customers := models.SarTableMapping{TableName: "customers", ItemKind: "natural_person", Fields: []models.SarFieldMapping{
		{FieldName: "email", ItemKind: "natural_person", FactPath: "contact_details.email"},
		{FieldName: "iban", ItemKind: "iban_reference", FactPath: "iban"},
	}}
	require.NoError(t, repo.ReplaceSarTableMapping(ctx, exec, orgID, customers))
	require.NoError(t, repo.ReplaceSarTableMapping(ctx, exec, orgID, models.SarTableMapping{TableName: "events"}))

	got, err = repo.ListSarTableMappings(ctx, exec, orgID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "customers", got[0].TableName)
	assert.Equal(t, customers.Fields, got[0].Fields)
	assert.Equal(t, "events", got[1].TableName)
	assert.Empty(t, got[1].Fields)

	customers.Fields = customers.Fields[:1]
	require.NoError(t, repo.ReplaceSarTableMapping(ctx, exec, orgID, customers))
	got, err = repo.ListSarTableMappings(ctx, exec, orgID)
	require.NoError(t, err)
	assert.Equal(t, customers.Fields, got[0].Fields)

	require.NoError(t, repo.DeleteSarTableMapping(ctx, exec, orgID, "customers"))
	got, err = repo.ListSarTableMappings(ctx, exec, orgID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "events", got[0].TableName)
}
