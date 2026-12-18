-- +goose Up
-- +goose StatementBegin
-- Acknowledgments of receipt the regulator sent back, optionally uploaded before
-- a SAR is marked as filed. The file is in the case manager bucket at
-- file_reference.
CREATE TABLE sar_declaration_acknowledgments (
    id uuid PRIMARY KEY,
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    file_name text NOT NULL,
    content_type text NOT NULL DEFAULT '',
    size bigint NOT NULL,
    file_reference text NOT NULL,
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX sar_declaration_acknowledgments_declaration_idx
    ON sar_declaration_acknowledgments (declaration_id);

-- The filing of a SAR, recorded once an analyst filed the exported XML on the
-- regulator's platform: the export sent, the receipt reference, the date the
-- regulator received it and when it was recorded, all set together or none,
-- plus the acknowledgment of receipt when one was uploaded.
ALTER TABLE sar_declarations
    ADD COLUMN filed_export_id uuid REFERENCES sar_declaration_exports(id),
    ADD COLUMN receipt_reference text,
    ADD COLUMN filed_at date,
    ADD COLUMN filed_by uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN filing_recorded_at timestamp with time zone,
    ADD COLUMN acknowledgment_id uuid REFERENCES sar_declaration_acknowledgments(id),
    ADD CONSTRAINT sar_declarations_filing_check CHECK (
        num_nonnulls(filed_export_id, receipt_reference, filed_at, filing_recorded_at) IN (0, 4)
        AND (acknowledgment_id IS NULL OR filed_export_id IS NOT NULL)
    );
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sar_declarations
    DROP CONSTRAINT sar_declarations_filing_check,
    DROP COLUMN acknowledgment_id,
    DROP COLUMN filing_recorded_at,
    DROP COLUMN filed_by,
    DROP COLUMN filed_at,
    DROP COLUMN receipt_reference,
    DROP COLUMN filed_export_id;
DROP TABLE sar_declaration_acknowledgments;
-- +goose StatementEnd
