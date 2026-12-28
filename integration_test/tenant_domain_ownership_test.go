package integration

import (
	"context"
	"testing"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTenantDomainOwnership(t *testing.T) {
	ctx := t.Context()
	admin := generateUsecaseWithCredForMarbleAdmin(testUsecases)
	users := admin.NewUserUseCase()
	repository := testUsecases.Repositories.MarbleDbRepository
	exec := testUsecases.NewExecutorFactory().NewExecutor()

	tenantId := uuid.New()
	domain := tenantId.String() + ".test"
	createTenantOIDCDiscoveryFixture(t, tenantId, domain, false)

	ownerOrgId, otherOrgId := uuid.New(), uuid.New()
	otherTenantId := uuid.New()
	_, err := pgPool.Exec(ctx, "INSERT INTO tenants (id, name) VALUES ($1, $2)", otherTenantId, otherTenantId.String())
	require.NoError(t, err)
	for orgId, orgTenantId := range map[uuid.UUID]uuid.UUID{ownerOrgId: tenantId, otherOrgId: otherTenantId} {
		_, err := pgPool.Exec(ctx, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)", orgId, orgId.String(), orgTenantId)
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		orgIds := []uuid.UUID{ownerOrgId, otherOrgId}
		for _, query := range []string{
			"DELETE FROM grants WHERE organization_id = ANY($1)",
			"DELETE FROM users WHERE organization_id = ANY($1)",
			"DELETE FROM organizations WHERE id = ANY($1)",
		} {
			_, err := pgPool.Exec(context.Background(), query, orgIds)
			require.NoError(t, err)
		}
		_, err := pgPool.Exec(context.Background(), "DELETE FROM tenants WHERE id = $1", otherTenantId)
		require.NoError(t, err)
	})

	addUser := func(orgId uuid.UUID, email string) (models.User, error) {
		return users.AddUser(ctx, models.CreateUser{
			Email: email, OrganizationId: orgId, RoleBindings: models.NativeRoleBindings([]models.Role{models.VIEWER}),
		})
	}

	_, err = addUser(otherOrgId, "alice@"+domain)
	require.ErrorIs(t, err, models.ConflictError)

	_, err = addUser(ownerOrgId, "alice@"+domain)
	require.NoError(t, err)

	outsider, err := addUser(otherOrgId, pure_utils.NewId().String()+"@unclaimed.test")
	require.NoError(t, err)

	claimedEmail := "bob@" + domain
	_, err = users.UpdateUser(ctx, models.UpdateUser{UserId: string(outsider.UserId), Email: &claimedEmail})
	require.ErrorIs(t, err, models.ConflictError)

	count, err := repository.CountUsersOfDomainOutsideTenant(ctx, exec, tenantId, domain)
	require.NoError(t, err)
	require.Zero(t, count)

	_, err = pgPool.Exec(ctx, "UPDATE users SET email = $1 WHERE id = $2", "Bob@"+domain, outsider.UserId)
	require.NoError(t, err)

	count, err = repository.CountUsersOfDomainOutsideTenant(ctx, exec, tenantId, domain)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}
