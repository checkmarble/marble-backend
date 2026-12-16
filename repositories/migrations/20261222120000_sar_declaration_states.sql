-- +goose Up
-- +goose StatementBegin
-- The life cycle of a SAR: Pending and In review are current, Filed and
-- Cancelled are history. A state change never changes the document version.
ALTER TABLE sar_declarations
    ADD COLUMN status text NOT NULL DEFAULT 'pending'
        CONSTRAINT sar_declarations_status_check CHECK (status IN ('pending', 'in_review', 'filed', 'cancelled')),
    ADD COLUMN submitted_at timestamp with time zone,
    ADD COLUMN submitted_by uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN cancelled_at timestamp with time zone,
    ADD COLUMN cancelled_by uuid REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN cancel_reason text;

-- Before states, a case could hold several declarations: the newest stays
-- current, the others are cancelled (and any active generation jobs on them
-- are failed in the same statement so workers cannot write to cancelled rows).
WITH cancelled AS (
    UPDATE sar_declarations d
    SET status = 'cancelled',
        cancelled_at = now(),
        cancel_reason = 'Replaced by a newer SAR on the same case.'
    WHERE EXISTS (
        SELECT 1 FROM sar_declarations n
        WHERE n.case_id = d.case_id AND (n.created_at, n.id) > (d.created_at, d.id)
    )
    RETURNING d.id
)
UPDATE sar_generation_jobs
SET status = 'failed',
    error = 'Declaration cancelled during migration (replaced by a newer SAR on the same case).',
    updated_at = now()
WHERE declaration_id IN (SELECT id FROM cancelled)
  AND status IN ('pending', 'running');

-- At most one current (Pending or In review) SAR per case.
CREATE UNIQUE INDEX sar_declarations_one_current_per_case
    ON sar_declarations (case_id)
    WHERE status IN ('pending', 'in_review');

-- Every state change of a SAR, oldest first. note: the note sent for review,
-- the comment sent back or the cancel reason. export_id: the export filed.
CREATE TABLE sar_declaration_transitions (
    id uuid PRIMARY KEY,
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    action text NOT NULL
        CHECK (action IN ('send_for_review', 'recall', 'send_back', 'file', 'cancel')),
    from_status text NOT NULL,
    to_status text NOT NULL,
    actor_id uuid REFERENCES users(id) ON DELETE SET NULL,
    note text NOT NULL DEFAULT '',
    export_id uuid REFERENCES sar_declaration_exports(id) ON DELETE SET NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX sar_declaration_transitions_declaration_idx
    ON sar_declaration_transitions (declaration_id, created_at);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE sar_declaration_transitions;
DROP INDEX sar_declarations_one_current_per_case;
ALTER TABLE sar_declarations
    DROP COLUMN cancel_reason,
    DROP COLUMN cancelled_by,
    DROP COLUMN cancelled_at,
    DROP COLUMN submitted_by,
    DROP COLUMN submitted_at,
    DROP COLUMN status;
-- +goose StatementEnd
