package worker_jobs

import (
	"context"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
	"github.com/checkmarble/marble-backend/utils"
)

type mockWebhookDeliveryRepository struct {
	mock.Mock
}

func (m *mockWebhookDeliveryRepository) GetWebhookDelivery(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookDelivery, error) {
	args := m.Called(ctx, exec, id)
	return args.Get(0).(models.WebhookDelivery), args.Error(1)
}

func (m *mockWebhookDeliveryRepository) GetWebhook(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.NewWebhook, error) {
	args := m.Called(ctx, exec, id)
	return args.Get(0).(models.NewWebhook), args.Error(1)
}

func (m *mockWebhookDeliveryRepository) GetWebhookEventV2(ctx context.Context, exec repositories.Executor, id uuid.UUID) (models.WebhookEventV2, error) {
	args := m.Called(ctx, exec, id)
	return args.Get(0).(models.WebhookEventV2), args.Error(1)
}

func (m *mockWebhookDeliveryRepository) ListActiveWebhookSecrets(ctx context.Context, exec repositories.Executor, webhookId uuid.UUID) ([]models.NewWebhookSecret, error) {
	args := m.Called(ctx, exec, webhookId)
	return args.Get(0).([]models.NewWebhookSecret), args.Error(1)
}

func (m *mockWebhookDeliveryRepository) UpdateWebhookDeliveryResult(ctx context.Context, exec repositories.Executor, id uuid.UUID, result models.WebhookDeliveryResult) error {
	args := m.Called(ctx, exec, id, result)
	return args.Error(0)
}

type mockWebhookDeliveryTaskQueue struct {
	mock.Mock
}

func (m *mockWebhookDeliveryTaskQueue) EnqueueWebhookDeliveryAt(ctx context.Context, tx repositories.Transaction,
	organizationId uuid.UUID, deliveryId uuid.UUID, scheduledAt time.Time,
) error {
	args := m.Called(ctx, tx, organizationId, deliveryId, scheduledAt)
	return args.Error(0)
}

type mockWebhookDeliveryService struct {
	mock.Mock
}

func (m *mockWebhookDeliveryService) SendWebhook(ctx context.Context, webhook models.NewWebhook,
	secrets []models.NewWebhookSecret, event models.WebhookEventV2, delivery models.WebhookDelivery,
) models.WebhookSendResult {
	args := m.Called(ctx, webhook, secrets, event, delivery)
	return args.Get(0).(models.WebhookSendResult)
}

type webhookWorkerFixture struct {
	repo      *mockWebhookDeliveryRepository
	queue     *mockWebhookDeliveryTaskQueue
	service   *mockWebhookDeliveryService
	exec      *mocks.Executor
	tx        *mocks.Transaction
	txFactory *mocks.TransactionFactory
	worker    *WebhookDeliveryWorker

	orgId    uuid.UUID
	url      string
	delivery models.WebhookDelivery
	webhook  models.NewWebhook
	event    models.WebhookEventV2
}

func newWebhookWorkerFixture(status models.WebhookDeliveryStatus, attempts int) *webhookWorkerFixture {
	f := &webhookWorkerFixture{
		repo:    new(mockWebhookDeliveryRepository),
		queue:   new(mockWebhookDeliveryTaskQueue),
		service: new(mockWebhookDeliveryService),
		exec:    new(mocks.Executor),
		tx:      new(mocks.Transaction),
		orgId:   uuid.New(),
		url:     "https://client.example/hook",
	}
	f.txFactory = &mocks.TransactionFactory{TxMock: f.tx}
	execFactory := new(mocks.ExecutorFactory)
	execFactory.On("NewExecutor").Return(f.exec)
	f.worker = NewWebhookDeliveryWorker(f.repo, f.queue, f.service, execFactory, f.txFactory)

	f.delivery = models.WebhookDelivery{
		Id: uuid.New(), WebhookId: uuid.New(), WebhookEventId: uuid.New(),
		Status: status, Attempts: attempts,
	}
	f.webhook = models.NewWebhook{Id: f.delivery.WebhookId, Url: f.url}
	f.event = models.WebhookEventV2{Id: f.delivery.WebhookEventId, OrganizationId: f.orgId}

	f.repo.On("GetWebhookDelivery", mock.Anything, f.exec, f.delivery.Id).Return(f.delivery, nil)
	return f
}

func (f *webhookWorkerFixture) expectLoad() {
	f.repo.On("GetWebhook", mock.Anything, f.exec, f.delivery.WebhookId).Return(f.webhook, nil)
	f.repo.On("GetWebhookEventV2", mock.Anything, f.exec, f.delivery.WebhookEventId).Return(f.event, nil)
	f.repo.On("ListActiveWebhookSecrets", mock.Anything, f.exec, f.webhook.Id).Return([]models.NewWebhookSecret{}, nil)
}

func (f *webhookWorkerFixture) expectSend(status int) {
	f.service.On("SendWebhook", mock.Anything, f.webhook, mock.Anything, f.event, mock.Anything).
		Return(models.WebhookSendResult{StatusCode: status})
}

func (f *webhookWorkerFixture) job(manualReplay bool) *river.Job[models.WebhookDeliveryJobArgs] {
	return &river.Job[models.WebhookDeliveryJobArgs]{
		JobRow: &rivertype.JobRow{},
		Args:   models.WebhookDeliveryJobArgs{DeliveryId: f.delivery.Id, ManualReplay: manualReplay},
	}
}

func (f *webhookWorkerFixture) work(manualReplay bool) error {
	return f.worker.Work(utils.StoreLoggerInContext(context.Background(), utils.NewLogger("text")), f.job(manualReplay))
}

func TestWebhookDeliveryWorker_success_first_try(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 0)
	f.expectLoad()
	f.expectSend(200)
	f.repo.On("UpdateWebhookDeliveryResult", mock.Anything, f.exec, f.delivery.Id, models.WebhookDeliveryResult{
		Status: models.WebhookDeliveryStatusSuccess, Attempts: 1, Url: &f.url, LastResponseStatus: utils.Ptr(200),
	}).Return(nil)

	require.NoError(t, f.work(false))
	f.repo.AssertExpectations(t)
	f.queue.AssertNotCalled(t, "EnqueueWebhookDeliveryAt")
}

func TestWebhookDeliveryWorker_failure_schedules_retry(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 2)
	f.expectLoad()
	f.expectSend(500)
	var got models.WebhookDeliveryResult
	f.repo.On("UpdateWebhookDeliveryResult", mock.Anything, f.tx, f.delivery.Id, mock.Anything).
		Run(func(args mock.Arguments) { got = args.Get(3).(models.WebhookDeliveryResult) }).Return(nil)
	f.queue.On("EnqueueWebhookDeliveryAt", mock.Anything, f.tx, f.orgId, f.delivery.Id, mock.Anything).Return(nil).Once()
	f.txFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	require.NoError(t, f.work(false))

	require.NotNil(t, got.NextRetryAt)
	assert.WithinDuration(t, time.Now().Add(CalculateBackoff(3)), *got.NextRetryAt, 5*time.Second)
	next := got.NextRetryAt
	assert.Equal(t, models.WebhookDeliveryResult{
		Status: models.WebhookDeliveryStatusPending, Attempts: 3, Url: &f.url,
		LastError: utils.Ptr("HTTP 500"), LastResponseStatus: utils.Ptr(500), NextRetryAt: next,
	}, got)
	f.queue.AssertNumberOfCalls(t, "EnqueueWebhookDeliveryAt", 1)
	f.queue.AssertCalled(t, "EnqueueWebhookDeliveryAt", mock.Anything, f.tx, f.orgId, f.delivery.Id, *next)
}

func TestWebhookDeliveryWorker_final_failure_saves_attempts(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 11)
	f.expectLoad()
	f.expectSend(500)
	f.repo.On("UpdateWebhookDeliveryResult", mock.Anything, f.exec, f.delivery.Id, models.WebhookDeliveryResult{
		Status: models.WebhookDeliveryStatusFailed, Attempts: 12, Url: &f.url,
		LastError: utils.Ptr("HTTP 500"), LastResponseStatus: utils.Ptr(500),
	}).Return(nil)

	require.NoError(t, f.work(false))
	f.repo.AssertExpectations(t)
	f.queue.AssertNotCalled(t, "EnqueueWebhookDeliveryAt")
}

func TestWebhookDeliveryWorker_manual_replay_single_attempt(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 12)
	f.expectLoad()
	f.expectSend(503)
	f.repo.On("UpdateWebhookDeliveryResult", mock.Anything, f.exec, f.delivery.Id, models.WebhookDeliveryResult{
		Status: models.WebhookDeliveryStatusFailed, Attempts: 13, Url: &f.url,
		LastError: utils.Ptr("HTTP 503"), LastResponseStatus: utils.Ptr(503),
	}).Return(nil)

	require.NoError(t, f.work(true))
	f.repo.AssertExpectations(t)
	f.queue.AssertNotCalled(t, "EnqueueWebhookDeliveryAt")
}

func TestWebhookDeliveryWorker_endpoint_deleted(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 4)
	f.repo.On("GetWebhook", mock.Anything, f.exec, f.delivery.WebhookId).Return(models.NewWebhook{}, models.NotFoundError)
	f.repo.On("UpdateWebhookDeliveryResult", mock.Anything, f.exec, f.delivery.Id, models.WebhookDeliveryResult{
		Status: models.WebhookDeliveryStatusFailed, Attempts: 4, Url: f.delivery.Url,
		LastError: utils.Ptr("Webhook endpoint was deleted"), LastResponseStatus: f.delivery.LastResponseStatus,
	}).Return(nil)

	require.NoError(t, f.work(false))
	f.repo.AssertExpectations(t)
	f.service.AssertNotCalled(t, "SendWebhook")
}

func TestWebhookDeliveryWorker_event_missing(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 4)
	f.repo.On("GetWebhook", mock.Anything, f.exec, f.delivery.WebhookId).Return(f.webhook, nil)
	f.repo.On("GetWebhookEventV2", mock.Anything, f.exec, f.delivery.WebhookEventId).Return(models.WebhookEventV2{}, models.NotFoundError)
	f.repo.On("UpdateWebhookDeliveryResult", mock.Anything, f.exec, f.delivery.Id, models.WebhookDeliveryResult{
		Status: models.WebhookDeliveryStatusFailed, Attempts: 4, Url: f.delivery.Url,
		LastError: utils.Ptr("Webhook event no longer exists"), LastResponseStatus: f.delivery.LastResponseStatus,
	}).Return(nil)

	require.NoError(t, f.work(false))
	f.repo.AssertExpectations(t)
	f.service.AssertNotCalled(t, "SendWebhook")
}

func TestWebhookDeliveryWorker_delivery_missing(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusPending, 0)
	f.repo.ExpectedCalls = nil
	f.repo.On("GetWebhookDelivery", mock.Anything, f.exec, f.delivery.Id).Return(models.WebhookDelivery{}, errors.Wrap(models.NotFoundError, "no row"))

	require.NoError(t, f.work(false))
	f.repo.AssertNumberOfCalls(t, "GetWebhookDelivery", 1)
	f.repo.AssertNotCalled(t, "UpdateWebhookDeliveryResult")
	f.service.AssertNotCalled(t, "SendWebhook")
}

func TestWebhookDeliveryWorker_already_completed(t *testing.T) {
	f := newWebhookWorkerFixture(models.WebhookDeliveryStatusSuccess, 1)

	require.NoError(t, f.work(false))
	f.repo.AssertNotCalled(t, "UpdateWebhookDeliveryResult")
	f.service.AssertNotCalled(t, "SendWebhook")
}

func TestCalculateBackoff(t *testing.T) {
	t.Run("returns 0 for attempt 0 or negative", func(t *testing.T) {
		assert.Equal(t, time.Duration(0), CalculateBackoff(0))
		assert.Equal(t, time.Duration(0), CalculateBackoff(-1))
	})

	t.Run("returns correct delays for first attempts", func(t *testing.T) {
		// Attempt 1 uses delay[0] = 30s
		assert.Equal(t, 30*time.Second, CalculateBackoff(1))
		// Attempt 2 uses delay[1] = 2m
		assert.Equal(t, 2*time.Minute, CalculateBackoff(2))
		// Attempt 3 uses delay[2] = 10m
		assert.Equal(t, 10*time.Minute, CalculateBackoff(3))
		// Attempt 4 uses delay[3] = 1h
		assert.Equal(t, 1*time.Hour, CalculateBackoff(4))
		// Attempt 5 uses delay[4] = 4h
		assert.Equal(t, 4*time.Hour, CalculateBackoff(5))
		// Attempt 6 uses delay[5] = 12h
		assert.Equal(t, 12*time.Hour, CalculateBackoff(6))
	})

	t.Run("caps at max delay for high attempts", func(t *testing.T) {
		// Beyond defined delays, should use last delay (12h)
		assert.Equal(t, 12*time.Hour, CalculateBackoff(7))
		assert.Equal(t, 12*time.Hour, CalculateBackoff(10))
		assert.Equal(t, 12*time.Hour, CalculateBackoff(100))
	})
}
