package worker_jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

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

// --- Fakes for WebhookDeliveryWorker ---

type fakeDeliverySuccessCall struct {
	id             uuid.UUID
	responseStatus int
	attempts       int
	url            string
}

type fakeDeliveryFailedCall struct {
	id             uuid.UUID
	errMsg         string
	responseStatus *int
	attempts       int
	url            string
}

type fakeDeliveryAttemptCall struct {
	id             uuid.UUID
	errMsg         string
	responseStatus *int
	attempts       int
	nextRetryAt    time.Time
	url            string
}

type fakeDeliveryAbandonCall struct {
	id     uuid.UUID
	errMsg string
}

// fakeDeliveryRepository serves one delivery, its webhook and its event, and records every update call.
type fakeDeliveryRepository struct {
	delivery   models.WebhookDelivery
	webhook    models.NewWebhook
	webhookErr error
	event      models.WebhookEventV2
	eventErr   error

	successCalls []fakeDeliverySuccessCall
	failedCalls  []fakeDeliveryFailedCall
	attemptCalls []fakeDeliveryAttemptCall
	abandonCalls []fakeDeliveryAbandonCall
}

func (f *fakeDeliveryRepository) GetWebhookDelivery(_ context.Context, _ repositories.Executor,
	_ uuid.UUID,
) (models.WebhookDelivery, error) {
	return f.delivery, nil
}

func (f *fakeDeliveryRepository) GetWebhook(_ context.Context, _ repositories.Executor,
	_ uuid.UUID,
) (models.NewWebhook, error) {
	if f.webhookErr != nil {
		return models.NewWebhook{}, f.webhookErr
	}
	return f.webhook, nil
}

func (f *fakeDeliveryRepository) GetWebhookEventV2(_ context.Context, _ repositories.Executor,
	_ uuid.UUID,
) (models.WebhookEventV2, error) {
	if f.eventErr != nil {
		return models.WebhookEventV2{}, f.eventErr
	}
	return f.event, nil
}

func (f *fakeDeliveryRepository) ListActiveWebhookSecrets(_ context.Context, _ repositories.Executor,
	_ uuid.UUID,
) ([]models.NewWebhookSecret, error) {
	return nil, nil
}

func (f *fakeDeliveryRepository) UpdateWebhookDeliverySuccess(_ context.Context, _ repositories.Executor,
	id uuid.UUID, responseStatus int, attempts int, url string,
) error {
	f.successCalls = append(f.successCalls, fakeDeliverySuccessCall{
		id: id, responseStatus: responseStatus, attempts: attempts, url: url,
	})
	return nil
}

func (f *fakeDeliveryRepository) UpdateWebhookDeliveryFailed(_ context.Context, _ repositories.Executor,
	id uuid.UUID, errMsg string, responseStatus *int, attempts int, url string,
) error {
	f.failedCalls = append(f.failedCalls, fakeDeliveryFailedCall{
		id: id, errMsg: errMsg, responseStatus: responseStatus, attempts: attempts, url: url,
	})
	return nil
}

func (f *fakeDeliveryRepository) UpdateWebhookDeliveryAttempt(_ context.Context, _ repositories.Executor,
	id uuid.UUID, errMsg string, responseStatus *int, attempts int, nextRetryAt time.Time, url string,
) error {
	f.attemptCalls = append(f.attemptCalls, fakeDeliveryAttemptCall{
		id: id, errMsg: errMsg, responseStatus: responseStatus, attempts: attempts,
		nextRetryAt: nextRetryAt, url: url,
	})
	return nil
}

func (f *fakeDeliveryRepository) AbandonWebhookDelivery(_ context.Context, _ repositories.Executor,
	id uuid.UUID, errMsg string,
) error {
	f.abandonCalls = append(f.abandonCalls, fakeDeliveryAbandonCall{id: id, errMsg: errMsg})
	return nil
}

// fakeDeliveryTaskQueue records every retry scheduled through EnqueueWebhookDeliveryAt.
type fakeDeliveryTaskQueue struct {
	enqueuedDeliveryIds []uuid.UUID
	enqueuedAt          []time.Time
}

func (f *fakeDeliveryTaskQueue) EnqueueWebhookDeliveryAt(_ context.Context, _ repositories.Transaction,
	_ uuid.UUID, deliveryId uuid.UUID, scheduledAt time.Time,
) error {
	f.enqueuedDeliveryIds = append(f.enqueuedDeliveryIds, deliveryId)
	f.enqueuedAt = append(f.enqueuedAt, scheduledAt)
	return nil
}

// fakeDeliveryService returns a configured send result and counts the sends.
type fakeDeliveryService struct {
	result models.WebhookSendResult
	calls  int
}

func (f *fakeDeliveryService) SendWebhook(_ context.Context, _ models.NewWebhook,
	_ []models.NewWebhookSecret, _ models.WebhookEventV2, _ models.WebhookDelivery,
) models.WebhookSendResult {
	f.calls++
	return f.result
}

type deliveryTestFixture struct {
	repo     *fakeDeliveryRepository
	queue    *fakeDeliveryTaskQueue
	service  *fakeDeliveryService
	worker   *WebhookDeliveryWorker
	webhook  models.NewWebhook
	event    models.WebhookEventV2
	delivery models.WebhookDelivery
}

// newDeliveryTestFixture builds a pending delivery that has already been attempted `attempts` times,
// sent through a worker whose service answers with `result`.
func newDeliveryTestFixture(attempts int, result models.WebhookSendResult) *deliveryTestFixture {
	orgId := uuid.New()
	webhook := models.NewWebhook{
		Id:             uuid.New(),
		OrganizationId: orgId,
		Url:            "https://example.com/hooks/marble",
		EventTypes:     []string{"decision.created"},
		Enabled:        true,
	}
	event := models.WebhookEventV2{
		Id:             uuid.New(),
		OrganizationId: orgId,
		EventType:      "decision.created",
		ApiVersion:     "v1",
		EventData:      []byte(`{"id":"x"}`),
	}
	delivery := models.WebhookDelivery{
		Id:             uuid.New(),
		WebhookEventId: event.Id,
		WebhookId:      webhook.Id,
		Status:         models.WebhookDeliveryStatusPending,
		Attempts:       attempts,
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	repo := &fakeDeliveryRepository{delivery: delivery, webhook: webhook, event: event}
	queue := &fakeDeliveryTaskQueue{}
	service := &fakeDeliveryService{result: result}

	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(new(mocks.Executor))

	transactionFactory := &mocks.TransactionFactory{TxMock: new(mocks.Transaction)}
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	worker := NewWebhookDeliveryWorker(repo, queue, service, executorFactory, transactionFactory)

	return &deliveryTestFixture{
		repo:     repo,
		queue:    queue,
		service:  service,
		worker:   worker,
		webhook:  webhook,
		event:    event,
		delivery: delivery,
	}
}

func deliveryJob(deliveryId uuid.UUID) *river.Job[models.WebhookDeliveryJobArgs] {
	return &river.Job[models.WebhookDeliveryJobArgs]{
		Args: models.WebhookDeliveryJobArgs{DeliveryId: deliveryId},
	}
}

func assertNoUpdateCalls(t *testing.T, repo *fakeDeliveryRepository) {
	t.Helper()
	assert.Empty(t, repo.successCalls, "UpdateWebhookDeliverySuccess must not be called")
	assert.Empty(t, repo.failedCalls, "UpdateWebhookDeliveryFailed must not be called")
	assert.Empty(t, repo.attemptCalls, "UpdateWebhookDeliveryAttempt must not be called")
	assert.Empty(t, repo.abandonCalls, "AbandonWebhookDelivery must not be called")
}

func TestWorkSuccessRecordsAttemptAndUrl(t *testing.T) {
	f := newDeliveryTestFixture(0, models.WebhookSendResult{StatusCode: 200})

	err := f.worker.Work(context.Background(), deliveryJob(f.delivery.Id))
	require.NoError(t, err)

	require.Len(t, f.repo.successCalls, 1)
	call := f.repo.successCalls[0]
	assert.Equal(t, f.delivery.Id, call.id)
	assert.Equal(t, 200, call.responseStatus)
	assert.Equal(t, 1, call.attempts, "first try must record attempts == 1")
	assert.Equal(t, f.webhook.Url, call.url)

	assert.Empty(t, f.repo.failedCalls)
	assert.Empty(t, f.repo.attemptCalls)
	assert.Empty(t, f.repo.abandonCalls)
	assert.Empty(t, f.queue.enqueuedDeliveryIds, "no retry must be scheduled after a success")
}

func TestWorkFailureRecordsUrlAndSchedulesRetry(t *testing.T) {
	f := newDeliveryTestFixture(0, models.WebhookSendResult{StatusCode: 500})

	before := time.Now()
	err := f.worker.Work(context.Background(), deliveryJob(f.delivery.Id))
	after := time.Now()
	require.NoError(t, err)

	require.Len(t, f.repo.attemptCalls, 1)
	call := f.repo.attemptCalls[0]
	assert.Equal(t, f.delivery.Id, call.id)
	assert.NotEmpty(t, call.errMsg)
	require.NotNil(t, call.responseStatus)
	assert.Equal(t, 500, *call.responseStatus)
	assert.Equal(t, 1, call.attempts)
	assert.Equal(t, f.webhook.Url, call.url)

	// First retry uses the 30s backoff.
	assert.False(t, call.nextRetryAt.Before(before.Add(30*time.Second)), "next retry too early")
	assert.False(t, call.nextRetryAt.After(after.Add(30*time.Second)), "next retry too late")

	require.Len(t, f.queue.enqueuedDeliveryIds, 1)
	assert.Equal(t, f.delivery.Id, f.queue.enqueuedDeliveryIds[0])
	require.Len(t, f.queue.enqueuedAt, 1)
	assert.Equal(t, call.nextRetryAt, f.queue.enqueuedAt[0])

	assert.Empty(t, f.repo.successCalls)
	assert.Empty(t, f.repo.failedCalls)
	assert.Empty(t, f.repo.abandonCalls)
}

func TestWorkExhaustedRecordsFinalAttempts(t *testing.T) {
	// Eleventh attempt fails: this is the twelfth and last allowed attempt.
	f := newDeliveryTestFixture(11, models.WebhookSendResult{StatusCode: 500})

	err := f.worker.Work(context.Background(), deliveryJob(f.delivery.Id))
	require.NoError(t, err)

	require.Len(t, f.repo.failedCalls, 1)
	call := f.repo.failedCalls[0]
	assert.Equal(t, f.delivery.Id, call.id)
	assert.NotEmpty(t, call.errMsg)
	require.NotNil(t, call.responseStatus)
	assert.Equal(t, 500, *call.responseStatus)
	assert.Equal(t, 12, call.attempts, "exhausted delivery must record attempts == 12")
	assert.Equal(t, f.webhook.Url, call.url)

	assert.Empty(t, f.repo.attemptCalls, "no retry must be recorded once exhausted")
	assert.Empty(t, f.queue.enqueuedDeliveryIds, "no retry must be scheduled once exhausted")
	assert.Empty(t, f.repo.successCalls)
	assert.Empty(t, f.repo.abandonCalls)
}

func TestWorkAbandonsWhenWebhookNotFound(t *testing.T) {
	f := newDeliveryTestFixture(0, models.WebhookSendResult{StatusCode: 200})
	f.repo.webhookErr = models.NotFoundError

	err := f.worker.Work(context.Background(), deliveryJob(f.delivery.Id))
	require.NoError(t, err, "a missing webhook is terminal, so the job must not be retried")

	require.Len(t, f.repo.abandonCalls, 1)
	assert.Equal(t, f.delivery.Id, f.repo.abandonCalls[0].id)
	assert.NotEmpty(t, f.repo.abandonCalls[0].errMsg)

	assert.Equal(t, 0, f.service.calls, "SendWebhook must not be called")
	assert.Empty(t, f.repo.successCalls)
	assert.Empty(t, f.repo.failedCalls)
	assert.Empty(t, f.repo.attemptCalls)
	assert.Empty(t, f.queue.enqueuedDeliveryIds)
}

func TestWorkAbandonsWhenEventNotFound(t *testing.T) {
	f := newDeliveryTestFixture(0, models.WebhookSendResult{StatusCode: 200})
	f.repo.eventErr = models.NotFoundError

	err := f.worker.Work(context.Background(), deliveryJob(f.delivery.Id))
	require.NoError(t, err, "a missing event is terminal, so the job must not be retried")

	require.Len(t, f.repo.abandonCalls, 1)
	assert.Equal(t, f.delivery.Id, f.repo.abandonCalls[0].id)
	assert.NotEmpty(t, f.repo.abandonCalls[0].errMsg)

	assert.Equal(t, 0, f.service.calls, "SendWebhook must not be called")
	assert.Empty(t, f.repo.successCalls)
	assert.Empty(t, f.repo.failedCalls)
	assert.Empty(t, f.repo.attemptCalls)
	assert.Empty(t, f.queue.enqueuedDeliveryIds)
}

func TestWorkReturnsErrorOnWebhookLookupFailure(t *testing.T) {
	f := newDeliveryTestFixture(0, models.WebhookSendResult{StatusCode: 200})
	f.repo.webhookErr = errors.New("connection reset by peer")

	err := f.worker.Work(context.Background(), deliveryJob(f.delivery.Id))
	require.Error(t, err, "a transient lookup failure must be returned so River retries the job")

	assert.Equal(t, 0, f.service.calls, "SendWebhook must not be called")
	assertNoUpdateCalls(t, f.repo)
	assert.Empty(t, f.queue.enqueuedDeliveryIds)
}
