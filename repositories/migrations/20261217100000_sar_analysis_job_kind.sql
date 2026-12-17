-- +goose Up
-- +goose StatementBegin
-- An `analysis` job drafts the Analysis section of the structured context
-- before the generation.
ALTER TABLE sar_generation_jobs DROP CONSTRAINT sar_generation_jobs_kind_check;
ALTER TABLE sar_generation_jobs
    ADD CONSTRAINT sar_generation_jobs_kind_check CHECK (kind IN ('generate', 'review', 'analysis'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM sar_generation_jobs WHERE kind = 'analysis';
ALTER TABLE sar_generation_jobs DROP CONSTRAINT sar_generation_jobs_kind_check;
ALTER TABLE sar_generation_jobs
    ADD CONSTRAINT sar_generation_jobs_kind_check CHECK (kind IN ('generate', 'review'));
-- +goose StatementEnd
