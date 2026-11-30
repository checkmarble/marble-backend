-- +goose Up
ALTER TABLE organizations
    ADD COLUMN session_max_age_seconds INTEGER,
    ADD COLUMN session_idle_timeout_seconds INTEGER;

-- +goose Down
ALTER TABLE organizations
    DROP COLUMN session_max_age_seconds,
    DROP COLUMN session_idle_timeout_seconds;
