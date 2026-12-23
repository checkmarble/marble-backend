package inboxes

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/usecases/security"
)

// An API key has no user ID, so it is never a member of an inbox. Without the
// INBOX_EDITOR permission, it must not have access to any inbox user.
func Test_InboxUsers_api_key_is_not_an_inbox_member(t *testing.T) {
	ctx := context.Background()
	orgId := uuid.New()
	targetUserId := uuid.New()
	inbox := models.Inbox{Id: uuid.New(), OrganizationId: orgId}
	inboxAdmin := models.InboxUser{
		Id:             uuid.New(),
		InboxId:        inbox.Id,
		OrganizationId: orgId,
		UserId:         targetUserId,
		Role:           models.InboxUserRoleAdmin,
	}

	calls := map[string]func(usecase InboxUsers) error{
		"get": func(usecase InboxUsers) error {
			_, err := usecase.GetInboxUserById(ctx, inboxAdmin.Id)
			return err
		},
		"list": func(usecase InboxUsers) error {
			_, err := usecase.ListInboxUsers(ctx, inbox.Id)
			return err
		},
		"create": func(usecase InboxUsers) error {
			_, err := usecase.CreateInboxUser(ctx, models.CreateInboxUserInput{InboxId: inbox.Id, UserId: targetUserId})
			return err
		},
		"update": func(usecase InboxUsers) error {
			_, err := usecase.UpdateInboxUser(ctx, inboxAdmin.Id, nil, nil)
			return err
		},
		"delete": func(usecase InboxUsers) error {
			return usecase.DeleteInboxUser(ctx, inboxAdmin.Id)
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			creds := models.Credentials{
				ActorIdentity:  models.Identity{ApiKeyId: uuid.NewString()},
				OrganizationId: orgId,
				RoleBindings: []models.RoleBinding{{
					Role:        "org/limited",
					Permissions: []models.Permission{models.DECISION_READ},
				}},
			}

			tx := new(mocks.Transaction)
			transactionFactory := &mocks.TransactionFactory{TxMock: tx}
			transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)
			executorFactory := new(mocks.ExecutorFactory)
			executorFactory.On("NewExecutor").Return(tx)
			userRepository := new(mocks.UserRepository)
			userRepository.On("UserById", ctx, tx, targetUserId.String()).Return(models.User{}, nil)
			grantRepository := new(mocks.GrantRepository)
			grantRepository.On("ListOrganizationGrantsByUser", ctx, tx, []string{targetUserId.String()}).
				Return(map[string][]models.Grant{targetUserId.String(): {{OrganizationId: orgId}}}, nil)

			// As the real repository does, an empty user ID filters nothing.
			repository := new(mocks.InboxRepository)
			repository.On("ListInboxUsers", ctx, tx, mock.Anything).Return([]models.InboxUser{inboxAdmin}, nil)
			repository.On("GetInboxUserById", ctx, tx, mock.Anything).Return(inboxAdmin, nil)
			repository.On("GetInboxById", ctx, tx, inbox.Id).Return(inbox, nil)
			repository.On("CreateInboxUser", ctx, tx, mock.Anything, mock.Anything).Return(nil)
			repository.On("UpdateInboxUser", ctx, tx, mock.Anything, mock.Anything, mock.Anything).Return(nil)
			repository.On("DeleteInboxUser", ctx, tx, mock.Anything).Return(nil)

			err := call(InboxUsers{
				TransactionFactory: transactionFactory,
				ExecutorFactory:    executorFactory,
				EnforceSecurity: security.EnforceSecurityInboxes{
					EnforceSecurity: security.NewEnforceSecurity(creds),
					Credentials:     creds,
				},
				InboxUserRepository: repository,
				UserRepository:      userRepository,
				GrantRepository:     grantRepository,
				Credentials:         creds,
			})

			assert.ErrorIs(t, err, models.ForbiddenError)
		})
	}
}
