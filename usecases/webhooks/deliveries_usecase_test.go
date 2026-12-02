package webhooks

import (
	"context"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

type mockDeliveriesSecurity struct{ mock.Mock }

func (m *mockDeliveriesSecurity) CanAccessWebhookDeliveries(ctx context.Context, organizationId uuid.UUID) error {
	return m.Called(ctx, organizationId).Error(0)
}

type mockDeliveriesRepository struct{ mock.Mock }

func (m *mockDeliveriesRepository) ListWebhookDeliveries(ctx context.Context, exec repositories.Executor, filters models.WebhookDeliveryFilters) ([]models.WebhookDeliveryWithEvent, error) {
	args := m.Called(ctx, exec, filters)
	rows, _ := args.Get(0).([]models.WebhookDeliveryWithEvent)
	return rows, args.Error(1)
}

func (m *mockDeliveriesRepository) GetWebhookDeliveryWithEvent(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookDeliveryWithEvent, error) {
	args := m.Called(ctx, exec, id)
	d, _ := args.Get(0).(models.WebhookDeliveryWithEvent)
	return d, args.Error(1)
}

func (m *mockDeliveriesRepository) GetWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.NewWebhook, error) {
	args := m.Called(ctx, exec, id)
	w, _ := args.Get(0).(models.NewWebhook)
	return w, args.Error(1)
}

func (m *mockDeliveriesRepository) ResetWebhookDeliveryForReplay(ctx context.Context, exec repositories.Executor, id uuid.UUID) (bool, error) {
	args := m.Called(ctx, exec, id)
	return args.Bool(0), args.Error(1)
}

type mockDeliveriesTaskQueue struct{ mock.Mock }

func (m *mockDeliveriesTaskQueue) EnqueueWebhookDeliveryReplay(ctx context.Context, tx repositories.Transaction, organizationId, deliveryId uuid.UUID) error {
	return m.Called(ctx, tx, organizationId, deliveryId).Error(0)
}

type WebhookDeliveriesUsecaseTestSuite struct {
	suite.Suite
	security    *mockDeliveriesSecurity
	repo        *mockDeliveriesRepository
	queue       *mockDeliveriesTaskQueue
	exec        *mocks.Executor
	tx          *mocks.Transaction
	txFactory   *mocks.TransactionFactory
	execFactory *mocks.ExecutorFactory

	orgId      uuid.UUID
	deliveryId uuid.UUID
	webhookId  uuid.UUID
	ctx        context.Context
}

func TestWebhookDeliveriesUsecase(t *testing.T) {
	suite.Run(t, new(WebhookDeliveriesUsecaseTestSuite))
}

func (s *WebhookDeliveriesUsecaseTestSuite) SetupTest() {
	s.security = new(mockDeliveriesSecurity)
	s.repo = new(mockDeliveriesRepository)
	s.queue = new(mockDeliveriesTaskQueue)
	s.exec = new(mocks.Executor)
	s.tx = new(mocks.Transaction)
	s.txFactory = &mocks.TransactionFactory{TxMock: s.tx}
	s.execFactory = new(mocks.ExecutorFactory)
	s.execFactory.On("NewExecutor").Return(s.exec)
	s.orgId = uuid.New()
	s.deliveryId = uuid.New()
	s.webhookId = uuid.New()
	s.ctx = context.Background()
}

func (s *WebhookDeliveriesUsecaseTestSuite) usecase() WebhookDeliveriesUsecase {
	return NewWebhookDeliveriesUsecase(s.security, s.execFactory, s.txFactory, s.repo, s.queue)
}

func (s *WebhookDeliveriesUsecaseTestSuite) delivery(orgId uuid.UUID, status models.WebhookDeliveryStatus) models.WebhookDeliveryWithEvent {
	return models.WebhookDeliveryWithEvent{
		Delivery: models.WebhookDelivery{Id: s.deliveryId, WebhookId: s.webhookId, Status: status},
		Event:    models.WebhookEventV2{Id: uuid.New(), OrganizationId: orgId},
	}
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_List_pagination() {
	rows := make([]models.WebhookDeliveryWithEvent, models.WebhookDeliveriesDefaultLimit+1)
	for i := range rows {
		rows[i] = s.delivery(s.orgId, models.WebhookDeliveryStatusFailed)
	}
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("ListWebhookDeliveries", s.ctx, s.exec, mock.MatchedBy(func(f models.WebhookDeliveryFilters) bool {
		return f.Limit == models.WebhookDeliveriesDefaultLimit+1 && f.OrganizationId == s.orgId
	})).Return(rows, nil)

	res, err := s.usecase().ListWebhookDeliveries(s.ctx, models.WebhookDeliveryFilters{OrganizationId: s.orgId})
	s.Require().NoError(err)
	s.Len(res.Deliveries, models.WebhookDeliveriesDefaultLimit)
	s.True(res.HasNextPage)
	s.repo.AssertExpectations(s.T())
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_List_last_page() {
	rows := []models.WebhookDeliveryWithEvent{s.delivery(s.orgId, models.WebhookDeliveryStatusFailed)}
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("ListWebhookDeliveries", s.ctx, s.exec, mock.Anything).Return(rows, nil)

	res, err := s.usecase().ListWebhookDeliveries(s.ctx, models.WebhookDeliveryFilters{OrganizationId: s.orgId})
	s.Require().NoError(err)
	s.Len(res.Deliveries, 1)
	s.False(res.HasNextPage)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_List_invalid_range() {
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	filters := models.WebhookDeliveryFilters{OrganizationId: s.orgId}
	filters.To = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	filters.From = time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

	_, err := s.usecase().ListWebhookDeliveries(s.ctx, filters)
	s.ErrorIs(err, models.BadParameterError)
	s.repo.AssertNotCalled(s.T(), "ListWebhookDeliveries", mock.Anything, mock.Anything, mock.Anything)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_List_forbidden() {
	secErr := errors.New("forbidden")
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(secErr)

	_, err := s.usecase().ListWebhookDeliveries(s.ctx, models.WebhookDeliveryFilters{OrganizationId: s.orgId})
	s.ErrorIs(err, secErr)
	s.repo.AssertNotCalled(s.T(), "ListWebhookDeliveries", mock.Anything, mock.Anything, mock.Anything)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Get_nominal() {
	d := s.delivery(s.orgId, models.WebhookDeliveryStatusFailed)
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).Return(d, nil)

	res, err := s.usecase().GetWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.Require().NoError(err)
	s.Equal(d, res)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Get_other_org() {
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).
		Return(s.delivery(uuid.New(), models.WebhookDeliveryStatusFailed), nil)

	_, err := s.usecase().GetWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.ErrorIs(err, models.NotFoundError)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Replay_nominal() {
	failed := s.delivery(s.orgId, models.WebhookDeliveryStatusFailed)
	failed.Delivery.NextRetryAt = &time.Time{}
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).Return(failed, nil).Once()
	s.repo.On("GetWebhook", s.ctx, s.exec, s.webhookId).Return(models.NewWebhook{Id: s.webhookId}, nil)
	s.txFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	s.repo.On("ResetWebhookDeliveryForReplay", s.ctx, s.tx, s.deliveryId).Return(true, nil)
	s.queue.On("EnqueueWebhookDeliveryReplay", s.ctx, s.tx, s.orgId, s.deliveryId).Return(nil)

	res, err := s.usecase().ReplayWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.Require().NoError(err)
	s.Equal(models.WebhookDeliveryStatusPending, res.Delivery.Status)
	s.Nil(res.Delivery.NextRetryAt)
	s.repo.AssertNumberOfCalls(s.T(), "GetWebhookDeliveryWithEvent", 1)
	s.repo.AssertExpectations(s.T())
	s.queue.AssertExpectations(s.T())
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Replay_pending() {
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).
		Return(s.delivery(s.orgId, models.WebhookDeliveryStatusPending), nil)
	s.repo.On("GetWebhook", s.ctx, s.exec, s.webhookId).Return(models.NewWebhook{Id: s.webhookId}, nil)

	_, err := s.usecase().ReplayWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.ErrorIs(err, models.ConflictError)
	s.repo.AssertNotCalled(s.T(), "ResetWebhookDeliveryForReplay", mock.Anything, mock.Anything, mock.Anything)
	s.queue.AssertNotCalled(s.T(), "EnqueueWebhookDeliveryReplay", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Replay_concurrent() {
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).
		Return(s.delivery(s.orgId, models.WebhookDeliveryStatusFailed), nil)
	s.repo.On("GetWebhook", s.ctx, s.exec, s.webhookId).Return(models.NewWebhook{Id: s.webhookId}, nil)
	s.txFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)
	s.repo.On("ResetWebhookDeliveryForReplay", s.ctx, s.tx, s.deliveryId).Return(false, nil)

	_, err := s.usecase().ReplayWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.ErrorIs(err, models.ConflictError)
	s.queue.AssertNotCalled(s.T(), "EnqueueWebhookDeliveryReplay", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Replay_endpoint_deleted() {
	s.security.On("CanAccessWebhookDeliveries", s.ctx, s.orgId).Return(nil)
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).
		Return(s.delivery(s.orgId, models.WebhookDeliveryStatusFailed), nil)
	s.repo.On("GetWebhook", s.ctx, s.exec, s.webhookId).Return(nil, models.NotFoundError)

	_, err := s.usecase().ReplayWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.ErrorIs(err, models.UnprocessableEntityError)
	s.repo.AssertNotCalled(s.T(), "ResetWebhookDeliveryForReplay", mock.Anything, mock.Anything, mock.Anything)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Replay_other_org() {
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).
		Return(s.delivery(uuid.New(), models.WebhookDeliveryStatusFailed), nil)

	_, err := s.usecase().ReplayWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.ErrorIs(err, models.NotFoundError)
	s.repo.AssertNotCalled(s.T(), "ResetWebhookDeliveryForReplay", mock.Anything, mock.Anything, mock.Anything)
}

func (s *WebhookDeliveriesUsecaseTestSuite) Test_Replay_event_missing() {
	s.repo.On("GetWebhookDeliveryWithEvent", s.ctx, s.exec, s.deliveryId).Return(nil, models.NotFoundError)

	_, err := s.usecase().ReplayWebhookDelivery(s.ctx, s.orgId, s.deliveryId)
	s.ErrorIs(err, models.NotFoundError)
	s.repo.AssertNotCalled(s.T(), "ResetWebhookDeliveryForReplay", mock.Anything, mock.Anything, mock.Anything)
}
