-- +goose Up
-- +goose StatementBegin
-- Fingerprint of the rated section, to tell when it changed since it was
-- rated. Ratings recorded before have none: they read as outdated.
ALTER TABLE sar_confidence_ratings
    ADD COLUMN content_hash text NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sar_confidence_ratings
    DROP COLUMN content_hash;
-- +goose StatementEnd
