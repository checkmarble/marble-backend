package models

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestWebhookDeliveryFilters(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	t.Run("defaults: to=now, from=to-7d, limit=25", func(t *testing.T) {
		f := WebhookDeliveryFilters{}.WithDefaults(now)
		assert.Equal(t, now, f.To)
		assert.Equal(t, now.Add(-7*24*time.Hour), f.From)
		assert.Equal(t, 25, f.Limit)
		assert.NoError(t, f.Validate())
	})
	t.Run("from defaults relative to an explicit to", func(t *testing.T) {
		to := now.Add(-48 * time.Hour)
		f := WebhookDeliveryFilters{To: to}.WithDefaults(now)
		assert.Equal(t, to.Add(-7*24*time.Hour), f.From)
	})
	t.Run("exactly 30 days is accepted", func(t *testing.T) {
		f := WebhookDeliveryFilters{From: now.Add(-30 * 24 * time.Hour), To: now}.WithDefaults(now)
		assert.NoError(t, f.Validate())
	})
	t.Run("more than 30 days is rejected", func(t *testing.T) {
		f := WebhookDeliveryFilters{From: now.Add(-30*24*time.Hour - time.Second), To: now}.WithDefaults(now)
		assert.ErrorIs(t, f.Validate(), BadParameterError)
	})
	t.Run("from after to is rejected", func(t *testing.T) {
		f := WebhookDeliveryFilters{From: now, To: now.Add(-time.Hour)}.WithDefaults(now)
		assert.ErrorIs(t, f.Validate(), BadParameterError)
	})
	t.Run("limit above 100 is rejected", func(t *testing.T) {
		f := WebhookDeliveryFilters{Limit: 101}.WithDefaults(now)
		assert.ErrorIs(t, f.Validate(), BadParameterError)
	})
	t.Run("unknown status is rejected", func(t *testing.T) {
		status := WebhookDeliveryStatus("lost")
		f := WebhookDeliveryFilters{Status: &status}.WithDefaults(now)
		assert.ErrorIs(t, f.Validate(), BadParameterError)
	})
}
