-- +goose Up
-- +goose StatementBegin
-- An `analysis` job drafts the Analysis section of the structured context
-- before the generation.
ALTER TABLE sar_generation_jobs DROP CONSTRAINT sar_generation_jobs_kind_check;
ALTER TABLE sar_generation_jobs
    ADD CONSTRAINT sar_generation_jobs_kind_check CHECK (kind IN ('generate', 'review', 'analysis'));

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

-- Every state change of a SAR, oldest first: who did it and when. note: the
-- cancel reason. export_id: the export filed.
CREATE TABLE sar_declaration_transitions (
    id uuid PRIMARY KEY,
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    action text NOT NULL CHECK (action IN ('file', 'cancel')),
    from_status text NOT NULL,
    to_status text NOT NULL,
    actor_id uuid REFERENCES users(id) ON DELETE SET NULL,
    note text NOT NULL DEFAULT '',
    export_id uuid REFERENCES sar_declaration_exports(id) ON DELETE SET NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX sar_declaration_transitions_declaration_idx
    ON sar_declaration_transitions (declaration_id, created_at);

-- The life cycle of a SAR: Pending is current, Filed and Cancelled are history.
-- A state change never changes the document version. The filing is recorded once
-- an analyst filed the exported XML on the regulator's platform: the export
-- sent, the receipt reference and the date the regulator received it, all set
-- together or none, plus the acknowledgment of receipt when one was uploaded.
-- structured_context holds the analysis, which leaves its own column.
ALTER TABLE sar_declarations
    ADD COLUMN status text NOT NULL DEFAULT 'pending'
        CONSTRAINT sar_declarations_status_check CHECK (status IN ('pending', 'filed', 'cancelled')),
    ADD COLUMN cancelled_at timestamp with time zone,
    ADD COLUMN cancel_reason text,
    ADD COLUMN structured_context jsonb,
    ADD COLUMN filed_export_id uuid REFERENCES sar_declaration_exports(id),
    ADD COLUMN receipt_reference text,
    ADD COLUMN filed_at date,
    ADD COLUMN acknowledgment_id uuid REFERENCES sar_declaration_acknowledgments(id),
    ADD CONSTRAINT sar_declarations_filing_check CHECK (
        num_nonnulls(filed_export_id, receipt_reference, filed_at) IN (0, 3)
        AND (acknowledgment_id IS NULL OR filed_export_id IS NOT NULL)
    ),
    DROP COLUMN analysis;

-- At most one current SAR per case.
CREATE UNIQUE INDEX sar_declarations_one_current_per_case
    ON sar_declarations (case_id)
    WHERE status = 'pending';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX sar_declarations_one_current_per_case;
ALTER TABLE sar_declarations
    DROP CONSTRAINT sar_declarations_filing_check,
    DROP COLUMN acknowledgment_id,
    DROP COLUMN filed_at,
    DROP COLUMN receipt_reference,
    DROP COLUMN filed_export_id,
    DROP COLUMN structured_context,
    DROP COLUMN cancel_reason,
    DROP COLUMN cancelled_at,
    DROP COLUMN status,
    ADD COLUMN analysis text NOT NULL DEFAULT '';
DROP TABLE sar_declaration_transitions;
DROP TABLE sar_declaration_acknowledgments;

DELETE FROM sar_generation_jobs WHERE kind = 'analysis';
ALTER TABLE sar_generation_jobs DROP CONSTRAINT sar_generation_jobs_kind_check;
ALTER TABLE sar_generation_jobs
    ADD CONSTRAINT sar_generation_jobs_kind_check CHECK (kind IN ('generate', 'review'));
-- +goose StatementEnd
