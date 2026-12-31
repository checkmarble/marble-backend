package integration

import (
	"bytes"
	"context"
	"sort"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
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

// insertWebhook adds a second (or further) webhook to an existing organization.
func insertWebhook(t *testing.T, orgId uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pgPool.Exec(context.Background(), `
		INSERT INTO webhooks (id, organization_id, url, event_types)
		VALUES ($1, $2, 'https://example.com/hooks/marble', '{"decision.created"}')`,
		id, orgId)
	require.NoError(t, err)
	return id
}

// insertEvent inserts a webhook_events_v2 row with an explicit created_at.
func insertEvent(t *testing.T, orgId uuid.UUID, eventType string, eventData []byte, createdAt time.Time) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pgPool.Exec(context.Background(), `
		INSERT INTO webhook_events_v2 (id, organization_id, event_type, api_version, event_data, created_at)
		VALUES ($1, $2, $3, 'v1', $4, $5)`,
		id, orgId, eventType, eventData, createdAt)
	require.NoError(t, err)
	return id
}

// insertDelivery inserts a webhook_deliveries row with explicit log columns and created_at.
// A nil orgId stores NULL in organization_id, as rows created before the log columns do.
func insertDelivery(t *testing.T, orgId *uuid.UUID, webhookId, eventId uuid.UUID, status, eventType string,
	createdAt time.Time,
) uuid.UUID {
	t.Helper()
	id := uuid.New()
	url := "https://example.com/hooks/marble"
	_, err := pgPool.Exec(context.Background(), `
		INSERT INTO webhook_deliveries
			(id, webhook_event_id, webhook_id, status, attempts, organization_id, event_type, url, created_at, updated_at)
		VALUES ($1, $2, $3, $4, 0, $5, $6, $7, $8, $8)`,
		id, eventId, webhookId, status, orgId, eventType, url, createdAt)
	require.NoError(t, err)
	return id
}

// seedDelivery inserts an event and a delivery of the same org, both at createdAt.
func seedDelivery(t *testing.T, orgId, webhookId uuid.UUID, status, eventType string, createdAt time.Time) uuid.UUID {
	t.Helper()
	eventId := insertEvent(t, orgId, eventType, []byte(`{}`), createdAt)
	return insertDelivery(t, &orgId, webhookId, eventId, status, eventType, createdAt)
}

// sortIdsDesc sorts ids descending by their bytes, which matches Postgres uuid ordering.
func sortIdsDesc(ids []uuid.UUID) []uuid.UUID {
	sorted := append([]uuid.UUID(nil), ids...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i][:], sorted[j][:]) > 0
	})
	return sorted
}

func deliveryIds(deliveries []models.WebhookDelivery) []uuid.UUID {
	return pure_utils.Map(deliveries, func(d models.WebhookDelivery) uuid.UUID { return d.Id })
}

// walkPages lists every page of deliveries with the given page size and returns the ids in the order seen.
func walkPages(t *testing.T, orgId uuid.UUID, filters models.WebhookDeliveryFilters, limit int) []uuid.UUID {
	t.Helper()
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	var walked []uuid.UUID
	var offsetId *uuid.UUID
	for pages := 0; pages < 10; pages++ {
		page, err := repo.ListWebhookDeliveries(context.Background(), exec, orgId, filters, offsetId, limit)
		require.NoError(t, err)
		walked = append(walked, deliveryIds(page)...)
		if len(page) < limit {
			break
		}
		last := page[len(page)-1].Id
		offsetId = &last
	}
	return walked
}

func TestListWebhookDeliveries_OrderAndRange(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	from := base.Add(-time.Hour)
	to := base.Add(time.Hour)

	before := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(-2*time.Hour))
	atFrom := seedDelivery(t, orgId, webhookId, "success", "decision.created", from)
	older := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(-10*time.Minute))
	middle := seedDelivery(t, orgId, webhookId, "failed", "decision.created", base)
	newest := seedDelivery(t, orgId, webhookId, "pending", "decision.created", base.Add(30*time.Minute))
	atTo := seedDelivery(t, orgId, webhookId, "success", "decision.created", to)
	after := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(2*time.Hour))

	deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId,
		models.WebhookDeliveryFilters{From: from, To: to}, nil, 50)
	require.NoError(t, err)

	// Newest first, [From, To): From is included, To and anything outside the window are excluded.
	assert.Equal(t, []uuid.UUID{newest, middle, older, atFrom}, deliveryIds(deliveries))
	assert.NotContains(t, deliveryIds(deliveries), before)
	assert.NotContains(t, deliveryIds(deliveries), atTo)
	assert.NotContains(t, deliveryIds(deliveries), after)
}

func TestListWebhookDeliveries_Filters(t *testing.T) {
	bg := context.Background()
	orgId, webhookA := seedWebhookOrg(t)
	webhookB := insertWebhook(t, orgId)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour)}

	d1 := seedDelivery(t, orgId, webhookA, "success", "decision.created", base.Add(-10*time.Minute))
	d2 := seedDelivery(t, orgId, webhookA, "failed", "case.created", base.Add(-20*time.Minute))
	d3 := seedDelivery(t, orgId, webhookB, "pending", "decision.created", base.Add(-30*time.Minute))
	d4 := seedDelivery(t, orgId, webhookB, "failed", "decision.created", base.Add(-40*time.Minute))
	d5 := seedDelivery(t, orgId, webhookA, "failed", "decision.created", base.Add(-50*time.Minute))

	t.Run("status", func(t *testing.T) {
		status := models.WebhookDeliveryStatusFailed
		f := filters
		f.Status = &status
		deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId, f, nil, 50)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{d2, d4, d5}, deliveryIds(deliveries))
	})

	t.Run("invalid status", func(t *testing.T) {
		status := models.WebhookDeliveryStatus("x' OR '1'='1")
		f := filters
		f.Status = &status
		_, err := repo.ListWebhookDeliveries(bg, exec, orgId, f, nil, 50)
		require.Error(t, err)
		assert.True(t, errors.Is(err, models.BadParameterError), "got: %v", err)
	})

	t.Run("invalid limit", func(t *testing.T) {
		_, err := repo.ListWebhookDeliveries(bg, exec, orgId, filters, nil, 0)
		require.Error(t, err)
		assert.True(t, errors.Is(err, models.BadParameterError), "got: %v", err)
	})

	t.Run("webhook id", func(t *testing.T) {
		f := filters
		f.WebhookId = &webhookA
		deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId, f, nil, 50)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{d1, d2, d5}, deliveryIds(deliveries))
	})

	t.Run("event type", func(t *testing.T) {
		eventType := "decision.created"
		f := filters
		f.EventType = &eventType
		deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId, f, nil, 50)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{d1, d3, d4, d5}, deliveryIds(deliveries))
	})

	t.Run("combined", func(t *testing.T) {
		status := models.WebhookDeliveryStatusFailed
		eventType := "decision.created"
		f := filters
		f.Status = &status
		f.WebhookId = &webhookA
		f.EventType = &eventType
		deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId, f, nil, 50)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{d5}, deliveryIds(deliveries))
	})
}

func TestListWebhookDeliveries_PaginationAcrossTies(t *testing.T) {
	orgId, webhookId := seedWebhookOrg(t)

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour)}

	// Several rows share the exact same created_at: only the id tie-breaker orders them.
	var all []uuid.UUID
	for range 5 {
		all = append(all, seedDelivery(t, orgId, webhookId, "success", "decision.created", base))
	}
	// One row with a different timestamp, to check the tie block sits in the right place.
	newer := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(time.Minute))
	all = append(all, newer)

	walked := walkPages(t, orgId, filters, 2)

	// Expected: newest timestamp first, then the tied rows by id DESC, each exactly once.
	expected := append([]uuid.UUID{newer}, sortIdsDesc(all[:5])...)
	assert.Equal(t, expected, walked)
	assert.Len(t, walked, len(all), "no duplicate or skipped rows across pages")
}

func TestListWebhookDeliveries_ExcludesNullOrgAndOtherOrg(t *testing.T) {
	bg := context.Background()
	orgA, webhookA := seedWebhookOrg(t)
	orgB, webhookB := seedWebhookOrg(t)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour)}

	own := seedDelivery(t, orgA, webhookA, "success", "decision.created", base)

	// Legacy row: organization_id NULL, but in the range and linked to org A's webhook.
	legacyEvent := insertEvent(t, orgA, "decision.created", []byte(`{}`), base)
	insertDelivery(t, nil, webhookA, legacyEvent, "success", "decision.created", base)

	// Row of another organization, in the range.
	seedDelivery(t, orgB, webhookB, "success", "decision.created", base)

	deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgA, filters, nil, 50)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{own}, deliveryIds(deliveries))
}

func TestListWebhookDeliveries_ForeignOrUnknownOffsetIdRejected(t *testing.T) {
	bg := context.Background()
	orgA, webhookA := seedWebhookOrg(t)
	orgB, webhookB := seedWebhookOrg(t)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour)}

	seedDelivery(t, orgA, webhookA, "success", "decision.created", base)
	foreign := seedDelivery(t, orgB, webhookB, "success", "decision.created", base.Add(-time.Minute))

	t.Run("offset id of another organization", func(t *testing.T) {
		deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgA, filters, &foreign, 50)
		require.Error(t, err)
		assert.True(t, errors.Is(err, models.BadParameterError), "got: %v", err)
		assert.Empty(t, deliveries, "must never return rows of another organization")
	})

	t.Run("unknown offset id", func(t *testing.T) {
		unknown := uuid.New()
		deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgA, filters, &unknown, 50)
		require.Error(t, err)
		assert.True(t, errors.Is(err, models.BadParameterError), "got: %v", err)
		assert.Empty(t, deliveries)
	})
}

func TestListWebhookDeliveries_OffsetOutsideRange(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	// The client narrowed the range: the offset row is newer than To.
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour)}

	inRange1 := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(30*time.Minute))
	inRange2 := seedDelivery(t, orgId, webhookId, "success", "decision.created", base)
	inRange3 := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(-10*time.Minute))
	offsetRow := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(2*time.Hour))

	deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId, filters, &offsetRow, 50)
	require.NoError(t, err)

	for _, d := range deliveries {
		assert.False(t, d.CreatedAt.Before(filters.From), "row before From returned")
		assert.True(t, d.CreatedAt.Before(filters.To), "row at or after To returned")
	}
	assert.Equal(t, []uuid.UUID{inRange1, inRange2, inRange3}, deliveryIds(deliveries))
}

func TestGetWebhookDeliveryWithEvent(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	eventData := []byte(`{"id":"decision-1","score":42}`)
	eventId := insertEvent(t, orgId, "decision.created", eventData, base)
	deliveryId := insertDelivery(t, &orgId, webhookId, eventId, "failed", "decision.created", base)

	detail, err := repo.GetWebhookDeliveryWithEvent(bg, exec, deliveryId)
	require.NoError(t, err)
	delivery := detail.Delivery

	assert.Equal(t, deliveryId, delivery.Id)
	assert.Equal(t, eventId, delivery.WebhookEventId)
	assert.Equal(t, webhookId, delivery.WebhookId)
	assert.Equal(t, models.WebhookDeliveryStatusFailed, delivery.Status)
	require.NotNil(t, delivery.OrganizationId)
	assert.Equal(t, orgId, *delivery.OrganizationId)
	require.NotNil(t, delivery.EventType)
	assert.Equal(t, "decision.created", *delivery.EventType)
	assert.JSONEq(t, string(eventData), string(detail.EventData))
}

func TestGetWebhookDeliveryWithEvent_NotFound(t *testing.T) {
	bg := context.Background()
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	_, err := repo.GetWebhookDeliveryWithEvent(bg, exec, uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, models.NotFoundError), "got: %v", err)
}

func TestListWebhookDeliveries_PaginationWithStatusFilter(t *testing.T) {
	orgId, webhookId := seedWebhookOrg(t)

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	status := models.WebhookDeliveryStatusFailed
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour), Status: &status}

	var failed []uuid.UUID
	for i := 0; i < 5; i++ {
		failed = append(failed, seedDelivery(t, orgId, webhookId, "failed", "decision.created", base.Add(-time.Duration(i)*time.Minute)))
		seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(-time.Duration(i)*time.Minute))
	}

	assert.Equal(t, failed, walkPages(t, orgId, filters, 2))
}

func TestListWebhookDeliveries_OffsetOlderThanFrom(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)
	exec := testUsecases.NewExecutorFactory().NewExecutor()
	repo := testUsecases.Repositories.MarbleDbRepository

	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	filters := models.WebhookDeliveryFilters{From: base.Add(-time.Hour), To: base.Add(time.Hour)}

	seedDelivery(t, orgId, webhookId, "success", "decision.created", base)
	old := seedDelivery(t, orgId, webhookId, "success", "decision.created", base.Add(-3*time.Hour))

	deliveries, err := repo.ListWebhookDeliveries(bg, exec, orgId, filters, &old, 50)
	require.NoError(t, err)
	assert.Empty(t, deliveries)
}

func TestGetDelivery_OtherOrgForbidden(t *testing.T) {
	bg := context.Background()
	orgA, _ := seedWebhookOrg(t)
	orgB, webhookB := seedWebhookOrg(t)
	deliveryB := seedDelivery(t, orgB, webhookB, "failed", "decision.created", time.Now().Add(-time.Hour))

	creds := models.Credentials{
		ActorIdentity:  models.Identity{UserId: "webhook-delivery-test-user"},
		OrganizationId: orgA,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}
	uc := generateUsecaseWithCreds(testUsecases, creds)
	usecase := uc.NewWebhooksUsecase()

	// The caller belongs to orgA and asks for a delivery of orgB: the delivery must not be returned.
	_, err := usecase.GetDelivery(bg, orgA, deliveryB)
	assert.ErrorIs(t, err, models.ForbiddenError)
}

func TestGetDelivery_NullOrgNotFound(t *testing.T) {
	bg := context.Background()
	orgA, webhookA := seedWebhookOrg(t)

	// A delivery created before the log columns existed: organization_id is NULL.
	now := time.Now()
	eventId := insertEvent(t, orgA, "decision.created", []byte(`{}`), now)
	legacyDeliveryId := insertDelivery(t, nil, webhookA, eventId, "success", "decision.created", now)

	creds := models.Credentials{
		ActorIdentity:  models.Identity{UserId: "webhook-delivery-test-user"},
		OrganizationId: orgA,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}
	uc := generateUsecaseWithCreds(testUsecases, creds)
	usecase := uc.NewWebhooksUsecase()

	_, err := usecase.GetDelivery(bg, orgA, legacyDeliveryId)
	assert.ErrorIs(t, err, models.NotFoundError)
}

func TestListDeliveries_FilterOnDeletedWebhook(t *testing.T) {
	bg := context.Background()
	orgId, webhookId := seedWebhookOrg(t)
	deliveryId := seedDelivery(t, orgId, webhookId, "failed", "decision.created", time.Now().Add(-time.Hour))

	// The endpoint is soft-deleted after the delivery: its deliveries stay in the log.
	_, err := pgPool.Exec(bg, "UPDATE webhooks SET deleted_at = now() WHERE id = $1", webhookId)
	require.NoError(t, err)

	creds := models.Credentials{
		ActorIdentity:  models.Identity{UserId: "webhook-delivery-test-user"},
		OrganizationId: orgId,
		RoleBindings:   models.NativeRoleBindings([]models.Role{models.ADMIN}),
	}
	uc := generateUsecaseWithCreds(testUsecases, creds)
	usecase := uc.NewWebhooksUsecase()

	page, err := usecase.ListDeliveries(bg, orgId, models.WebhookDeliveryFilters{WebhookId: &webhookId}, nil, 10)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{deliveryId}, deliveryIds(page.Items))
}
