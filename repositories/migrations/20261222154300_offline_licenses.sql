-- +goose Up
-- +goose StatementBegin

create table offline_licenses (
    id uuid primary key,
    license_id uuid not null references licenses (id),
    kid text not null,
    signed_at timestamptz not null,
    expiration_date timestamptz not null,
    entitlements jsonb not null,
    signed_by uuid not null references users (id),
    token text not null
);

create index idx_offline_licenses_license_id on offline_licenses (license_id, signed_at desc);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

drop table offline_licenses;

-- +goose StatementEnd
