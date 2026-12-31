package usecases

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin/binding"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/checkmarble/marble-backend/dto"
	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/usecases/inboxes"
	"github.com/google/uuid"
)

type InboxUsecaseTestSuite struct {
	suite.Suite
	enforceSecurity    *mocks.EnforceSecurity
	exec               *mocks.Executor
	transaction        *mocks.Transaction
	transactionFactory *mocks.TransactionFactory
	executorFactory    *mocks.ExecutorFactory
	inboxRepository    *mocks.InboxRepository
	userRepository     *mocks.UserRepository
	grantRepository    *mocks.GrantRepository
	credentials        models.Credentials
	adminCredentials   models.Credentials

	organizationId       uuid.UUID
	inboxId              string
	parsedInboxId        uuid.UUID
	inbox                models.Inbox
	adminUserId          string
	parsedAdminUserId    uuid.UUID
	nonAdminUserId       string
	parsedNonAdminUserId uuid.UUID
	repositoryError      error
	securityError        error
	ctx                  context.Context
}

func (suite *InboxUsecaseTestSuite) SetupTest() {
	suite.enforceSecurity = new(mocks.EnforceSecurity)
	suite.inboxRepository = new(mocks.InboxRepository)
	suite.userRepository = new(mocks.UserRepository)
	suite.grantRepository = new(mocks.GrantRepository)
	suite.exec = new(mocks.Executor)
	suite.transaction = new(mocks.Transaction)
	suite.transactionFactory = &mocks.TransactionFactory{TxMock: suite.transaction}
	suite.executorFactory = new(mocks.ExecutorFactory)

	suite.organizationId = uuid.MustParse("25ab6323-1657-4a52-923a-ef6983fe4532")
	suite.inboxId = "0ae6fda7-f7b3-4218-9fc3-4efa329432a7"
	var err error
	suite.parsedInboxId, err = uuid.Parse(suite.inboxId)
	if err != nil {
		panic("failed to parse test inboxId: " + err.Error())
	}
	// Use valid UUID strings for user IDs that will be parsed
	suite.adminUserId = "a0000000-0000-0000-0000-000000000001"
	suite.parsedAdminUserId, err = uuid.Parse(suite.adminUserId)
	if err != nil {
		panic("failed to parse test adminUserId: " + err.Error())
	}
	suite.nonAdminUserId = "a0000000-0000-0000-0000-000000000002"
	suite.parsedNonAdminUserId, err = uuid.Parse(suite.nonAdminUserId)
	if err != nil {
		panic("failed to parse test nonAdminUserId: " + err.Error())
	}
	suite.inbox = models.Inbox{
		Id:             suite.parsedInboxId, // Use parsed UUID
		OrganizationId: suite.organizationId,
		Name:           "test inbox",
	}
	suite.credentials = models.Credentials{
		ActorIdentity: models.Identity{
			UserId: models.UserId(suite.nonAdminUserId),
		},
		OrganizationId: suite.organizationId,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.BUILDER}),
	}
	suite.adminCredentials = models.Credentials{
		ActorIdentity: models.Identity{
			UserId: models.UserId(suite.adminUserId),
		},
		OrganizationId: suite.organizationId,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}
	suite.repositoryError = errors.New("some repository error")
	suite.securityError = errors.New("some security error")
	suite.ctx = context.Background()
}

func (suite *InboxUsecaseTestSuite) makeUsecase() *InboxUsecase {
	return &InboxUsecase{
		enforceSecurity:    suite.enforceSecurity,
		inboxRepository:    suite.inboxRepository,
		userRepository:     suite.userRepository,
		credentials:        suite.credentials,
		transactionFactory: suite.transactionFactory,
		executorFactory:    suite.executorFactory,
		inboxUsers: inboxes.InboxUsers{
			EnforceSecurity:     suite.enforceSecurity,
			InboxUserRepository: suite.inboxRepository,
			Credentials:         suite.credentials,
			TransactionFactory:  suite.transactionFactory,
			ExecutorFactory:     suite.executorFactory,
			UserRepository:      suite.userRepository,
			GrantRepository:     suite.grantRepository,
		},
	}
}

func (suite *InboxUsecaseTestSuite) makeUsecaseAdmin() *InboxUsecase {
	return &InboxUsecase{
		enforceSecurity:    suite.enforceSecurity,
		inboxRepository:    suite.inboxRepository,
		userRepository:     suite.userRepository,
		credentials:        suite.adminCredentials,
		transactionFactory: suite.transactionFactory,
		executorFactory:    suite.executorFactory,
		inboxUsers: inboxes.InboxUsers{
			EnforceSecurity:     suite.enforceSecurity,
			InboxUserRepository: suite.inboxRepository,
			Credentials:         suite.credentials,
			TransactionFactory:  suite.transactionFactory,
			ExecutorFactory:     suite.executorFactory,
			UserRepository:      suite.userRepository,
			GrantRepository:     suite.grantRepository,
		},
	}
}

func (suite *InboxUsecaseTestSuite) AssertExpectations() {
	t := suite.T()
	suite.enforceSecurity.AssertExpectations(t)
	suite.inboxRepository.AssertExpectations(t)
	suite.userRepository.AssertExpectations(t)
	suite.grantRepository.AssertExpectations(t)
	suite.exec.AssertExpectations(t)
	suite.transaction.AssertExpectations(t)
}

func (suite *InboxUsecaseTestSuite) Test_CreateInbox_nominal() {
	input := models.CreateInboxInput{Name: "test inbox", OrganizationId: suite.organizationId}
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateInbox", suite.organizationId).Return(nil)
	suite.inboxRepository.On("CreateInbox", suite.ctx, suite.transaction, input,
		mock.AnythingOfType("uuid.UUID")).Return(nil)
	suite.inboxRepository.On("GetInboxById", suite.ctx, suite.transaction,
		mock.AnythingOfType("uuid.UUID")).Return(suite.inbox, nil)

	inbox, err := suite.makeUsecaseAdmin().CreateInbox(suite.ctx, input)

	t := suite.T()
	assert.NoError(t, err)
	assert.Equal(t, suite.inbox, inbox)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_CreateInbox_security_error() {
	input := models.CreateInboxInput{Name: "test inbox", OrganizationId: suite.organizationId}
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateInbox", suite.organizationId).Return(suite.securityError)

	_, err := suite.makeUsecase().CreateInbox(suite.ctx, input)

	t := suite.T()
	assert.ErrorIs(t, err, suite.securityError)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_CreateInbox_repository_error() {
	input := models.CreateInboxInput{Name: "test inbox", OrganizationId: suite.organizationId}
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateInbox", suite.organizationId).Return(nil)
	suite.inboxRepository.On("CreateInbox", suite.ctx, suite.transaction, input,
		mock.AnythingOfType("uuid.UUID")).Return(suite.repositoryError)

	_, err := suite.makeUsecaseAdmin().CreateInbox(suite.ctx, input)

	t := suite.T()
	assert.ErrorIs(t, err, suite.repositoryError)

	suite.AssertExpectations()
}

// Binds the request body like the handler does: the binding decides whether an absent SLA differs from a null one.
func (suite *InboxUsecaseTestSuite) Test_UpdateInbox_sla() {
	for _, tt := range []struct {
		name    string
		body    string
		wantSla pure_utils.Null[int]
		wantErr error
	}{
		{name: "absent is left unset", body: `{}`},
		{name: "null clears it", body: `{"sla": null}`, wantSla: pure_utils.NullFromPtr[int](nil)},
		{name: "one is the minimum", body: `{"sla": 1}`, wantSla: pure_utils.NullFrom(1)},
		{name: "zero is rejected", body: `{"sla": 0}`, wantErr: models.BadParameterError},
		{name: "negative is rejected", body: `{"sla": -1}`, wantErr: models.BadParameterError},
	} {
		suite.Run(tt.name, func() {
			suite.SetupTest()
			suite.inbox.Status = models.InboxStatusActive
			suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
			suite.enforceSecurity.On("UpdateInbox", suite.inbox).Return(nil)
			suite.inboxRepository.On("GetInboxById", suite.ctx, suite.transaction, suite.parsedInboxId).
				Return(suite.inbox, nil)
			if tt.wantErr == nil {
				suite.inboxRepository.On("UpdateInbox", suite.transaction, suite.parsedInboxId,
					models.UpdateInboxInput{Sla: tt.wantSla}).Return(nil)
			}

			var body dto.UpdateInboxInput
			suite.Require().NoError(binding.JSON.BindBody([]byte(tt.body), &body))
			_, err := suite.makeUsecaseAdmin().UpdateInbox(suite.ctx, suite.parsedInboxId, dto.AdaptUpdateInboxInput(body))

			suite.Require().ErrorIs(err, tt.wantErr)
			suite.AssertExpectations()
		})
	}
}

func (suite *InboxUsecaseTestSuite) Test_GetInboxUserById_nominal() {
	inboxUser := models.InboxUser{
		InboxId: suite.parsedInboxId,
		UserId:  suite.parsedNonAdminUserId,
	}
	parsedTestInboxUserId := uuid.MustParse("00000000-0000-0000-0000-000000000000")

	suite.executorFactory.On("NewExecutor").Once().Return(suite.transaction)
	suite.inboxRepository.On("GetInboxUserById", suite.ctx, suite.transaction,
		parsedTestInboxUserId).Return(inboxUser, nil)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		OrganizationId: suite.organizationId,
		UserId:         models.UserId(suite.nonAdminUserId),
	}).Return([]models.InboxUser{inboxUser}, nil)
	suite.enforceSecurity.On("ReadInboxUser", inboxUser,
		mock.AnythingOfType("[]models.InboxUser")).Return(nil)

	result, err := suite.makeUsecase().GetInboxUserById(context.Background(), parsedTestInboxUserId)

	t := suite.T()
	assert.NoError(t, err)
	assert.Equal(t, inboxUser, result)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_GetInboxUserById_security_error() {
	inboxUser := models.InboxUser{
		InboxId: suite.parsedInboxId,
		UserId:  suite.parsedNonAdminUserId,
	}
	parsedTestInboxUserId := uuid.MustParse("00000000-0000-0000-0000-000000000000")

	suite.executorFactory.On("NewExecutor").Once().Return(suite.transaction)
	suite.inboxRepository.On("GetInboxUserById", suite.ctx, suite.transaction,
		parsedTestInboxUserId).Return(inboxUser, nil)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		OrganizationId: suite.organizationId,
		UserId:         models.UserId(suite.nonAdminUserId),
	}).Return([]models.InboxUser{inboxUser}, nil)
	suite.enforceSecurity.On("ReadInboxUser", inboxUser, []models.InboxUser{inboxUser}).Return(suite.securityError)

	_, err := suite.makeUsecase().GetInboxUserById(context.Background(), parsedTestInboxUserId)

	t := suite.T()
	assert.ErrorIs(t, err, suite.securityError)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_ListInboxUsers_nominal() {
	inboxUser := models.InboxUser{
		InboxId: suite.parsedInboxId,
		UserId:  suite.parsedNonAdminUserId,
	}
	suite.executorFactory.On("NewExecutor").Once().Return(suite.transaction)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		InboxId: suite.parsedInboxId,
	}).Return([]models.InboxUser{inboxUser}, nil)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		OrganizationId: suite.organizationId,
		UserId:         models.UserId(suite.nonAdminUserId),
	}).Return([]models.InboxUser{inboxUser}, nil)
	suite.enforceSecurity.On("ReadInboxUser", inboxUser, []models.InboxUser{inboxUser}).Return(nil)

	result, err := suite.makeUsecase().ListInboxUsers(context.Background(), suite.parsedInboxId)

	t := suite.T()
	assert.NoError(t, err)
	assert.Equal(t, []models.InboxUser{inboxUser}, result)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_ListAllInboxUsers_admin_scoped_to_organization() {
	inboxUser := models.InboxUser{
		InboxId: suite.parsedInboxId,
		UserId:  suite.parsedNonAdminUserId,
	}
	suite.executorFactory.On("NewExecutor").Once().Return(suite.transaction)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		OrganizationId: suite.organizationId,
	}).Return([]models.InboxUser{inboxUser}, nil)

	usecase := inboxes.InboxUsers{
		InboxUserRepository: suite.inboxRepository,
		Credentials:         suite.adminCredentials,
		ExecutorFactory:     suite.executorFactory,
	}

	result, err := usecase.ListAllInboxUsers(suite.ctx)

	t := suite.T()
	assert.NoError(t, err)
	assert.Equal(t, []models.InboxUser{inboxUser}, result)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_CreateInboxUser_nominal_non_admin() {
	inboxUser := models.InboxUser{
		InboxId: suite.parsedInboxId,
		UserId:  suite.parsedNonAdminUserId, Role: models.InboxUserRoleAdmin,
	}
	input := models.CreateInboxUserInput{
		InboxId: suite.parsedInboxId,
		UserId:  suite.parsedNonAdminUserId, Role: models.InboxUserRoleAdmin,
	}

	targetUser := models.User{
		OrganizationId: uuid.New(),
		UserId:         models.UserId(suite.nonAdminUserId),
	}
	targetInbox := models.Inbox{OrganizationId: suite.organizationId, Id: suite.parsedInboxId}
	targetGrants := []models.Grant{{OrganizationId: suite.organizationId}}
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateInboxUser", input,
		mock.AnythingOfType("[]models.InboxUser"), targetInbox, targetGrants).Return(nil)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		OrganizationId: suite.organizationId,
		UserId:         models.UserId(suite.nonAdminUserId),
	}).Return([]models.InboxUser{inboxUser}, nil)
	suite.inboxRepository.On("GetInboxById", suite.ctx, suite.transaction, suite.parsedInboxId).Return(
		targetInbox, nil).Return(targetInbox, nil)
	suite.inboxRepository.On("CreateInboxUser", suite.ctx, suite.transaction, input,
		mock.AnythingOfType("uuid.UUID")).Return(nil)
	suite.inboxRepository.On("GetInboxUserById", suite.ctx, suite.transaction,
		mock.AnythingOfType("uuid.UUID")).Return(inboxUser, nil)
	suite.userRepository.On("UserById", suite.ctx, suite.transaction, suite.nonAdminUserId).Return(
		targetUser, nil)
	suite.grantRepository.On("ListOrganizationGrantsByUser", suite.ctx, suite.transaction, []string{suite.nonAdminUserId}).
		Return(map[string][]models.Grant{suite.nonAdminUserId: targetGrants}, nil)

	newInboxUser, err := suite.makeUsecase().CreateInboxUser(suite.ctx, input)

	t := suite.T()
	assert.NoError(t, err)
	assert.Equal(t, newInboxUser, inboxUser)

	suite.AssertExpectations()
}

func (suite *InboxUsecaseTestSuite) Test_CreateInboxUser_requires_active_organization_grant() {
	input := models.CreateInboxUserInput{InboxId: suite.parsedInboxId, UserId: suite.parsedNonAdminUserId}
	targetUser := models.User{UserId: models.UserId(suite.nonAdminUserId), OrganizationId: suite.organizationId}
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.inboxRepository.On("ListInboxUsers", suite.ctx, suite.transaction, models.InboxUserFilterInput{
		OrganizationId: suite.organizationId,
		UserId:         models.UserId(suite.nonAdminUserId),
	}).Return([]models.InboxUser{}, nil)
	suite.userRepository.On("UserById", suite.ctx, suite.transaction, suite.nonAdminUserId).Return(targetUser, nil)
	suite.inboxRepository.On("GetInboxById", suite.ctx, suite.transaction, suite.parsedInboxId).Return(suite.inbox, nil)
	targetGrants := []models.Grant{{OrganizationId: uuid.New()}}
	suite.enforceSecurity.On("CreateInboxUser", input, []models.InboxUser{}, suite.inbox, targetGrants).Return(models.ForbiddenError)
	suite.grantRepository.On("ListOrganizationGrantsByUser", suite.ctx, suite.transaction, []string{suite.nonAdminUserId}).
		Return(map[string][]models.Grant{suite.nonAdminUserId: targetGrants}, nil)

	_, err := suite.makeUsecase().CreateInboxUser(suite.ctx, input)

	assert.ErrorIs(suite.T(), err, models.ForbiddenError)
	suite.inboxRepository.AssertNotCalled(suite.T(), "CreateInboxUser", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func TestInboxUsecase(t *testing.T) {
	suite.Run(t, new(InboxUsecaseTestSuite))
}
