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

func (suite *ApiKeyUsecaseTestSuite) Test_CreatePersonalAccessToken_nominal() {
	ctx := context.Background()
	userId := models.UserId("user")
	permissions := []models.Permission{models.MCP_ACCESS, models.SCENARIO_READ}
	suite.transactionFactory.On("Transaction", ctx, mock.Anything).Return(nil)
	suite.enforceSecurity.On("CreatePersonalAccessToken", suite.organizationId, permissions).Return(userId, nil)
	suite.apiKeyRepository.
		On("CreateApiKey", suite.tx, mock.MatchedBy(func(apiKey models.ApiKey) bool {
			return apiKey.UserId != nil && *apiKey.UserId == userId &&
				apiKey.OrganizationId == suite.organizationId &&
				len(apiKey.RoleBindings) == 0 && suite.Equal(permissions, apiKey.Permissions)
		})).
		Return(nil)

	created, err := suite.makeUsecase().CreatePersonalAccessToken(ctx, suite.organizationId, "my token", permissions)

	suite.NoError(err)
	suite.Equal(64, len(created.Key))
	hash := sha256.Sum256([]byte(created.Key))
	suite.Equal(created.Hash, hash[:])
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreatePersonalAccessToken_security_error() {
	permissions := []models.Permission{models.SCENARIO_READ}
	suite.enforceSecurity.On("CreatePersonalAccessToken", suite.organizationId, permissions).
		Return(models.UserId(""), suite.securityError)

	_, err := suite.makeUsecase().CreatePersonalAccessToken(context.Background(), suite.organizationId, "my token", permissions)

	suite.ErrorIs(err, suite.securityError)
	suite.apiKeyRepository.AssertNotCalled(suite.T(), "CreateApiKey", mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_CreatePersonalAccessToken_rejects_invalid_permissions() {
	for name, permissions := range map[string][]models.Permission{
		"none":             nil,
		"unknown":          {"NOT_A_PERMISSION"},
		"platform":         {models.ANY_ORGANIZATION_ID_IN_CONTEXT},
		"duplicate":        {models.SCENARIO_READ, models.SCENARIO_READ},
		"one is not valid": {models.SCENARIO_READ, models.LICENSE_CREATE},
	} {
		suite.Run(name, func() {
			_, err := suite.makeUsecase().CreatePersonalAccessToken(context.Background(), suite.organizationId, "my token", permissions)

			suite.ErrorIs(err, models.BadParameterError)
		})
	}
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_UpdatePersonalAccessToken_only_checks_added_permissions() {
	ctx := context.Background()
	owner := models.UserId("owner")
	token := models.ApiKey{
		Id: "token", OrganizationId: suite.organizationId, UserId: &owner,
		Permissions: []models.Permission{models.MCP_ACCESS, models.SCENARIO_READ},
	}
	updated := []models.Permission{models.SCENARIO_READ, models.CASE_READ_WRITE}

	suite.executorFactory.On("NewExecutor").Return(suite.transaction)
	suite.apiKeyRepository.On("GetApiKeyById", suite.transaction, "token").Return(token, nil)
	suite.enforceSecurity.On("UpdatePersonalAccessToken", token, []models.Permission{models.CASE_READ_WRITE}).Return(nil)
	suite.apiKeyRepository.On("UpdateApiKeyPermissions", suite.transaction, "token", updated).Return(nil)

	result, err := suite.makeUsecase().UpdatePersonalAccessToken(ctx, "token", updated)

	suite.NoError(err)
	suite.Equal(updated, result.Permissions)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_UpdatePersonalAccessToken_security_error() {
	owner := models.UserId("owner")
	token := models.ApiKey{Id: "token", UserId: &owner}

	suite.executorFactory.On("NewExecutor").Return(suite.transaction)
	suite.apiKeyRepository.On("GetApiKeyById", suite.transaction, "token").Return(token, nil)
	suite.enforceSecurity.On("UpdatePersonalAccessToken", token, []models.Permission{models.SCENARIO_READ}).
		Return(suite.securityError)

	_, err := suite.makeUsecase().UpdatePersonalAccessToken(context.Background(), "token", []models.Permission{models.SCENARIO_READ})

	suite.ErrorIs(err, suite.securityError)
	suite.apiKeyRepository.AssertNotCalled(suite.T(), "UpdateApiKeyPermissions", mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *ApiKeyUsecaseTestSuite) Test_ListPersonalAccessTokens_only_returns_own_tokens() {
	ctx := context.Background()
	owner, other := models.UserId("owner"), models.UserId("other")
	own := models.ApiKey{Id: "own", UserId: &owner}
	suite.enforceSecurity.On("ListPersonalAccessTokens", suite.organizationId).Return(owner, nil)
	suite.executorFactory.On("NewExecutor").Return(suite.transaction)
	suite.apiKeyRepository.On("ListApiKeys", suite.transaction, suite.organizationId).Return([]models.ApiKey{
		{Id: "organization key"},
		own,
		{Id: "someone else's", UserId: &other},
	}, nil)

	tokens, err := suite.makeUsecase().ListPersonalAccessTokens(ctx, suite.organizationId)

	suite.NoError(err)
	suite.Equal([]models.ApiKey{own}, tokens)
	suite.AssertExpectations()
}

func TestApiKeyUsecase(t *testing.T) {
	suite.Run(t, new(ApiKeyUsecaseTestSuite))
}
