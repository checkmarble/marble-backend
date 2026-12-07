package webhooks

import (
	"context"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
)

// Mock for enforceSecurityWebhook interface
type mockEnforceSecurityWebhook struct {
	mock.Mock
}

func (m *mockEnforceSecurityWebhook) CanCreateWebhook(ctx context.Context, organizationId uuid.UUID) error {
	args := m.Called(ctx, organizationId)
	return args.Error(0)
}

func (m *mockEnforceSecurityWebhook) CanReadWebhook(ctx context.Context, webhook models.Webhook) error {
	args := m.Called(ctx, webhook)
	return args.Error(0)
}

func (m *mockEnforceSecurityWebhook) CanModifyWebhook(ctx context.Context, webhook models.Webhook) error {
	args := m.Called(ctx, webhook)
	return args.Error(0)
}

func (m *mockEnforceSecurityWebhook) CanReadWebhookDeliveries(ctx context.Context, organizationId uuid.UUID) error {
	args := m.Called(ctx, organizationId)
	return args.Error(0)
}

type WebhooksUsecaseTestSuite struct {
	suite.Suite
	enforceSecurity    *mockEnforceSecurityWebhook
	exec               *mocks.Executor
	transaction        *mocks.Transaction
	transactionFactory *mocks.TransactionFactory
	executorFactory    *mocks.ExecutorFactory
	webhookRepository  *mocks.WebhooksRepository

	organizationId  uuid.UUID
	webhookId       uuid.UUID
	secretId        uuid.UUID
	repositoryError error
	securityError   error
	ctx             context.Context
}

func (suite *WebhooksUsecaseTestSuite) SetupTest() {
	suite.enforceSecurity = new(mockEnforceSecurityWebhook)
	suite.webhookRepository = new(mocks.WebhooksRepository)
	suite.exec = new(mocks.Executor)
	suite.transaction = new(mocks.Transaction)
	suite.transactionFactory = &mocks.TransactionFactory{TxMock: suite.transaction}
	suite.executorFactory = new(mocks.ExecutorFactory)

	suite.organizationId = uuid.MustParse("25ab6323-1657-4a52-923a-ef6983fe4532")
	suite.webhookId = pure_utils.NewId()
	suite.secretId = pure_utils.NewId()

	suite.repositoryError = errors.New("some repository error")
	suite.securityError = errors.New("some security error")
	suite.ctx = context.Background()
}

func (suite *WebhooksUsecaseTestSuite) makeUsecase() WebhooksUsecase {
	return WebhooksUsecase{
		enforceSecurity:    suite.enforceSecurity,
		executorFactory:    suite.executorFactory,
		transactionFactory: suite.transactionFactory,
		webhookRepository:  suite.webhookRepository,
	}
}

func (suite *WebhooksUsecaseTestSuite) AssertExpectations() {
	t := suite.T()
	suite.enforceSecurity.AssertExpectations(t)
	suite.webhookRepository.AssertExpectations(t)
	suite.exec.AssertExpectations(t)
	suite.transaction.AssertExpectations(t)
}

// CreateWebhookSecret tests

func (suite *WebhooksUsecaseTestSuite) Test_CreateWebhookSecret_nominal() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.webhookRepository.On("AddWebhookSecret", suite.ctx, suite.transaction,
		mock.AnythingOfType("models.NewWebhookSecret")).Return(nil)

	secret, err := suite.makeUsecase().CreateWebhookSecret(suite.ctx, suite.webhookId, nil)

	t := suite.T()
	assert.NoError(t, err)
	assert.NotEmpty(t, secret.Value)
	assert.NotEmpty(t, secret.Uid)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_CreateWebhookSecret_with_expiration() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.transactionFactory.On("Transaction", suite.ctx, mock.Anything).Return(nil)
	suite.webhookRepository.On("ExpireWebhookSecrets", suite.ctx, suite.transaction,
		suite.webhookId, mock.AnythingOfType("time.Time")).Return(nil)
	suite.webhookRepository.On("AddWebhookSecret", suite.ctx, suite.transaction,
		mock.AnythingOfType("models.NewWebhookSecret")).Return(nil)

	expireDays := 7
	secret, err := suite.makeUsecase().CreateWebhookSecret(suite.ctx, suite.webhookId, &expireDays)

	t := suite.T()
	assert.NoError(t, err)
	assert.NotEmpty(t, secret.Value)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_CreateWebhookSecret_webhook_not_found() {
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).
		Return(models.NewWebhook{}, models.NotFoundError)

	_, err := suite.makeUsecase().CreateWebhookSecret(suite.ctx, suite.webhookId, nil)

	t := suite.T()
	assert.ErrorIs(t, err, models.NotFoundError)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_CreateWebhookSecret_security_error() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx, mock.AnythingOfType("models.Webhook")).
		Return(models.ForbiddenError)

	_, err := suite.makeUsecase().CreateWebhookSecret(suite.ctx, suite.webhookId, nil)

	t := suite.T()
	assert.ErrorIs(t, err, models.ForbiddenError)

	suite.AssertExpectations()
}

// RevokeWebhookSecret tests

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_nominal() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}
	secret := models.NewWebhookSecret{
		Id:        suite.secretId,
		WebhookId: suite.webhookId,
		Value:     "test-secret",
		ExpiresAt: nil, // permanent secret
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.webhookRepository.On("GetWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(secret, nil)
	suite.webhookRepository.On("CountPermanentWebhookSecrets", suite.ctx, suite.exec, suite.webhookId).Return(2, nil)
	suite.webhookRepository.On("RevokeWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(nil)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.NoError(t, err)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_expiring_with_one_permanent() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}
	expiresAt := time.Now().Add(7 * 24 * time.Hour)
	secret := models.NewWebhookSecret{
		Id:        suite.secretId,
		WebhookId: suite.webhookId,
		Value:     "test-secret",
		ExpiresAt: &expiresAt, // expiring secret
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.webhookRepository.On("GetWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(secret, nil)
	suite.webhookRepository.On("CountPermanentWebhookSecrets", suite.ctx, suite.exec, suite.webhookId).Return(1, nil)
	suite.webhookRepository.On("RevokeWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(nil)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.NoError(t, err)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_fails_last_permanent() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}
	secret := models.NewWebhookSecret{
		Id:        suite.secretId,
		WebhookId: suite.webhookId,
		Value:     "test-secret",
		ExpiresAt: nil, // permanent secret
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.webhookRepository.On("GetWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(secret, nil)
	suite.webhookRepository.On("CountPermanentWebhookSecrets", suite.ctx, suite.exec, suite.webhookId).Return(1, nil)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must retain at least one permanent")

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_fails_expiring_with_no_permanent() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}
	expiresAt := time.Now().Add(7 * 24 * time.Hour)
	secret := models.NewWebhookSecret{
		Id:        suite.secretId,
		WebhookId: suite.webhookId,
		Value:     "test-secret",
		ExpiresAt: &expiresAt, // expiring secret
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.webhookRepository.On("GetWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(secret, nil)
	suite.webhookRepository.On("CountPermanentWebhookSecrets", suite.ctx, suite.exec, suite.webhookId).Return(0, nil)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must retain at least one permanent")

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_secret_wrong_webhook() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}
	otherWebhookId := pure_utils.NewId()
	secret := models.NewWebhookSecret{
		Id:        suite.secretId,
		WebhookId: otherWebhookId, // belongs to different webhook
		Value:     "test-secret",
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.webhookRepository.On("GetWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(secret, nil)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.ErrorIs(t, err, models.NotFoundError)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_already_revoked() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}
	revokedAt := time.Now().Add(-time.Hour)
	secret := models.NewWebhookSecret{
		Id:        suite.secretId,
		WebhookId: suite.webhookId,
		Value:     "test-secret",
		RevokedAt: &revokedAt, // already revoked
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx,
		mock.AnythingOfType("models.Webhook")).Return(nil)
	suite.webhookRepository.On("GetWebhookSecret", suite.ctx, suite.exec, suite.secretId).Return(secret, nil)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "already revoked")

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_RevokeWebhookSecret_security_error() {
	webhook := models.NewWebhook{
		Id:             suite.webhookId,
		OrganizationId: suite.organizationId,
		Url:            "https://example.com/webhook",
	}

	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, suite.webhookId).Return(webhook, nil)
	suite.enforceSecurity.On("CanModifyWebhook", suite.ctx, mock.AnythingOfType("models.Webhook")).
		Return(models.ForbiddenError)

	err := suite.makeUsecase().RevokeWebhookSecret(suite.ctx, suite.webhookId, suite.secretId)

	t := suite.T()
	assert.ErrorIs(t, err, models.ForbiddenError)

	suite.AssertExpectations()
}

// newTestDeliveries returns n deliveries with distinct ids, in the order the repository would return them.
func newTestDeliveries(n int) []models.WebhookDelivery {
	deliveries := make([]models.WebhookDelivery, 0, n)
	for i := 0; i < n; i++ {
		deliveries = append(deliveries, models.WebhookDelivery{Id: pure_utils.NewId(), Status: models.WebhookDeliveryStatusSuccess})
	}
	return deliveries
}

func deliveryIdsOf(deliveries []models.WebhookDelivery) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(deliveries))
	for _, d := range deliveries {
		ids = append(ids, d.Id)
	}
	return ids
}

// ListDeliveries tests

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_default_window() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("ListWebhookDeliveries", suite.ctx, suite.exec, suite.organizationId,
		mock.MatchedBy(func(f models.WebhookDeliveryFilters) bool {
			return f.To.Sub(f.From) == 7*24*time.Hour && time.Since(f.To) < time.Minute
		}),
		mock.Anything, 51).Return([]models.WebhookDelivery{}, nil)

	page, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, 0)

	t := suite.T()
	assert.NoError(t, err)
	assert.Empty(t, page.Items)
	assert.False(t, page.HasNextPage)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_default_limit_fetches_limit_plus_one() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("ListWebhookDeliveries", suite.ctx, suite.exec, suite.organizationId,
		mock.Anything, mock.Anything, 51).Return(newTestDeliveries(51), nil)

	page, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, 0)

	t := suite.T()
	assert.NoError(t, err)
	assert.Len(t, page.Items, 50)
	assert.True(t, page.HasNextPage)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_range_over_30_days_rejected() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil).Maybe()
	suite.executorFactory.On("NewExecutor").Return(suite.exec).Maybe()

	to := time.Now()
	filters := models.WebhookDeliveryFilters{From: to.Add(-31 * 24 * time.Hour), To: to}

	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId, filters, nil, 10)

	t := suite.T()
	assert.ErrorIs(t, err, models.BadParameterError)
	suite.webhookRepository.AssertNotCalled(t, "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_from_not_before_to_rejected() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil).Maybe()
	suite.executorFactory.On("NewExecutor").Return(suite.exec).Maybe()

	to := time.Now()
	cases := map[string]time.Time{
		"from equals to": to,
		"from after to":  to.Add(time.Hour),
	}
	for name, from := range cases {
		filters := models.WebhookDeliveryFilters{From: from, To: to}

		_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId, filters, nil, 10)

		assert.ErrorIs(suite.T(), err, models.BadParameterError, name)
	}

	suite.webhookRepository.AssertNotCalled(suite.T(), "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_limit_over_100_rejected() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil).Maybe()
	suite.executorFactory.On("NewExecutor").Return(suite.exec).Maybe()

	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, 101)

	t := suite.T()
	assert.ErrorIs(t, err, models.BadParameterError)
	suite.webhookRepository.AssertNotCalled(t, "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_has_next_page_when_more_rows() {
	rows := newTestDeliveries(3)
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("ListWebhookDeliveries", suite.ctx, suite.exec, suite.organizationId,
		mock.Anything, mock.Anything, 3).Return(rows, nil)

	page, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, 2)

	t := suite.T()
	assert.NoError(t, err)
	assert.True(t, page.HasNextPage)
	assert.Equal(t, deliveryIdsOf(rows[:2]), deliveryIdsOf(page.Items))

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_no_next_page_when_rows_fit() {
	rows := newTestDeliveries(2)
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("ListWebhookDeliveries", suite.ctx, suite.exec, suite.organizationId,
		mock.Anything, mock.Anything, 3).Return(rows, nil)

	page, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, 2)

	t := suite.T()
	assert.NoError(t, err)
	assert.False(t, page.HasNextPage)
	assert.Equal(t, deliveryIdsOf(rows), deliveryIdsOf(page.Items))

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_foreign_webhook_id_forbidden() {
	webhookId := pure_utils.NewId()
	otherOrganizationId := uuid.New()
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, webhookId).
		Return(models.NewWebhook{Id: webhookId, OrganizationId: otherOrganizationId}, nil)

	filters := models.WebhookDeliveryFilters{WebhookId: &webhookId}
	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId, filters, nil, 10)

	t := suite.T()
	assert.ErrorIs(t, err, models.ForbiddenError)
	suite.webhookRepository.AssertNotCalled(t, "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_missing_permission() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).
		Return(suite.securityError)
	suite.executorFactory.On("NewExecutor").Return(suite.exec).Maybe()

	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, 10)

	t := suite.T()
	assert.ErrorIs(t, err, suite.securityError)
	suite.webhookRepository.AssertNotCalled(t, "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)

	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_webhook_not_found() {
	webhookId := pure_utils.NewId()
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, webhookId).
		Return(models.NewWebhook{}, models.NotFoundError)

	filters := models.WebhookDeliveryFilters{WebhookId: &webhookId}
	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId, filters, nil, 10)

	t := suite.T()
	assert.ErrorIs(t, err, models.NotFoundError)
	suite.webhookRepository.AssertNotCalled(t, "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_negative_limit_rejected() {
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec).Maybe()

	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId,
		models.WebhookDeliveryFilters{}, nil, -1)

	t := suite.T()
	assert.ErrorIs(t, err, models.BadParameterError)
	suite.webhookRepository.AssertNotCalled(t, "ListWebhookDeliveries", mock.Anything, mock.Anything,
		mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_ListDeliveries_same_org_webhook_filter() {
	webhookId := pure_utils.NewId()
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhook", suite.ctx, suite.exec, webhookId).
		Return(models.NewWebhook{Id: webhookId, OrganizationId: suite.organizationId}, nil)
	suite.webhookRepository.On("ListWebhookDeliveries", suite.ctx, suite.exec, suite.organizationId,
		mock.MatchedBy(func(f models.WebhookDeliveryFilters) bool {
			return f.WebhookId != nil && *f.WebhookId == webhookId
		}),
		mock.Anything, 11).Return([]models.WebhookDelivery{}, nil)

	filters := models.WebhookDeliveryFilters{WebhookId: &webhookId}
	_, err := suite.makeUsecase().ListDeliveries(suite.ctx, suite.organizationId, filters, nil, 10)

	assert.NoError(suite.T(), err)
	suite.AssertExpectations()
}

// GetDelivery tests

func (suite *WebhooksUsecaseTestSuite) Test_GetDelivery_null_organization_not_found() {
	deliveryId := pure_utils.NewId()
	delivery := models.WebhookDelivery{Id: deliveryId, OrganizationId: nil}
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhookDeliveryWithEvent", suite.ctx, suite.exec, deliveryId).
		Return(delivery, []byte(`{}`), nil)

	_, err := suite.makeUsecase().GetDelivery(suite.ctx, suite.organizationId, deliveryId)

	assert.ErrorIs(suite.T(), err, models.NotFoundError)
	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_GetDelivery_other_organization_forbidden() {
	deliveryId := pure_utils.NewId()
	otherOrganizationId := uuid.New()
	delivery := models.WebhookDelivery{Id: deliveryId, OrganizationId: &otherOrganizationId}
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhookDeliveryWithEvent", suite.ctx, suite.exec, deliveryId).
		Return(delivery, []byte(`{}`), nil)

	_, err := suite.makeUsecase().GetDelivery(suite.ctx, suite.organizationId, deliveryId)

	assert.ErrorIs(suite.T(), err, models.ForbiddenError)
	suite.AssertExpectations()
}

func (suite *WebhooksUsecaseTestSuite) Test_GetDelivery_same_organization() {
	deliveryId := pure_utils.NewId()
	organizationId := suite.organizationId
	delivery := models.WebhookDelivery{Id: deliveryId, OrganizationId: &organizationId}
	eventData := []byte(`{"id":"decision-1"}`)
	suite.enforceSecurity.On("CanReadWebhookDeliveries", suite.ctx, suite.organizationId).Return(nil)
	suite.executorFactory.On("NewExecutor").Return(suite.exec)
	suite.webhookRepository.On("GetWebhookDeliveryWithEvent", suite.ctx, suite.exec, deliveryId).
		Return(delivery, eventData, nil)

	detail, err := suite.makeUsecase().GetDelivery(suite.ctx, suite.organizationId, deliveryId)

	t := suite.T()
	assert.NoError(t, err)
	assert.Equal(t, deliveryId, detail.Delivery.Id)
	assert.Equal(t, eventData, detail.EventData)
	suite.AssertExpectations()
}

func TestWebhooksUsecase(t *testing.T) {
	suite.Run(t, new(WebhooksUsecaseTestSuite))
}
