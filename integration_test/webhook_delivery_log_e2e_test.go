package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gavv/httpexpect/v2"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type receivedWebhook struct {
	body           []byte
	idempotencyKey string
}

// testWebhookDeliveryLog is a sub-section of TestApiEndToEnd: it registers a webhook before the decision
// is created (so the decision triggers a delivery), then exercises the delivery log API (list, detail, replay).
func testWebhookDeliveryLog(
	t *testing.T,
	authOrgAdmin, authOrgViewer, authApiKey *httpexpect.Expect,
	scenarioId string,
) {
	ctx := context.Background()

	// Webhook receiver: records deliveries (webhook POSTs carry the Webhook-Event-Id header, endpoint pings do not)
	// and answers with a status code the test can switch.
	var (
		mu       sync.Mutex
		received []receivedWebhook
	)
	var status atomic.Int32
	status.Store(http.StatusOK)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Webhook-Event-Id") != "" {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			received = append(received, receivedWebhook{body: body, idempotencyKey: r.Header.Get("Webhook-Idempotency-Key")})
			mu.Unlock()
			w.WriteHeader(int(status.Load()))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()
	receivedCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(received)
	}

	// The per-organization River queue is normally added by the worker's org queue watcher (addMissingQueues),
	// which does not run in this test, so we add it ourselves.
	var orgId string
	require.NoError(t, pgPool.QueryRow(ctx, "SELECT id FROM organizations WHERE name = 'test-org'").Scan(&orgId))
	require.NoError(t, riverClient.Queues().Add(orgId, river.QueueConfig{MaxWorkers: 3}))

	// 1. Ingest data and create decisions (no webhook is registered yet, so they produce no delivery)
	ingestAndCreateDecision(authApiKey, scenarioId)
	// Their dispatch jobs must be done before registering the webhook, or they would fan out to it.
	// (The helper creates 2 decisions, hence 2 events.) The wait is scoped to this org's queue, so it does not
	// depend on what other tests emitted.
	require.Eventually(t, func() bool {
		jobs, err := riverClient.JobList(ctx, river.NewJobListParams().Queues(orgId).Kinds("webhook_dispatch"))
		if err != nil || len(jobs.Jobs) < 2 {
			return false
		}
		for _, j := range jobs.Jobs {
			if j.State != rivertype.JobStateCompleted {
				return false
			}
		}
		return true
	}, 10*time.Second, 50*time.Millisecond)

	// 2. Register the webhook, then create a single decision, and wait for its delivery.
	// (River job counts are cumulative across the suite, so we wait on the delivery state through the API.)
	authOrgAdmin.POST("/webhooks").
		WithJSON(map[string]any{"url": receiver.URL, "event_types": []string{"decision.created"}}).
		Expect().Status(http.StatusCreated)
	authApiKey.POST("/v1/decisions").
		WithJSON(map[string]any{"scenario_id": scenarioId, "object_type": "transactions", "trigger_object": map[string]any{
			"object_id":      "my-unique-id",
			"updated_at":     "2024-01-01T00:00:00Z",
			"account_id":     "my-account-id",
			"amount":         100,
			"status":         "validated",
			"transaction_at": "2024-01-01T00:00:00Z",
		}}).
		Expect().Status(http.StatusOK)
	require.Eventually(t, func() bool {
		deliveries := authOrgAdmin.GET("/webhooks/deliveries").
			Expect().Status(http.StatusOK).JSON().Object().Value("deliveries").Array()
		return deliveries.Length().Raw() == 1 && deliveries.Value(0).Object().Value("status").String().Raw() == "success"
	}, 15*time.Second, 100*time.Millisecond)

	// 3. The delivery log shows exactly one successful delivery
	list := authOrgAdmin.GET("/webhooks/deliveries").
		Expect().Status(http.StatusOK).JSON().Object()
	list.Value("has_next_page").Boolean().IsFalse()
	deliveries := list.Value("deliveries").Array()
	deliveries.Length().IsEqual(1)
	delivery := deliveries.Value(0).Object()
	delivery.Value("status").String().IsEqual("success")
	delivery.Value("attempts").Number().IsEqual(1)
	delivery.Value("url").String().IsEqual(receiver.URL)
	delivery.Value("event_type").String().IsEqual("decision.created")
	deliveryId := delivery.Value("id").String().NotEmpty().Raw()
	require.Equal(t, 1, receivedCount())

	// 4. The detail exposes the payload that was actually sent
	detail := authOrgAdmin.GET("/webhooks/deliveries/{id}", deliveryId).
		Expect().Status(http.StatusOK).JSON().Object().Value("delivery").Object()
	detail.Value("id").String().IsEqual(deliveryId)
	detail.Value("api_version").String().NotEmpty()
	detailPayload, err := json.Marshal(detail.Value("payload").Raw())
	require.NoError(t, err)
	mu.Lock()
	first := received[0]
	mu.Unlock()
	assert.JSONEq(t, string(first.body), string(detailPayload))
	require.NotEmpty(t, first.idempotencyKey)

	// 5. Replay while the endpoint is failing: one more attempt, failed, same idempotency key
	status.Store(http.StatusServiceUnavailable)
	authOrgAdmin.POST("/webhooks/deliveries/{id}/replay", deliveryId).
		Expect().Status(http.StatusOK).JSON().Object().Value("delivery").Object().
		Value("id").String().IsEqual(deliveryId)

	require.Eventually(t, func() bool {
		d := authOrgAdmin.GET("/webhooks/deliveries/{id}", deliveryId).
			Expect().Status(http.StatusOK).JSON().Object().Value("delivery").Object()
		return d.Value("status").String().Raw() == "failed"
	}, 15*time.Second, 100*time.Millisecond)

	detail = authOrgAdmin.GET("/webhooks/deliveries/{id}", deliveryId).
		Expect().Status(http.StatusOK).JSON().Object().Value("delivery").Object()
	detail.Value("status").String().IsEqual("failed")
	detail.Value("attempts").Number().IsEqual(2)
	detail.Value("last_response_status").Number().IsEqual(http.StatusServiceUnavailable)
	detail.Value("next_retry_at").IsNull()
	require.Equal(t, 2, receivedCount())
	mu.Lock()
	second := received[1]
	mu.Unlock()
	assert.Equal(t, first.idempotencyKey, second.idempotencyKey)

	// A replayed delivery stays failed: no automatic retry is scheduled
	require.Never(t, func() bool { return receivedCount() != 2 }, 3*time.Second, 200*time.Millisecond)

	// 6. Status filters
	failed := authOrgAdmin.GET("/webhooks/deliveries").WithQuery("status", "failed").
		Expect().Status(http.StatusOK).JSON().Object().Value("deliveries").Array()
	failed.Length().IsEqual(1)
	failed.Value(0).Object().Value("id").String().IsEqual(deliveryId)
	authOrgAdmin.GET("/webhooks/deliveries").WithQuery("status", "success").
		Expect().Status(http.StatusOK).JSON().Object().Value("deliveries").Array().IsEmpty()

	// 7. Error cases
	authOrgViewer.GET("/webhooks/deliveries").Expect().Status(http.StatusForbidden)
	authOrgAdmin.GET("/webhooks/deliveries/not-a-uuid").Expect().Status(http.StatusNotFound)
	authOrgAdmin.GET("/webhooks/deliveries").WithQuery("status", "lost").Expect().Status(http.StatusBadRequest)
}
