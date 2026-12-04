package dto

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookDeliveryFiltersQueryToModel(t *testing.T) {
	orgId := uuid.New()
	webhookId := uuid.New()
	after := uuid.New()
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	t.Run("maps every field", func(t *testing.T) {
		q := WebhookDeliveryFiltersQuery{
			From:      &from,
			To:        &to,
			Status:    "failed",
			WebhookId: webhookId.String(),
			EventType: "case.created",
			Limit:     10,
			After:     after.String(),
		}
		m := q.ToModel(orgId)

		assert.Equal(t, orgId, m.OrganizationId)
		assert.Equal(t, from, m.From)
		assert.Equal(t, to, m.To)
		require.NotNil(t, m.Status)
		assert.Equal(t, models.WebhookDeliveryStatusFailed, *m.Status)
		require.NotNil(t, m.WebhookId)
		assert.Equal(t, webhookId, *m.WebhookId)
		require.NotNil(t, m.EventType)
		assert.Equal(t, "case.created", *m.EventType)
		assert.Equal(t, 10, m.Limit)
		require.NotNil(t, m.After)
		assert.Equal(t, after, *m.After)
	})

	t.Run("empty values give nil pointers and zero times", func(t *testing.T) {
		m := WebhookDeliveryFiltersQuery{}.ToModel(orgId)

		assert.Equal(t, orgId, m.OrganizationId)
		assert.True(t, m.From.IsZero())
		assert.True(t, m.To.IsZero())
		assert.Nil(t, m.Status)
		assert.Nil(t, m.WebhookId)
		assert.Nil(t, m.EventType)
		assert.Nil(t, m.After)
		assert.Equal(t, 0, m.Limit)
	})
}

func TestWebhookDeliveryAdaptDetail(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m := models.WebhookDeliveryWithEvent{
		Delivery: models.WebhookDelivery{
			Id:             uuid.New(),
			WebhookEventId: uuid.New(),
			WebhookId:      uuid.New(),
			Status:         models.WebhookDeliveryStatusPending,
			Attempts:       2,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
		Event: models.WebhookEventV2{
			EventType:  "case.created",
			ApiVersion: "v1",
			EventData:  []byte(`{"a": 1}`),
			CreatedAt:  now,
		},
	}

	d := AdaptWebhookDeliveryDetail(m)
	assert.Equal(t, json.RawMessage(`{"a": 1}`), d.Payload)
	assert.Equal(t, "v1", d.ApiVersion)
	assert.Equal(t, m.Delivery.WebhookEventId, d.EventId)
	assert.Equal(t, "case.created", d.EventType)
	assert.Equal(t, "pending", d.Status)
	assert.Equal(t, now, d.EventCreatedAt)

	out, err := json.Marshal(d)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(out, &decoded))
	assert.Contains(t, decoded, "url")
	assert.Nil(t, decoded["url"])
	assert.Nil(t, decoded["last_error"])
	assert.Equal(t, map[string]any{"a": float64(1)}, decoded["payload"])
}
