-- +goose Up
-- +goose StatementBegin
-- A question the final review replaced by a finding is closed as replaced.
ALTER TABLE sar_declaration_questions DROP CONSTRAINT sar_declaration_questions_status_check;
ALTER TABLE sar_declaration_questions ADD CONSTRAINT sar_declaration_questions_status_check
    CHECK (status IN ('open', 'resolved', 'dismissed', 'replaced'));

-- Start of the current streak of LLM rate limits of a job (null outside a streak).
ALTER TABLE sar_generation_jobs ADD COLUMN rate_limited_since timestamp with time zone;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sar_generation_jobs DROP COLUMN rate_limited_since;

UPDATE sar_declaration_questions SET status = 'dismissed' WHERE status = 'replaced';
ALTER TABLE sar_declaration_questions DROP CONSTRAINT sar_declaration_questions_status_check;
ALTER TABLE sar_declaration_questions ADD CONSTRAINT sar_declaration_questions_status_check
    CHECK (status IN ('open', 'resolved', 'dismissed'));
-- +goose StatementEnd
