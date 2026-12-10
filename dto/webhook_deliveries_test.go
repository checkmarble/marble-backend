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

func TestAdaptWebhookDelivery_NullablesAsNull(t *testing.T) {
	delivery := models.WebhookDelivery{
		Id:        uuid.New(),
		WebhookId: uuid.New(),
		Status:    models.WebhookDeliveryStatusPending,
		Attempts:  0,
		CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		// Nullable fields left nil: they must marshal as JSON null.
	}

	raw, err := json.Marshal(AdaptWebhookDelivery(delivery))
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))

	expectedKeys := []string{
		"id", "webhook_id", "event_type", "url", "status", "attempts",
		"last_response_status", "last_error", "next_retry_at", "last_attempt_at", "created_at",
	}
	for _, key := range expectedKeys {
		assert.Contains(t, body, key)
	}
	assert.Len(t, body, len(expectedKeys), "unexpected keys in WebhookDeliveryDto JSON: %s", raw)

	assert.Equal(t, delivery.Id.String(), body["id"])
	assert.Equal(t, delivery.WebhookId.String(), body["webhook_id"])
	assert.Equal(t, "pending", body["status"])
	assert.Equal(t, float64(0), body["attempts"])

	for _, key := range []string{"event_type", "url", "last_response_status", "last_error", "next_retry_at", "last_attempt_at"} {
		assert.Nil(t, body[key], "expected %s to be JSON null", key)
	}
}

func TestAdaptWebhookDeliveryDetail_PayloadIsRawJSON(t *testing.T) {
	createdAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	eventType := "decision_created"
	url := "https://example.com/hook"
	lastError := "timeout"
	status := 500
	delivery := models.WebhookDelivery{
		Id:                 uuid.New(),
		WebhookEventId:     uuid.New(),
		WebhookId:          uuid.New(),
		Status:             models.WebhookDeliveryStatusFailed,
		Attempts:           3,
		LastError:          &lastError,
		LastResponseStatus: &status,
		CreatedAt:          createdAt,
		UpdatedAt:          createdAt.Add(time.Minute),
		EventType:          &eventType,
		Url:                &url,
	}

	detail := models.WebhookDeliveryDetail{
		Delivery:  delivery,
		EventData: []byte(`{"decision_id":"abc","score":42}`),
	}

	raw, err := json.Marshal(AdaptWebhookDeliveryDetail(detail))
	require.NoError(t, err)

	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))

	// Payload must be embedded as a JSON object, not as a string.
	payload, ok := body["payload"].(map[string]any)
	require.True(t, ok, "payload must be a JSON object, got %T: %s", body["payload"], raw)
	assert.Equal(t, "abc", payload["decision_id"])
	assert.Equal(t, float64(42), payload["score"])

	// Detail adds the event id and updated_at on top of the list fields.
	assert.Equal(t, delivery.WebhookEventId.String(), body["webhook_event_id"])
	assert.Contains(t, body, "updated_at")
	assert.Equal(t, delivery.Id.String(), body["id"])
	assert.Equal(t, "failed", body["status"])
	assert.Equal(t, "decision_created", body["event_type"])
	assert.Equal(t, "https://example.com/hook", body["url"])
	assert.Equal(t, "timeout", body["last_error"])
	assert.Equal(t, float64(500), body["last_response_status"])
}
