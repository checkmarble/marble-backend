package usecases

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/inboxes"
	"github.com/checkmarble/marble-backend/usecases/security"
)

// newCaseAccessUsecase returns a case usecase with the real access rules, for a user of the
// organization with the given role. The user is a member of the given inboxes.
func newCaseAccessUsecase(userId, orgId uuid.UUID, role models.Role, repository *mocks.CaseRepository,
	memberOf ...models.Inbox,
) CaseUseCase {
	creds := models.Credentials{
		ActorIdentity:  models.Identity{UserId: models.UserId(userId.String())},
		OrganizationId: orgId,
		RoleBindings:   models.NativeRoleBindings([]models.Role{role}),
	}
	enforceSecurity := security.NewEnforceSecurity(creds)

	tx := new(mocks.Transaction)
	transactionFactory := &mocks.TransactionFactory{TxMock: tx}
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(tx)

	inboxRepository := new(mocks.InboxRepository)
	memberships := []models.InboxUser{}
	orgInboxes := []models.Inbox{}
	for _, inbox := range memberOf {
		membership := models.InboxUser{InboxId: inbox.Id, OrganizationId: inbox.OrganizationId, UserId: userId}
		inbox.InboxUsers = []models.InboxUser{membership}
		memberships = append(memberships, membership)
		if inbox.OrganizationId == orgId {
			orgInboxes = append(orgInboxes, inbox)
		}
		inboxRepository.On("GetInboxById", mock.Anything, tx, inbox.Id).Return(inbox, nil)
	}
	inboxRepository.On("ListInboxUsers", mock.Anything, tx, mock.Anything).Return(memberships, nil)
	inboxRepository.On("ListInboxes", mock.Anything, tx, orgId, mock.Anything, false).Return(orgInboxes, nil)

	return CaseUseCase{
		enforceSecurity: &security.EnforceSecurityCaseImpl{EnforceSecurity: enforceSecurity, Credentials: creds},
		repository:      repository,
		inboxReader: inboxes.InboxReader{
			EnforceSecurity: security.EnforceSecurityInboxes{EnforceSecurity: enforceSecurity, Credentials: creds},
			InboxRepository: inboxRepository,
			Credentials:     creds,
			ExecutorFactory: executorFactory,
		},
		transactionFactory: transactionFactory,
		executorFactory:    executorFactory,
	}
}

func TestCaseCannotMoveToInboxOfAnotherOrganization(t *testing.T) {
	userId, orgId, caseId := uuid.New(), uuid.New(), uuid.New()
	inbox := models.Inbox{Id: uuid.New(), OrganizationId: orgId}
	otherOrgInbox := models.Inbox{Id: uuid.New(), OrganizationId: uuid.New()}
	c := models.Case{Id: caseId.String(), OrganizationId: orgId, InboxId: inbox.Id, Status: models.CaseInvestigating}

	moves := map[string]func(ctx context.Context, usecase CaseUseCase) error{
		"update": func(ctx context.Context, usecase CaseUseCase) error {
			_, err := usecase.UpdateCase(ctx, userId.String(),
				models.UpdateCaseAttributes{Id: c.Id, InboxId: &otherOrgInbox.Id})
			return err
		},
		"mass update": func(ctx context.Context, usecase CaseUseCase) error {
			return usecase.MassUpdate(ctx, dto.CaseMassUpdateDto{
				Action:      models.CaseMassUpdateMoveToInbox.String(),
				CaseIds:     []uuid.UUID{caseId},
				MoveToInbox: &dto.CaseMassUpdateMoveToInbox{InboxId: otherOrgInbox.Id},
			})
		},
	}

	// The analyst is a member of both inboxes. The Marble admin has access to all organizations.
	for _, role := range []models.Role{models.ANALYST, models.MARBLE_ADMIN} {
		for name, move := range moves {
			t.Run(role.String()+" "+name, func(t *testing.T) {
				errMoved := errors.New("the case was moved")
				repository := new(mocks.CaseRepository)
				repository.On("GetCaseById", mock.Anything, mock.Anything, c.Id).Return(c, nil)
				repository.On("GetMassCasesByIds", mock.Anything, mock.Anything, []uuid.UUID{caseId}).
					Return([]models.Case{c}, nil)
				repository.On("UpdateCase", mock.Anything, mock.Anything, mock.Anything).Return(errMoved)
				repository.On("CaseMassMoveToInbox", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
					Return([]uuid.UUID{}, errMoved)

				usecase := newCaseAccessUsecase(userId, orgId, role, repository, inbox, otherOrgInbox)

				require.ErrorIs(t, move(t.Context(), usecase), models.ForbiddenError)
			})
		}
	}
}

// The state of a case (closed, assigned...) must not be visible to users without access to it.
func TestCaseActionsCheckAccessBeforeCaseState(t *testing.T) {
	userId, orgId := uuid.New(), uuid.New()
	inbox := models.Inbox{Id: uuid.New(), OrganizationId: orgId}
	assigneeId := models.UserId(uuid.NewString())

	assign := func(ctx context.Context, usecase CaseUseCase, caseId string) error {
		return usecase.AssignCase(ctx, models.CaseAssignementRequest{CaseId: caseId, AssigneeId: &assigneeId})
	}
	unassign := func(ctx context.Context, usecase CaseUseCase, caseId string) error {
		return usecase.UnassignCase(ctx, models.CaseAssignementRequest{CaseId: caseId})
	}
	escalate := func(ctx context.Context, usecase CaseUseCase, caseId string) error {
		return usecase.EscalateCase(ctx, caseId)
	}

	tests := []struct {
		name       string
		status     models.CaseStatus
		assignedTo *models.UserId
		action     func(ctx context.Context, usecase CaseUseCase, caseId string) error
		memberErr  error
	}{
		{"assign a closed case", models.CaseClosed, nil, assign, models.BadParameterError},
		{"assign to the current assignee", models.CasePending, &assigneeId, assign, nil},
		{"unassign a closed case", models.CaseClosed, nil, unassign, models.BadParameterError},
		{"unassign an unassigned case", models.CasePending, nil, unassign, nil},
		{"escalate a closed case", models.CaseClosed, nil, escalate, models.UnprocessableEntityError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := models.Case{
				Id: uuid.NewString(), OrganizationId: orgId, InboxId: inbox.Id,
				Status: tt.status, AssignedTo: tt.assignedTo,
			}
			repository := new(mocks.CaseRepository)
			repository.On("GetCaseById", mock.Anything, mock.Anything, c.Id).Return(c, nil)

			member := newCaseAccessUsecase(userId, orgId, models.ANALYST, repository, inbox)
			require.ErrorIs(t, tt.action(t.Context(), member, c.Id), tt.memberErr)

			outsider := newCaseAccessUsecase(userId, orgId, models.ANALYST, repository)
			require.ErrorIs(t, tt.action(t.Context(), outsider, c.Id), models.ForbiddenError)
		})
	}
}
