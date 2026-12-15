package integration

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/utils"
)

// A continuous screening case closes as a false positive with the user action that ends its last screening
// at no_hit, and only then: a case reopened afterwards stays open.
func TestScreeningCaseClosesWhenAllScreeningsEndAtNoHit(t *testing.T) {
	bg := context.Background()
	tenantId, orgId, inboxId, configId := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	userId := models.UserId(uuid.NewString())

	exec := func(t *testing.T, query string, args ...any) {
		t.Helper()
		_, err := pgPool.Exec(bg, query, args...)
		require.NoError(t, err)
	}
	exec(t, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantId, tenantId.String())
	exec(t, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)", orgId, orgId.String(), tenantId)
	exec(t, "INSERT INTO organization_feature_access (org_id) VALUES ($1)", orgId)
	exec(t, "INSERT INTO inboxes (id, name, organization_id) VALUES ($1, 'inbox', $2)", inboxId, orgId)
	exec(t, "INSERT INTO users (id, email, role, organization_id) VALUES ($1, $2, 1, $3)",
		string(userId), string(userId)+"@example.test", orgId)
	exec(t, `INSERT INTO continuous_screening_configs
		(id, org_id, name, algorithm, datasets, match_threshold, match_limit, inbox_id)
		VALUES ($1, $2, 'config', 'logic-v1', '{}', 70, 10, $3)`, configId, orgId, inboxId)

	creds := models.Credentials{
		ActorIdentity:  models.Identity{UserId: userId},
		OrganizationId: orgId,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}
	ctx := context.WithValue(bg, utils.ContextKeyCredentials, creds)
	uc := generateUsecaseWithCreds(testUsecases, creds)
	cases := uc.NewCaseUseCase()
	screenings := uc.NewContinuousScreeningUsecase()

	type screening struct{ id, matchId uuid.UUID }
	// createCase inserts a case with screenings in review, each with one pending match.
	createCase := func(t *testing.T, count int) (string, []screening) {
		t.Helper()
		caseId := uuid.New()
		exec(t, "INSERT INTO cases (id, org_id, inbox_id, name, type) VALUES ($1, $2, $3, 'case', 'continuous_screening')",
			caseId, orgId, inboxId)
		created := make([]screening, count)
		for i := range created {
			created[i] = screening{id: uuid.New(), matchId: uuid.New()}
			exec(t, `INSERT INTO continuous_screenings
				(id, org_id, continuous_screening_config_id, continuous_screening_config_stable_id, object_type,
				object_id, object_internal_id, case_id, trigger_type, search_input)
				VALUES ($1, $2, $3, $3, 'users', $4, $5, $6, 'object_added', '{}')`,
				created[i].id, orgId, configId, uuid.NewString(), uuid.New(), caseId)
			exec(t, `INSERT INTO continuous_screening_matches
				(id, continuous_screening_id, opensanction_entity_id, payload) VALUES ($1, $2, 'Q1', '{"id": "Q1"}')`,
				created[i].matchId, created[i].id)
		}
		return caseId.String(), created
	}
	review := func(matchId uuid.UUID, status models.ScreeningMatchStatus) error {
		_, err := screenings.UpdateContinuousScreeningMatchStatus(ctx, models.ScreeningMatchUpdate{
			MatchId: matchId.String(), Status: status, ReviewerId: &userId,
		})
		return err
	}
	assertCase := func(t *testing.T, caseId string, status models.CaseStatus, outcome models.CaseOutcome) {
		t.Helper()
		c, err := cases.GetCase(ctx, caseId)
		require.NoError(t, err)
		assert.Equal(t, status, c.Status)
		assert.Equal(t, outcome, c.Outcome)
	}

	// listedCases returns the ids of the user's cases that the screening review page shows under filter.
	listedCases := func(t *testing.T, filter models.ScreeningReviewFilter) []string {
		t.Helper()
		page, err := cases.ListScreeningReviewCases(ctx, models.ScreeningReviewCasesParams{
			OrganizationId: orgId, AssigneeId: userId, InboxIds: []uuid.UUID{inboxId},
			Filter: filter, Limit: 50, MaxCases: 50,
		})
		require.NoError(t, err)
		var ids []string
		for _, c := range page.Cases {
			ids = append(ids, c.Id)
		}
		return ids
	}

	t.Run("last review closes the case, which stays open once reopened", func(t *testing.T) {
		caseId, created := createCase(t, 2)
		exec(t, "UPDATE cases SET assigned_to = $1 WHERE id = $2", string(userId), caseId)

		require.NoError(t, review(created[0].matchId, models.ScreeningMatchStatusNoHit))
		assertCase(t, caseId, models.CaseInvestigating, models.CaseOutcomeUnset)
		assert.Contains(t, listedCases(t, models.ScreeningReviewFilterToReview), caseId)

		require.NoError(t, review(created[1].matchId, models.ScreeningMatchStatusNoHit))
		assertCase(t, caseId, models.CaseClosed, models.CaseFalsePositive)

		c, err := cases.GetCase(ctx, caseId)
		require.NoError(t, err)
		var statuses []string
		for _, event := range c.Events {
			if event.EventType == models.CaseStatusUpdated {
				statuses = append(statuses, event.NewValue)
			}
		}
		assert.Equal(t, []string{string(models.CaseClosed)}, statuses, "the closure is in the case history")

		_, err = cases.UpdateCase(ctx, string(userId), models.UpdateCaseAttributes{
			Id: caseId, Status: models.CaseInvestigating,
		})
		require.NoError(t, err)
		assertCase(t, caseId, models.CaseInvestigating, models.CaseFalsePositive)
		assert.Contains(t, listedCases(t, models.ScreeningReviewFilterAll), caseId)
		assert.NotContains(t, listedCases(t, models.ScreeningReviewFilterToReview), caseId, "nothing is left to review")
	})

	t.Run("dismiss closes the case", func(t *testing.T) {
		caseId, created := createCase(t, 1)
		_, err := screenings.DismissContinuousScreening(ctx, created[0].id, &userId)
		require.NoError(t, err)
		assertCase(t, caseId, models.CaseClosed, models.CaseFalsePositive)
	})

	t.Run("a confirmed hit keeps the case open", func(t *testing.T) {
		caseId, created := createCase(t, 2)
		require.NoError(t, review(created[0].matchId, models.ScreeningMatchStatusConfirmedHit))
		require.NoError(t, review(created[1].matchId, models.ScreeningMatchStatusNoHit))
		assertCase(t, caseId, models.CaseInvestigating, models.CaseOutcomeUnset)
	})

	t.Run("concurrent ends of the last two screenings close the case", func(t *testing.T) {
		for range 10 {
			caseId, created := createCase(t, 2)
			errs := make([]error, len(created))
			var wg sync.WaitGroup
			for i, s := range created {
				wg.Go(func() { _, errs[i] = screenings.DismissContinuousScreening(ctx, s.id, &userId) })
			}
			wg.Wait()
			for _, err := range errs {
				require.NoError(t, err)
			}
			assertCase(t, caseId, models.CaseClosed, models.CaseFalsePositive)
		}
	})
}
