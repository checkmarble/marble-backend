package worker_jobs

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/mocks"
	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/repositories"
)

// fakeWebhookDispatchRepository serves one event and one matching webhook, and records created deliveries.
type fakeWebhookDispatchRepository struct {
	event      models.WebhookEventV2
	webhook    models.NewWebhook
	deliveries []models.WebhookDelivery
}

func (f *fakeWebhookDispatchRepository) GetWebhookEventV2(_ context.Context, _ repositories.Executor, _ uuid.UUID) (models.WebhookEventV2, error) {
	return f.event, nil
}

func (f *fakeWebhookDispatchRepository) ListWebhooksByEventType(_ context.Context, _ repositories.Executor,
	_ uuid.UUID, _ string,
) ([]models.NewWebhook, error) {
	return []models.NewWebhook{f.webhook}, nil
}

func (f *fakeWebhookDispatchRepository) WebhookDeliveryExists(_ context.Context, _ repositories.Executor,
	_, _ uuid.UUID,
) (bool, error) {
	return false, nil
}

func (f *fakeWebhookDispatchRepository) CreateWebhookDelivery(_ context.Context, _ repositories.Executor,
	delivery models.WebhookDelivery,
) error {
	f.deliveries = append(f.deliveries, delivery)
	return nil
}

func (f *fakeWebhookDispatchRepository) DeleteWebhookEventV2(_ context.Context, _ repositories.Executor, _ uuid.UUID) error {
	return nil
}

// fakeWebhookDispatchTaskQueue accepts every enqueue call.
type fakeWebhookDispatchTaskQueue struct{}

func (fakeWebhookDispatchTaskQueue) EnqueueWebhookDelivery(_ context.Context, _ repositories.Transaction,
	_ uuid.UUID, _ uuid.UUID,
) error {
	return nil
}

func TestDispatchSetsDenormalizedDeliveryColumns(t *testing.T) {
	orgId := uuid.New()
	event := models.WebhookEventV2{
		Id:             uuid.New(),
		OrganizationId: orgId,
		EventType:      "decision.created",
		ApiVersion:     "v1",
		EventData:      []byte(`{"id":"x"}`),
	}
	webhook := models.NewWebhook{
		Id:             uuid.New(),
		OrganizationId: orgId,
		Url:            "https://example.com/hooks/marble",
		EventTypes:     []string{"decision.created"},
		Enabled:        true,
	}

	repo := &fakeWebhookDispatchRepository{event: event, webhook: webhook}

	exec := new(mocks.Executor)
	executorFactory := new(mocks.ExecutorFactory)
	executorFactory.On("NewExecutor").Return(exec)

	tx := new(mocks.Transaction)
	transactionFactory := &mocks.TransactionFactory{TxMock: tx}
	transactionFactory.On("Transaction", mock.Anything, mock.Anything).Return(nil)

	worker := NewWebhookDispatchWorker(repo, fakeWebhookDispatchTaskQueue{}, executorFactory, transactionFactory)

	job := &river.Job[models.WebhookDispatchJobArgs]{
		Args: models.WebhookDispatchJobArgs{WebhookEventId: event.Id},
	}

	err := worker.Work(context.Background(), job)
	require.NoError(t, err)

	require.Len(t, repo.deliveries, 1)
	delivery := repo.deliveries[0]

	require.NotNil(t, delivery.OrganizationId, "delivery must carry the organization of its event")
	assert.Equal(t, event.OrganizationId, *delivery.OrganizationId)

	require.NotNil(t, delivery.EventType, "delivery must carry the event type")
	assert.Equal(t, event.EventType, *delivery.EventType)

	require.NotNil(t, delivery.Url, "delivery must carry the webhook URL")
	assert.Equal(t, webhook.Url, *delivery.Url)

	assert.Nil(t, delivery.LastAttemptAt, "no attempt has been made at dispatch time")
}
