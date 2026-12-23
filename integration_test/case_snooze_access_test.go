package integration

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases"
	"github.com/checkmarble/marble-backend/utils"
)

func TestCaseSnoozeRequiresInboxMembership(t *testing.T) {
	bg := context.Background()
	tenantId, orgId, inboxId, caseId := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	memberId, outsiderId := uuid.New(), uuid.New()

	_, err := pgPool.Exec(bg, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantId, tenantId.String())
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)",
		orgId, orgId.String(), tenantId)
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO inboxes (id, name, organization_id) VALUES ($1, 'inbox', $2)", inboxId, orgId)
	require.NoError(t, err)

	analystRoles := models.NativeRoleBindings([]models.Role{models.ANALYST})
	for _, userId := range []uuid.UUID{memberId, outsiderId} {
		_, err = pgPool.Exec(bg, "INSERT INTO users (id, email, role, organization_id) VALUES ($1, $2, $3, $4)",
			userId, userId.String()+"@example.test", models.LegacyRoleValue(analystRoles), orgId)
		require.NoError(t, err)
	}
	_, err = pgPool.Exec(bg, "INSERT INTO inbox_users (inbox_id, user_id) VALUES ($1, $2)", inboxId, memberId)
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO cases (id, org_id, inbox_id, name) VALUES ($1, $2, $3, 'case')",
		caseId, orgId, inboxId)
	require.NoError(t, err)

	as := func(userId uuid.UUID) (context.Context, *usecases.CaseUseCase, models.CaseSnoozeRequest) {
		creds := models.Credentials{
			ActorIdentity:  models.Identity{UserId: models.UserId(userId.String())},
			OrganizationId: orgId,
			RoleBindings:   analystRoles,
		}
		uc := generateUsecaseWithCreds(testUsecases, creds)
		return context.WithValue(bg, utils.ContextKeyCredentials, creds), uc.NewCaseUseCase(), models.CaseSnoozeRequest{
			UserId: creds.ActorIdentity.UserId,
			CaseId: caseId.String(),
			Until:  time.Now().Add(time.Hour),
		}
	}
	memberCtx, member, memberReq := as(memberId)
	outsiderCtx, outsider, outsiderReq := as(outsiderId)

	t.Run("snooze", func(t *testing.T) {
		require.ErrorIs(t, outsider.Snooze(outsiderCtx, outsiderReq), models.ForbiddenError)
		require.NoError(t, member.Snooze(memberCtx, memberReq))
	})

	t.Run("unsnooze", func(t *testing.T) {
		_, err := pgPool.Exec(bg, "UPDATE cases SET snoozed_until = now() + interval '1 hour' WHERE id = $1", caseId)
		require.NoError(t, err)
		require.ErrorIs(t, outsider.Unsnooze(outsiderCtx, outsiderReq), models.ForbiddenError)
		require.NoError(t, member.Unsnooze(memberCtx, memberReq))
	})

	t.Run("unsnooze a case that is not snoozed", func(t *testing.T) {
		_, err := pgPool.Exec(bg, "UPDATE cases SET snoozed_until = NULL WHERE id = $1", caseId)
		require.NoError(t, err)
		require.ErrorIs(t, outsider.Unsnooze(outsiderCtx, outsiderReq), models.ForbiddenError)
	})
}
