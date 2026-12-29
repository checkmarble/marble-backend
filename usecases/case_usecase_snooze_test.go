package usecases

import (
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/inboxes"
	"github.com/checkmarble/marble-backend/usecases/security"
)

func TestSnoozeAndUnsnooze_RequireInboxMembership(t *testing.T) {
	// Reaching the repository proves that the access check passed.
	errSnoozeReached := errors.New("snooze reached the repository")

	for _, tt := range []struct {
		name        string
		isMember    bool
		snoozeErr   error
		unsnoozeErr error
	}{
		{name: "member", isMember: true, snoozeErr: errSnoozeReached},
		{name: "not a member", snoozeErr: models.ForbiddenError, unsnoozeErr: models.ForbiddenError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			orgId, userId := uuid.New(), uuid.New()
			inbox := models.Inbox{Id: uuid.New(), OrganizationId: orgId}
			// Not snoozed: Unsnooze has nothing to do, but must still check access.
			c := models.Case{Id: uuid.NewString(), OrganizationId: orgId, InboxId: inbox.Id}
			creds := models.Credentials{
				OrganizationId: orgId,
				ActorIdentity:  models.Identity{UserId: models.UserId(userId.String())},
				RoleBindings:   models.NativeRoleBindings([]models.Role{models.ANALYST}),
			}
			enforceSecurity := security.NewEnforceSecurity(creds)

			var memberships []models.InboxUser
			if tt.isMember {
				memberships = []models.InboxUser{{InboxId: inbox.Id, UserId: userId}}
				inbox.InboxUsers = memberships
			}

			exec, tx := new(mocks.Executor), new(mocks.Transaction)
			executorFactory := new(mocks.ExecutorFactory)
			executorFactory.On("NewExecutor").Return(exec)
			transactionFactory := &mocks.TransactionFactory{TxMock: tx}
			transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)

			inboxRepository := new(mocks.InboxRepository)
			inboxRepository.On("ListInboxUsers", ctx, exec,
				models.InboxUserFilterInput{UserId: creds.ActorIdentity.UserId}).Return(memberships, nil)
			inboxRepository.On("ListInboxes", ctx, exec, orgId, []uuid.UUID{inbox.Id}, false).
				Return([]models.Inbox{inbox}, nil)

			repository := new(mocks.CaseRepository)
			repository.On("GetCaseById", ctx, exec, c.Id).Return(c, nil)
			repository.On("SnoozeCase", ctx, tx, mock.Anything).Return(errSnoozeReached)

			usecase := CaseUseCase{
				enforceSecurity: &security.EnforceSecurityCaseImpl{EnforceSecurity: enforceSecurity, Credentials: creds},
				repository:      repository,
				inboxReader: inboxes.InboxReader{
					EnforceSecurity: security.EnforceSecurityInboxes{EnforceSecurity: enforceSecurity, Credentials: creds},
					InboxRepository: inboxRepository,
					Credentials:     creds,
				},
				executorFactory:    executorFactory,
				transactionFactory: transactionFactory,
			}
			req := models.CaseSnoozeRequest{UserId: creds.ActorIdentity.UserId, CaseId: c.Id}

			assert.ErrorIs(t, usecase.Snooze(ctx, req), tt.snoozeErr)
			assert.ErrorIs(t, usecase.Unsnooze(ctx, req), tt.unsnoozeErr)
		})
	}
}
