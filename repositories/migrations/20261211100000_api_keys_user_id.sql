-- +goose Up
-- +goose StatementBegin

-- A non-null user_id makes the key a personal access token of that user. Its
-- permissions are stored on the key, and only apply as far as the user holds
-- them. Other API keys get their permissions from their grants.
alter table api_keys
    add column user_id uuid references users (id),
    add column permissions text[] not null default '{}';

create index api_keys_user_id_idx on api_keys (user_id) where user_id is not null;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

drop index api_keys_user_id_idx;

alter table api_keys
    drop column permissions,
    drop column user_id;

-- +goose StatementEnd
