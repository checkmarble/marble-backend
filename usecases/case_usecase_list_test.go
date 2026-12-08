package usecases

import (
	"context"
	"slices"
	"testing"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/inboxes"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestListCases_ForwardsTypeFilterToRepository(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	inboxId := uuid.New()

	tx := new(mocks.Transaction)
	transactionFactory := &mocks.TransactionFactory{TxMock: tx}
	transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)

	inbox := models.Inbox{Id: inboxId, OrganizationId: orgId}
	security := new(mocks.EnforceSecurity)
	security.On("ReadInbox", inbox).Return(nil)
	inboxRepository := new(mocks.InboxRepository)
	inboxRepository.On("ListInboxes", ctx, tx, orgId, []uuid.UUID(nil), false).Return([]models.Inbox{inbox}, nil)

	repository := new(mocks.CaseRepository)
	repository.On("ListOrganizationCases", ctx, tx,
		mock.MatchedBy(func(filters models.CaseFilters) bool {
			return slices.Equal(filters.Types, []models.CaseType{models.CaseTypeContinuousScreening})
		}),
		mock.Anything,
	).Return([]models.Case{}, nil)

	usecase := CaseUseCase{
		repository: repository,
		inboxReader: inboxes.InboxReader{
			EnforceSecurity: security,
			InboxRepository: inboxRepository,
			Credentials:     models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN})},
		},
		transactionFactory: transactionFactory,
	}

	_, err := usecase.ListCases(ctx, orgId,
		models.PaginationAndSorting{Limit: 25, Order: models.SortingOrderDesc, Sorting: models.CasesSortingCreatedAt},
		models.CaseFilters{Types: []models.CaseType{models.CaseTypeContinuousScreening}},
	)

	require.NoError(t, err)
	repository.AssertExpectations(t)
}

func TestListScreeningReviewCases_SlicesWholeCasesAtHitLimit(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	inboxId := uuid.New()
	userId := models.UserId(uuid.NewString())
	case1Id := uuid.New()
	case2Id := uuid.New()
	case3Id := uuid.New()
	screening1Id := uuid.New()
	screening2Id := uuid.New()
	match1Id := uuid.New()
	match2Id := uuid.New()

	exec := new(mocks.Executor)
	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(exec)

	inbox := models.Inbox{Id: inboxId, OrganizationId: orgId}
	sec := new(mocks.EnforceSecurity)
	sec.On("ReadInbox", inbox).Return(nil)
	sec.On("ReadOrUpdateCase", mock.Anything, []uuid.UUID{inboxId}).Return(nil)
	inboxRepository := new(mocks.InboxRepository)
	inboxRepository.On("ListInboxes", ctx, exec, orgId, []uuid.UUID(nil), false).Return([]models.Inbox{inbox}, nil)

	fetchedCases := []models.Case{
		{Id: case1Id.String(), OrganizationId: orgId, InboxId: inboxId, Status: models.CasePending, Type: models.CaseTypeContinuousScreening},
		{Id: case2Id.String(), OrganizationId: orgId, InboxId: inboxId, Status: models.CasePending, Type: models.CaseTypeContinuousScreening},
		{Id: case3Id.String(), OrganizationId: orgId, InboxId: inboxId, Status: models.CasePending, Type: models.CaseTypeContinuousScreening},
	}

	repository := new(mocks.CaseRepository)
	repository.On("ListScreeningReviewCases", ctx, exec, mock.Anything, (*models.CaseMetadata)(nil)).
		Return(fetchedCases, nil)
	repository.On("CountContinuousScreeningMatchesByCaseIds", ctx, exec, orgId, []uuid.UUID{case1Id, case2Id, case3Id}).
		Return([]models.ScreeningReviewCaseMatchCounts{
			{CaseId: case1Id.String(), TotalMatches: 2, PendingMatches: 2},
			{CaseId: case2Id.String(), TotalMatches: 3, PendingMatches: 3},
			{CaseId: case3Id.String(), TotalMatches: 4, PendingMatches: 4},
		}, nil)
	// Limit is 4 hits: case1 (2) + case2 (3) = 5 >= 4, so case3 must NOT be loaded.
	repository.On("ListContinuousScreeningsWithMatchesByCaseIds", ctx, exec, orgId, []uuid.UUID{case1Id, case2Id}).
		Return([]models.ContinuousScreeningWithMatches{
			{
				ContinuousScreening: models.ContinuousScreening{Id: screening1Id, OrgId: orgId, CaseId: &case1Id, Status: models.ScreeningStatusInReview},
				Matches:             []models.ContinuousScreeningMatch{{Id: match1Id, ContinuousScreeningId: screening1Id, Status: models.ScreeningMatchStatusPending}},
			},
			{
				ContinuousScreening: models.ContinuousScreening{Id: screening2Id, OrgId: orgId, CaseId: &case2Id, Status: models.ScreeningStatusInReview},
				Matches:             []models.ContinuousScreeningMatch{{Id: match2Id, ContinuousScreeningId: screening2Id, Status: models.ScreeningMatchStatusPending}},
			},
		}, nil)
	repository.On("ListContinuousScreeningMatchCommentsByMatchIds", ctx, exec, []uuid.UUID{match1Id, match2Id}).
		Return([]models.ScreeningMatchComment{
			{Id: uuid.NewString(), MatchId: match1Id.String(), Comment: "check"},
		}, nil)

	usecase := CaseUseCase{
		enforceSecurity: sec,
		repository:      repository,
		inboxReader: inboxes.InboxReader{
			EnforceSecurity: sec,
			InboxRepository: inboxRepository,
			Credentials:     models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN})},
		},
		executorFactory: executorFactory,
	}

	page, err := usecase.ListScreeningReviewCases(ctx, models.ScreeningReviewCasesParams{
		OrganizationId: orgId,
		AssigneeId:     userId,
		Filter:         models.ScreeningReviewFilterToReview,
		Limit:          4,
		MaxCases:       50,
	})

	require.NoError(t, err)
	require.Len(t, page.Cases, 2)
	require.True(t, page.HasNextPage)
	require.NotNil(t, page.NextCursor)
	require.Equal(t, case2Id.String(), *page.NextCursor)
	require.Len(t, page.Cases[0].ContinuousScreenings, 1)
	require.Len(t, page.Cases[0].ContinuousScreenings[0].Matches[0].Comments, 1)
	require.Len(t, page.Cases[1].ContinuousScreenings, 1)
	repository.AssertExpectations(t)
}

func TestListScreeningReviewCases_RejectsCrossOrgOffsetCase(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	otherOrgId := uuid.New()
	inboxId := uuid.New()
	offsetId := uuid.NewString()

	exec := new(mocks.Executor)
	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(exec)

	inbox := models.Inbox{Id: inboxId, OrganizationId: orgId}
	sec := new(mocks.EnforceSecurity)
	sec.On("ReadInbox", inbox).Return(nil)
	inboxRepository := new(mocks.InboxRepository)
	inboxRepository.On("ListInboxes", ctx, exec, orgId, []uuid.UUID(nil), false).Return([]models.Inbox{inbox}, nil)

	repository := new(mocks.CaseRepository)
	repository.On("GetCaseMetadataById", ctx, exec, offsetId).
		Return(models.CaseMetadata{Id: offsetId, OrganizationId: otherOrgId}, nil)

	usecase := CaseUseCase{
		enforceSecurity: sec,
		repository:      repository,
		inboxReader: inboxes.InboxReader{
			EnforceSecurity: sec,
			InboxRepository: inboxRepository,
			Credentials:     models.Credentials{RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN})},
		},
		executorFactory: executorFactory,
	}

	_, err := usecase.ListScreeningReviewCases(ctx, models.ScreeningReviewCasesParams{
		OrganizationId: orgId,
		AssigneeId:     models.UserId(uuid.NewString()),
		Filter:         models.ScreeningReviewFilterToReview,
		OffsetId:       offsetId,
		Limit:          50,
	})

	require.ErrorIs(t, err, models.ForbiddenError)
	repository.AssertExpectations(t)
}
