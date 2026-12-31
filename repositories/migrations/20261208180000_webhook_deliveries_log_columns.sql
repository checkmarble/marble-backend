-- +goose Up
-- +goose NO TRANSACTION

-- Every statement is re-runnable: if the process dies half-way (goose does not record the version
-- for a NO TRANSACTION migration), the next run can start over. Each index is dropped before being
-- created so that an INVALID index left by an interrupted concurrent build is always rebuilt.

alter table webhook_deliveries
    add column if not exists organization_id uuid,
    add column if not exists event_type varchar,
    add column if not exists url text,
    add column if not exists last_attempt_at timestamptz;

drop index concurrently if exists idx_webhook_deliveries_org_created;
create index concurrently idx_webhook_deliveries_org_created
    on webhook_deliveries (organization_id, created_at desc, id desc);

drop index concurrently if exists idx_webhook_deliveries_org_unsettled;
create index concurrently idx_webhook_deliveries_org_unsettled
    on webhook_deliveries (organization_id, created_at desc, id desc)
    where status in ('pending', 'failed');

drop index concurrently if exists idx_webhook_deliveries_org_event_type;
create index concurrently idx_webhook_deliveries_org_event_type
    on webhook_deliveries (organization_id, event_type, created_at desc, id desc);

drop index concurrently if exists idx_webhook_deliveries_webhook_created;
create index concurrently idx_webhook_deliveries_webhook_created
    on webhook_deliveries (webhook_id, created_at desc, id desc);

drop index concurrently if exists idx_webhook_deliveries_webhook;

-- +goose Down
-- +goose NO TRANSACTION

drop index concurrently if exists idx_webhook_deliveries_webhook;
create index concurrently idx_webhook_deliveries_webhook
    on webhook_deliveries (webhook_id);

drop index concurrently if exists idx_webhook_deliveries_webhook_created;

drop index concurrently if exists idx_webhook_deliveries_org_event_type;

drop index concurrently if exists idx_webhook_deliveries_org_unsettled;

drop index concurrently if exists idx_webhook_deliveries_org_created;

alter table webhook_deliveries
    drop column if exists last_attempt_at,
    drop column if exists url,
    drop column if exists event_type,
    drop column if exists organization_id;
