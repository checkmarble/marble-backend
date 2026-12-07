-- +goose Up
-- +goose NO TRANSACTION

alter table webhook_deliveries
    add column organization_id uuid,
    add column event_type varchar,
    add column url text,
    add column last_attempt_at timestamptz;

create index concurrently if not exists idx_webhook_deliveries_org_created
    on webhook_deliveries (organization_id, created_at desc, id desc);

create index concurrently if not exists idx_webhook_deliveries_org_unsettled
    on webhook_deliveries (organization_id, created_at desc, id desc)
    where status in ('pending', 'failed');

create index concurrently if not exists idx_webhook_deliveries_org_event_type
    on webhook_deliveries (organization_id, event_type, created_at desc, id desc);

create index concurrently if not exists idx_webhook_deliveries_webhook_created
    on webhook_deliveries (webhook_id, created_at desc, id desc);

drop index concurrently if exists idx_webhook_deliveries_webhook;

-- +goose Down
-- +goose NO TRANSACTION

create index concurrently if not exists idx_webhook_deliveries_webhook
    on webhook_deliveries (webhook_id);

drop index concurrently if exists idx_webhook_deliveries_webhook_created;

drop index concurrently if exists idx_webhook_deliveries_org_event_type;

drop index concurrently if exists idx_webhook_deliveries_org_unsettled;

drop index concurrently if exists idx_webhook_deliveries_org_created;

alter table webhook_deliveries
    drop column last_attempt_at,
    drop column url,
    drop column event_type,
    drop column organization_id;
