package integration

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/checkmarble/marble-backend/models"
	"github.com/checkmarble/marble-backend/pure_utils"
	"github.com/checkmarble/marble-backend/utils"
)

func TestListWebhookDeliveries(t *testing.T) {
	bg := context.Background()
	tenantId, orgA, orgB := uuid.New(), uuid.New(), uuid.New()
	w1, w2, w3 := uuid.New(), uuid.New(), uuid.New()

	_, err := pgPool.Exec(bg, "INSERT INTO tenants (id, name) VALUES ($1, $2)", tenantId, tenantId.String())
	require.NoError(t, err)
	for _, org := range []uuid.UUID{orgA, orgB} {
		_, err = pgPool.Exec(bg, "INSERT INTO organizations (id, name, tenant_id) VALUES ($1, $2, $3)",
			org, org.String(), tenantId)
		require.NoError(t, err)
	}
	for _, w := range []struct {
		id, org uuid.UUID
		deleted bool
	}{{w1, orgA, false}, {w2, orgA, true}, {w3, orgB, false}} {
		_, err = pgPool.Exec(bg, `INSERT INTO webhooks (id, organization_id, url, deleted_at)
			VALUES ($1, $2, 'https://example.com/hook', CASE WHEN $3 THEN now() END)`, w.id, w.org, w.deleted)
		require.NoError(t, err)
	}

	now := time.Now()
	payload := `{"hello": "world"}`
	seedEvent := func(org uuid.UUID, eventType string, at time.Time) uuid.UUID {
		id := pure_utils.NewId()
		_, err := pgPool.Exec(bg, `INSERT INTO webhook_events_v2 (id, organization_id, event_type, event_data, created_at)
			VALUES ($1, $2, $3, $4, $5)`, id, org, eventType, payload, at)
		require.NoError(t, err)
		return id
	}
	seedDelivery := func(event, webhook uuid.UUID, status string) uuid.UUID {
		id := pure_utils.NewId()
		_, err := pgPool.Exec(bg, `INSERT INTO webhook_deliveries (id, webhook_event_id, webhook_id, status)
			VALUES ($1, $2, $3, $4)`, id, event, webhook, status)
		require.NoError(t, err)
		return id
	}
	e1 := seedEvent(orgA, "decision.created", now.Add(-time.Hour))
	d1 := seedDelivery(e1, w1, "success")
	d2 := seedDelivery(e1, w2, "failed")
	e2 := seedEvent(orgA, "case.updated", now.Add(-2*time.Hour))
	d3 := seedDelivery(e2, w1, "failed")
	e3 := seedEvent(orgA, "decision.created", now.Add(-10*24*time.Hour))
	d4 := seedDelivery(e3, w1, "failed")
	e4 := seedEvent(orgB, "decision.created", now.Add(-time.Hour))
	d5 := seedDelivery(e4, w3, "failed")

	repo := testUsecases.Repositories.MarbleDbRepository
	exec := testUsecases.NewExecutorFactory().NewExecutor()

	list := func(t *testing.T, f models.WebhookDeliveryFilters) []uuid.UUID {
		t.Helper()
		f.OrganizationId = orgA
		if f.Limit == 0 {
			f.Limit = 10
		}
		rows, err := repo.ListWebhookDeliveries(bg, exec, f.WithDefaults(now))
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.Delivery.Id)
			assert.Empty(t, r.Event.EventData)
			assert.Equal(t, orgA, r.Event.OrganizationId)
			assert.Equal(t, r.Delivery.WebhookEventId, r.Event.Id)
		}
		return ids
	}

	t.Run("default window", func(t *testing.T) {
		assert.Equal(t, []uuid.UUID{d2, d1, d3}, list(t, models.WebhookDeliveryFilters{}))
	})
	t.Run("status", func(t *testing.T) {
		assert.Equal(t, []uuid.UUID{d2, d3}, list(t, models.WebhookDeliveryFilters{
			Status: utils.Ptr(models.WebhookDeliveryStatusFailed),
		}))
	})
	t.Run("webhook", func(t *testing.T) {
		assert.Equal(t, []uuid.UUID{d1, d3}, list(t, models.WebhookDeliveryFilters{WebhookId: &w1}))
	})
	t.Run("event type", func(t *testing.T) {
		assert.Equal(t, []uuid.UUID{d3}, list(t, models.WebhookDeliveryFilters{EventType: utils.Ptr("case.updated")}))
	})
	t.Run("wider window", func(t *testing.T) {
		assert.Contains(t, list(t, models.WebhookDeliveryFilters{From: now.Add(-11 * 24 * time.Hour)}), d4)
	})
	t.Run("pagination", func(t *testing.T) {
		var all []uuid.UUID
		var after *uuid.UUID
		for range 5 {
			page := list(t, models.WebhookDeliveryFilters{Limit: 1, After: after})
			if len(page) == 0 {
				break
			}
			all = append(all, page...)
			after = &page[0]
		}
		assert.Equal(t, []uuid.UUID{d2, d1, d3}, all)
	})
	t.Run("cursor from another organization", func(t *testing.T) {
		_, err := repo.ListWebhookDeliveries(bg, exec, models.WebhookDeliveryFilters{
			OrganizationId: orgA, From: now.Add(-7 * 24 * time.Hour), To: now, Limit: 10, After: &d5,
		})
		assert.ErrorIs(t, err, models.BadParameterError)
	})
	t.Run("get with event", func(t *testing.T) {
		got, err := repo.GetWebhookDeliveryWithEvent(bg, exec, d1)
		require.NoError(t, err)
		assert.JSONEq(t, payload, string(got.Event.EventData))
		assert.Equal(t, orgA, got.Event.OrganizationId)
		assert.Equal(t, d1, got.Delivery.Id)

		_, err = repo.GetWebhookDeliveryWithEvent(bg, exec, uuid.New())
		assert.ErrorIs(t, err, models.NotFoundError)
	})
	t.Run("reset for replay", func(t *testing.T) {
		ok, err := repo.ResetWebhookDeliveryForReplay(bg, exec, d3)
		require.NoError(t, err)
		assert.True(t, ok)
		got, err := repo.GetWebhookDelivery(bg, exec, d3)
		require.NoError(t, err)
		assert.Equal(t, models.WebhookDeliveryStatusPending, got.Status)
		assert.Nil(t, got.NextRetryAt)

		ok, err = repo.ResetWebhookDeliveryForReplay(bg, exec, d3)
		require.NoError(t, err)
		assert.False(t, ok)
	})
}
