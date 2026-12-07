package integration

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
)

// seedWebhookOrg inserts a tenant, an organization and one webhook belonging to it.
func seedWebhookOrg(t *testing.T) (orgId, webhookId uuid.UUID) {
	t.Helper()
	bg := context.Background()
	tenantId := uuid.New()
	orgId = uuid.New()
	webhookId = uuid.New()

	_, err := pgPool.Exec(bg, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantId, tenantId.String())
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)",
		orgId, orgId.String(), tenantId)
	require.NoError(t, err)
	_, err = pgPool.Exec(bg, `
		INSERT INTO webhooks (id, organization_id, url, event_types)
		VALUES ($1, $2, 'https://example.com/hooks/marble', '{"decision.created"}')`,
		webhookId, orgId)
	require.NoError(t, err)

	return orgId, webhookId
}

func TestCreateWebhookDeliveryPersistsLogColumns(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)

	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	event := models.WebhookEventV2{
		Id:             uuid.New(),
		OrganizationId: orgId,
		EventType:      "decision.created",
		ApiVersion:     "v1",
		EventData:      []byte(`{"id":"decision-1"}`),
	}
	require.NoError(t, repo.CreateWebhookEventV2(bg, exec, event))

	deliveryId := uuid.New()
	url := "https://example.com/hooks/marble"
	eventType := "decision.created"
	delivery := models.WebhookDelivery{
		Id:             deliveryId,
		WebhookEventId: event.Id,
		WebhookId:      webhookId,
		Status:         models.WebhookDeliveryStatusPending,
		Attempts:       0,
		OrganizationId: &orgId,
		EventType:      &eventType,
		Url:            &url,
		LastAttemptAt:  nil,
	}
	require.NoError(t, repo.CreateWebhookDelivery(bg, exec, delivery))

	stored, err := repo.GetWebhookDelivery(bg, exec, deliveryId)
	require.NoError(t, err)

	require.NotNil(t, stored.OrganizationId)
	assert.Equal(t, orgId, *stored.OrganizationId)
	require.NotNil(t, stored.EventType)
	assert.Equal(t, eventType, *stored.EventType)
	require.NotNil(t, stored.Url)
	assert.Equal(t, url, *stored.Url)
	assert.Nil(t, stored.LastAttemptAt)
}

func TestWebhookDeliveryUpdatesRecordAttempt(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)

	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	// A delivery is unique per (event, webhook), so each one gets its own event.
	newDelivery := func() uuid.UUID {
		event := models.WebhookEventV2{
			Id:             uuid.New(),
			OrganizationId: orgId,
			EventType:      "decision.created",
			ApiVersion:     "v1",
			EventData:      []byte(`{"id":"decision-1"}`),
		}
		require.NoError(t, repo.CreateWebhookEventV2(bg, exec, event))
		id := uuid.New()
		require.NoError(t, repo.CreateWebhookDelivery(bg, exec, models.WebhookDelivery{
			Id:             id,
			WebhookEventId: event.Id,
			WebhookId:      webhookId,
			Status:         models.WebhookDeliveryStatusPending,
		}))
		return id
	}
	url := "https://example.com/hooks/marble"

	t.Run("attempt then success", func(t *testing.T) {
		id := newDelivery()
		retryAt := time.Now().Add(time.Minute)
		status := 500
		require.NoError(t, repo.UpdateWebhookDeliveryAttempt(bg, exec, id, "HTTP 500", &status, 1, retryAt, url))

		stored, err := repo.GetWebhookDelivery(bg, exec, id)
		require.NoError(t, err)
		assert.Equal(t, models.WebhookDeliveryStatusPending, stored.Status)
		assert.Equal(t, 1, stored.Attempts)
		require.NotNil(t, stored.Url)
		assert.Equal(t, url, *stored.Url)
		require.NotNil(t, stored.LastAttemptAt)
		require.NotNil(t, stored.NextRetryAt)
		require.NotNil(t, stored.LastError)

		require.NoError(t, repo.UpdateWebhookDeliverySuccess(bg, exec, id, 200, 2, url))

		stored, err = repo.GetWebhookDelivery(bg, exec, id)
		require.NoError(t, err)
		assert.Equal(t, models.WebhookDeliveryStatusSuccess, stored.Status)
		assert.Equal(t, 2, stored.Attempts)
		require.NotNil(t, stored.Url)
		assert.Equal(t, url, *stored.Url)
		require.NotNil(t, stored.LastAttemptAt)
		assert.Nil(t, stored.NextRetryAt)
		assert.Nil(t, stored.LastError)
		require.NotNil(t, stored.LastResponseStatus)
		assert.Equal(t, 200, *stored.LastResponseStatus)
	})

	t.Run("failed", func(t *testing.T) {
		id := newDelivery()
		status := 500
		require.NoError(t, repo.UpdateWebhookDeliveryAttempt(bg, exec, id, "HTTP 500", &status, 11,
			time.Now().Add(time.Minute), url))
		require.NoError(t, repo.UpdateWebhookDeliveryFailed(bg, exec, id, "Request timed out", nil, 12, url))

		stored, err := repo.GetWebhookDelivery(bg, exec, id)
		require.NoError(t, err)
		assert.Equal(t, models.WebhookDeliveryStatusFailed, stored.Status)
		assert.Equal(t, 12, stored.Attempts)
		require.NotNil(t, stored.Url)
		assert.Equal(t, url, *stored.Url)
		require.NotNil(t, stored.LastError)
		assert.Equal(t, "Request timed out", *stored.LastError)
		assert.Nil(t, stored.LastResponseStatus, "a failure without status must clear the previous status")
		require.NotNil(t, stored.LastAttemptAt)
		assert.Nil(t, stored.NextRetryAt)
	})

	t.Run("abandon", func(t *testing.T) {
		id := newDelivery()
		require.NoError(t, repo.AbandonWebhookDelivery(bg, exec, id, "webhook endpoint no longer exists"))

		stored, err := repo.GetWebhookDelivery(bg, exec, id)
		require.NoError(t, err)
		assert.Equal(t, models.WebhookDeliveryStatusFailed, stored.Status)
		assert.Equal(t, 0, stored.Attempts)
		assert.Nil(t, stored.Url)
		assert.Nil(t, stored.LastAttemptAt)
		assert.Nil(t, stored.NextRetryAt)
		require.NotNil(t, stored.LastError)
		assert.Equal(t, "webhook endpoint no longer exists", *stored.LastError)
	})

	t.Run("attempt without status clears previous status", func(t *testing.T) {
		id := newDelivery()
		status := 500
		require.NoError(t, repo.UpdateWebhookDeliveryAttempt(bg, exec, id, "HTTP 500", &status, 1,
			time.Now().Add(time.Minute), url))
		require.NoError(t, repo.UpdateWebhookDeliveryAttempt(bg, exec, id, "Request timed out", nil, 2,
			time.Now().Add(time.Minute), url))

		stored, err := repo.GetWebhookDelivery(bg, exec, id)
		require.NoError(t, err)
		assert.Nil(t, stored.LastResponseStatus)
		require.NotNil(t, stored.LastError)
		assert.Equal(t, "Request timed out", *stored.LastError)
	})
}
