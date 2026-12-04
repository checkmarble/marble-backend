-- +goose Up
-- +goose NO TRANSACTION
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS url TEXT;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_webhook_events_v2_org_created ON webhook_events_v2 (organization_id, created_at DESC);
DROP INDEX CONCURRENTLY IF EXISTS idx_webhook_events_v2_org;

-- +goose Down
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_webhook_events_v2_org ON webhook_events_v2 (organization_id);
DROP INDEX CONCURRENTLY IF EXISTS idx_webhook_events_v2_org_created;
ALTER TABLE webhook_deliveries DROP COLUMN IF EXISTS url;
