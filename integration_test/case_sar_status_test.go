package integration

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

func TestListCasesSumsUpSarStatus(t *testing.T) {
	bg := context.Background()
	tenantId, orgId, inboxId, userId := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	roles := models.NativeRoleBindings([]models.Role{models.ADMIN})

	_, err := pgPool.Exec(bg, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantId, tenantId.String())
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)",
		orgId, orgId.String(), tenantId)
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO inboxes (id, name, organization_id) VALUES ($1, 'inbox', $2)", inboxId, orgId)
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO users (id, email, role, organization_id) VALUES ($1, $2, $3, $4)",
		userId, userId.String()+"@example.test", models.LegacyRoleValue(roles), orgId)
	require.NoError(t, err)

	// Each case holds SAR declarations and suspicious activity reports (status, deleted) of the given statuses.
	type report struct {
		status  string
		deleted bool
	}
	scenarios := []struct {
		name         string
		declarations []string
		reports      []report
		expected     *models.CaseSarStatus
	}{
		{name: "no SAR"},
		{name: "pending declaration", declarations: []string{"pending"}, expected: utils.Ptr(models.CaseSarStatusPending)},
		{name: "declaration in review", declarations: []string{"in_review"}, expected: utils.Ptr(models.CaseSarStatusPending)},
		{name: "filed declaration", declarations: []string{"filed"}, expected: utils.Ptr(models.CaseSarStatusFiled)},
		{name: "cancelled declaration", declarations: []string{"cancelled"}, expected: utils.Ptr(models.CaseSarStatusCancelled)},
		{
			name:         "pending declaration after a filed one",
			declarations: []string{"filed", "pending"}, expected: utils.Ptr(models.CaseSarStatusPending),
		},
		{
			name:         "filed declaration and a cancelled one",
			declarations: []string{"cancelled", "filed"}, expected: utils.Ptr(models.CaseSarStatusFiled),
		},
		{name: "pending report", reports: []report{{status: "pending"}}, expected: utils.Ptr(models.CaseSarStatusPending)},
		{name: "completed report", reports: []report{{status: "completed"}}, expected: utils.Ptr(models.CaseSarStatusFiled)},
		{name: "deleted report", reports: []report{{status: "pending", deleted: true}}},
		{
			name:         "cancelled declaration and a completed report",
			declarations: []string{"cancelled"}, reports: []report{{status: "completed"}},
			expected: utils.Ptr(models.CaseSarStatusFiled),
		},
	}

	caseIds := make(map[string]string, len(scenarios))
	for _, s := range scenarios {
		var caseId string
		err = pgPool.QueryRow(bg, `
			INSERT INTO cases (org_id, inbox_id, name, type) VALUES ($1, $2, $3, 'decision') RETURNING id`,
			orgId, inboxId, s.name).Scan(&caseId)
		require.NoError(t, err)
		caseIds[s.name] = caseId

		for _, status := range s.declarations {
			_, err = pgPool.Exec(bg, `
				INSERT INTO sar_declarations (id, organization_id, case_id, format_key, document, status)
				VALUES ($1, $2, $3, 'test', '{}', $4)`,
				uuid.New(), orgId, caseId, status)
			require.NoError(t, err)
		}
		for _, r := range s.reports {
			_, err = pgPool.Exec(bg, `
				INSERT INTO suspicious_activity_reports (case_id, status, created_by, deleted_at)
				VALUES ($1, $2, $3, CASE WHEN $4 THEN now() END)`,
				caseId, r.status, userId, r.deleted)
			require.NoError(t, err)
		}
	}

	creds := models.Credentials{
		ActorIdentity:  models.Identity{UserId: models.UserId(userId.String())},
		OrganizationId: orgId,
		RoleBindings:   roles,
	}
	ctx := context.WithValue(bg, utils.ContextKeyCredentials, creds)
	uc := generateUsecaseWithCreds(testUsecases, creds)
	usecase := uc.NewCaseUseCase()

	page, err := usecase.ListCases(ctx, orgId, models.PaginationAndSorting{
		Limit:   100,
		Order:   models.SortingOrderDesc,
		Sorting: models.CasesSortingCreatedAt,
	}, models.CaseFilters{})
	require.NoError(t, err)
	require.Len(t, page.Cases, len(scenarios))
	listed := make(map[string]*models.CaseSarStatus, len(page.Cases))
	for _, c := range page.Cases {
		listed[c.Id] = c.SarStatus
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			assert.Equal(t, s.expected, listed[caseIds[s.name]], "listed")

			got, err := usecase.GetCase(ctx, caseIds[s.name])
			require.NoError(t, err)
			assert.Equal(t, s.expected, got.SarStatus, "got by id")
		})
	}
}
