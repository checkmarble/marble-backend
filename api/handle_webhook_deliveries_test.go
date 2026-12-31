package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/checkmarble/marble-backend/models"
	"github.com/cockroachdb/errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newWebhookDeliveryQueryContext builds a gin context whose request carries the given query parameters.
func newWebhookDeliveryQueryContext(t *testing.T, params url.Values) *gin.Context {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	target := "/webhooks/deliveries"
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	c.Request = httptest.NewRequest(http.MethodGet, target, nil)
	return c
}

func TestBindWebhookDeliveryQuery_AllParamsValid(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 5, 12, 30, 0, 0, time.UTC)
	webhookId := uuid.New()
	offsetId := uuid.New()

	c := newWebhookDeliveryQueryContext(t, url.Values{
		"from":       {from.Format(time.RFC3339)},
		"to":         {to.Format(time.RFC3339)},
		"status":     {"failed"},
		"webhook_id": {webhookId.String()},
		"event_type": {"decision_created"},
		"limit":      {"25"},
		"offset_id":  {offsetId.String()},
	})

	q, err := bindWebhookDeliveryQuery(c)
	require.NoError(t, err)
	filters := q.Filters()

	assert.True(t, filters.From.Equal(from), "from: got %s", filters.From)
	assert.True(t, filters.To.Equal(to), "to: got %s", filters.To)
	require.NotNil(t, filters.Status)
	assert.Equal(t, models.WebhookDeliveryStatusFailed, *filters.Status)
	require.NotNil(t, filters.WebhookId)
	assert.Equal(t, webhookId, *filters.WebhookId)
	require.NotNil(t, filters.EventType)
	assert.Equal(t, "decision_created", *filters.EventType)
	require.NotNil(t, q.OffsetUuid())
	assert.Equal(t, offsetId, *q.OffsetUuid())
	assert.Equal(t, 25, q.Limit)
}

func TestBindWebhookDeliveryQuery_EmptyQuery(t *testing.T) {
	c := newWebhookDeliveryQueryContext(t, nil)

	q, err := bindWebhookDeliveryQuery(c)
	require.NoError(t, err)
	filters := q.Filters()

	assert.True(t, filters.From.IsZero())
	assert.True(t, filters.To.IsZero())
	assert.Nil(t, filters.Status)
	assert.Nil(t, filters.WebhookId)
	assert.Nil(t, filters.EventType)
	assert.Nil(t, q.OffsetUuid())
	assert.Equal(t, 0, q.Limit)
}

func TestBindWebhookDeliveryQuery_EmptyParamsAreAbsent(t *testing.T) {
	c := newWebhookDeliveryQueryContext(t, url.Values{
		"from": {""}, "to": {""}, "status": {""}, "webhook_id": {""},
		"event_type": {""}, "offset_id": {""}, "limit": {""},
	})

	q, err := bindWebhookDeliveryQuery(c)
	require.NoError(t, err)
	assert.Equal(t, models.WebhookDeliveryFilters{}, q.Filters())
	assert.Nil(t, q.OffsetUuid())
	assert.Equal(t, 0, q.Limit)
}

func TestBindWebhookDeliveryQuery_InvalidValues(t *testing.T) {
	cases := []struct {
		name   string
		params url.Values
	}{
		{"invalid status", url.Values{"status": {"done"}}},
		{"invalid webhook_id", url.Values{"webhook_id": {"not-a-uuid"}}},
		{"invalid offset_id", url.Values{"offset_id": {"not-a-uuid"}}},
		{"invalid from", url.Values{"from": {"2026-12-01"}}},
		{"invalid to", url.Values{"to": {"yesterday"}}},
		{"non-integer limit", url.Values{"limit": {"ten"}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newWebhookDeliveryQueryContext(t, tc.params)

			_, err := bindWebhookDeliveryQuery(c)
			require.Error(t, err)
			assert.True(t, errors.Is(err, models.BadParameterError), "expected BadParameterError, got %v", err)
		})
	}
}

func TestWebhookDeliveryRoutesDoNotConflictWithWebhookId(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	marker := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) { c.String(http.StatusOK, name) }
	}
	// Gin gives static segments precedence over params whatever the registration order.
	router.GET("/webhooks/deliveries", marker("list"))
	router.GET("/webhooks/deliveries/:delivery_id", marker("detail"))
	router.GET("/webhooks/:webhook_id", marker("webhook"))

	cases := map[string]string{
		"/webhooks/deliveries":                     "list",
		"/webhooks/deliveries/" + uuid.NewString(): "detail",
		"/webhooks/" + uuid.NewString():            "webhook",
	}
	for path, want := range cases {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, want, w.Body.String(), path)
	}
}
