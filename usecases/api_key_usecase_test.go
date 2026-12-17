package usecases

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
)

type ApiKeyUsecaseTestSuite struct {
	suite.Suite
	enforceSecurity     *mocks.EnforceSecurity
	transaction         *mocks.Executor
	executorFactory     *mocks.ExecutorFactory
	tx                  *mocks.Transaction
	transactionFactory  *mocks.TransactionFactory
	apiKeyRepository    *mocks.ApiKeyRepository
	featureAccessReader *mocks.FeatureAccessReader

	organizationId  uuid.UUID
	repositoryError error
	securityError   error
}

func (suite *ApiKeyUsecaseTestSuite) SetupTest() {
	suite.enforceSecurity = new(mocks.EnforceSecurity)
	suite.apiKeyRepository = new(mocks.ApiKeyRepository)
	suite.featureAccessReader = newRolesFeatureAccessReader(models.Allowed)
	suite.transaction = new(mocks.Executor)
	suite.executorFactory = new(mocks.ExecutorFactory)
	suite.tx = new(mocks.Transaction)
	suite.transactionFactory = &mocks.TransactionFactory{TxMock: suite.tx}

	suite.organizationId = uuid.MustParse("25ab6323-1657-4a52-923a-ef6983fe4532")

	suite.repositoryError = errors.New("some repository error")
	suite.securityError = errors.New("some security error")
}

func (suite *ApiKeyUsecaseTestSuite) makeUsecase() *ApiKeyUseCase {
	return &ApiKeyUseCase{
		apiKeyRepository:    suite.apiKeyRepository,
		enforceSecurity:     suite.enforceSecurity,
		executorFactory:     suite.executorFactory,
		transactionFactory:  suite.transactionFactory,
		featureAccessReader: suite.featureAccessReader,
	}
}

func (suite *ApiKeyUsecaseTestSuite) AssertExpectations() {
	t := suite.T()
	suite.apiKeyRepository.AssertExpectations(t)
	suite.enforceSecurity.AssertExpectations(t)
	suite.executorFactory.AssertExpectations(t)
	suite.transactionFactory.AssertExpectations(t)
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_nominal() {
	ctx := context.Background()
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key", RoleBindings: models.NativeRoleBindings([]models.Role{models.API_CLIENT}),
	}
	suite.transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)
	suite.enforceSecurity.On("GrantRoleBindings", mock.Anything).Return(nil)
	suite.apiKeyRepository.On(
		"CreateApiKey",
		suite.tx,
		mock.AnythingOfType("models.ApiKey"),
	).
		Return(nil)

	createdApiKey, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.NoError(err)
	suite.Equal(64, len(createdApiKey.Key))
	hash := sha256.Sum256([]byte(createdApiKey.Key))
	suite.Equal(createdApiKey.Hash, hash[:])
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_resolves_custom_role_slug() {
	suite.T().Setenv("ENABLE_CUSTOM_ROLES", "all")

	ctx := context.Background()
	slug := models.Role("org/custom.name")
	role := models.RbacRole{
		Id:          uuid.New(),
		OrgId:       suite.organizationId,
		Slug:        string(slug),
		Permissions: []models.Permission{models.CASE_READ_WRITE},
	}
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key",
		RoleBindings:   []models.RoleBinding{{Role: slug}},
	}

	suite.executorFactory.On("NewExecutor").Return(suite.transaction).Once()
	suite.transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)
	suite.apiKeyRepository.
		On("GetRoleBySlug", ctx, suite.transaction, suite.organizationId, slug).
		Return(role, nil)
	suite.enforceSecurity.
		On("GrantRoleBindings", mock.MatchedBy(func(bindings []models.RoleBinding) bool {
			return len(bindings) == 1 && suite.Equal(role.Permissions, bindings[0].Permissions)
		})).
		Return(nil)
	suite.apiKeyRepository.
		On("CreateApiKey", suite.tx, mock.MatchedBy(func(apiKey models.ApiKey) bool {
			binding := apiKey.RoleBindings[0]
			return binding.Role == slug &&
				binding.CustomRoleId != nil && *binding.CustomRoleId == role.Id &&
				suite.Equal(role.Permissions, binding.Permissions)
		})).
		Return(nil)

	createdApiKey, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.NoError(err)
	suite.Equal(slug, createdApiKey.RoleBindings[0].Role)
	suite.Equal(role.Id, *createdApiKey.RoleBindings[0].CustomRoleId)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_bad_parameter() {
	ctx := context.Background()
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key", RoleBindings: models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}
	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)

	_, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.ErrorIs(err, models.BadParameterError)

	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_security_error() {
	ctx := context.Background()
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key", RoleBindings: models.NativeRoleBindings([]models.Role{models.API_CLIENT}),
	}
	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(suite.securityError)

	_, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.ErrorIs(err, suite.securityError)

	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_repository_error() {
	ctx := context.Background()
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key", RoleBindings: models.NativeRoleBindings([]models.Role{models.API_CLIENT}),
	}
	suite.transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)
	suite.enforceSecurity.On("GrantRoleBindings", mock.Anything).Return(nil)
	suite.apiKeyRepository.On("CreateApiKey", suite.tx,
		mock.AnythingOfType("models.ApiKey")).Return(suite.repositoryError)

	_, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.ErrorIs(err, suite.repositoryError)

	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_cannot_grant_custom_role() {
	suite.T().Setenv("ENABLE_CUSTOM_ROLES", "all")

	ctx := context.Background()
	slug := models.Role("org/custom.name")
	role := models.RbacRole{
		Id:          uuid.New(),
		OrgId:       suite.organizationId,
		Slug:        string(slug),
		Permissions: []models.Permission{models.DATA_MODEL_WRITE},
	}
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key",
		RoleBindings:   []models.RoleBinding{{Role: slug}},
	}

	suite.executorFactory.On("NewExecutor").Return(suite.transaction)
	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)
	suite.apiKeyRepository.
		On("GetRoleBySlug", ctx, suite.transaction, suite.organizationId, slug).
		Return(role, nil)
	suite.enforceSecurity.On("GrantRoleBindings", mock.Anything).Return(suite.securityError)

	_, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.ErrorIs(err, suite.securityError)
	suite.apiKeyRepository.AssertNotCalled(suite.T(), "CreateApiKey", mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_rejects_custom_role_without_feature_flag() {
	suite.T().Setenv("ENABLE_CUSTOM_ROLES", "")

	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key",
		RoleBindings:   []models.RoleBinding{{Role: models.Role("org/custom.name")}},
	}

	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)

	_, err := suite.makeUsecase().CreateApiKey(context.Background(), input)

	suite.ErrorIs(err, models.BadParameterError)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) TestCreateApiKey_custom_role_requires_roles_license() {
	ctx := context.Background()
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key",
		RoleBindings:   []models.RoleBinding{{Role: "org/custom.name"}},
	}
	suite.featureAccessReader = newRolesFeatureAccessReader(models.Restricted)

	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)

	_, err := suite.makeUsecase().CreateApiKey(ctx, input)

	suite.ErrorIs(err, models.ForbiddenError)
	suite.apiKeyRepository.AssertNotCalled(suite.T(), "GetRoleBySlug", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.apiKeyRepository.AssertNotCalled(suite.T(), "CreateApiKey", mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreateApiKey_rejects_conditions_without_feature_flag() {
	notAfter := time.Now().Add(time.Hour)
	input := models.CreateApiKeyInput{
		OrganizationId: suite.organizationId,
		Description:    "test key",
		RoleBindings: []models.RoleBinding{{
			Role:       models.API_CLIENT,
			Conditions: models.RoleBindingConditions{NotAfter: &notAfter},
		}},
	}

	suite.enforceSecurity.On("CreateApiKey", suite.organizationId).Return(nil)

	_, err := suite.makeUsecase().CreateApiKey(context.Background(), input)

	suite.ErrorIs(err, models.BadParameterError)
	suite.AssertExpectations()
}

func TestApiKeyUsecase(t *testing.T) {
	suite.Run(t, new(ApiKeyUsecaseTestSuite))
}

func TestCreateOIDCRecoveryKeyBindsTenantInTransaction(t *testing.T) {
	org := uuid.New()
	tenant := uuid.New()
	guard := new(mocks.EnforceSecurity)
	guard.On("CreateApiKey", org).Return(nil)
	guard.On("GrantRoleBindings", mock.Anything).Return(nil)
	guard.On("CheckApiKeyTenant", tenant).Return(nil)
	tx := &mocks.Transaction{}
	factory := &mocks.TransactionFactory{TxMock: tx}
	factory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	repo := new(mocks.ApiKeyRepository)
	orgRepo := new(mocks.OrganizationRepository)
	orgRepo.On("LockOrganizationTenant", mock.Anything, tx, org).Return(tenant, nil)
	repo.On("CreateApiKey", tx, mock.MatchedBy(func(key models.ApiKey) bool {
		return key.OrganizationId == org && len(key.RoleBindings) == 1 &&
			key.RoleBindings[0].Role == models.OIDC_CONFIG_EDITOR && key.RoleBindings[0].TenantId == tenant
	})).Return(nil)
	usecase := ApiKeyUseCase{transactionFactory: factory, enforceSecurity: guard, apiKeyRepository: repo, organizationRepository: orgRepo}

	created, err := usecase.CreateApiKey(t.Context(), models.CreateApiKeyInput{
		OrganizationId: org,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.OIDC_CONFIG_EDITOR}),
	})

	assert := suite.Suite{}
	assert.SetT(t)
	assert.NoError(err)
	assert.NotEmpty(created.Key)
	guard.AssertExpectations(t)
	repo.AssertExpectations(t)
	orgRepo.AssertExpectations(t)
	factory.AssertExpectations(t)
}

func TestCreateOIDCRecoveryKeyRejectsOtherRoles(t *testing.T) {
	org := uuid.New()
	guard := new(mocks.EnforceSecurity)
	guard.On("CreateApiKey", org).Return(nil)
	usecase := ApiKeyUseCase{enforceSecurity: guard, featureAccessReader: newRolesFeatureAccessReader(models.Allowed)}

	_, err := usecase.CreateApiKey(t.Context(), models.CreateApiKeyInput{
		OrganizationId: org,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.OIDC_CONFIG_EDITOR, models.API_CLIENT}),
	})

	if !errors.Is(err, models.BadParameterError) {
		t.Fatalf("expected bad parameter, got %v", err)
	}
}
