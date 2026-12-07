-- +goose Up
-- +goose StatementBegin
-- The narrative the Case Agent drafts from the case when the analyst wrote no
-- analysis (the generation no longer requires one). Kept on the declaration:
-- completing a SAR takes time, with back and forth before it is filed.
ALTER TABLE sar_declarations
    ADD COLUMN narrative_draft text NOT NULL DEFAULT '',
    ADD COLUMN narrative_drafted_at timestamp with time zone;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sar_declarations
    DROP COLUMN narrative_drafted_at,
    DROP COLUMN narrative_draft;
-- +goose StatementEnd
