-- +goose Up
-- +goose StatementBegin
-- Structured context (Analysis + Actions) and Complement link on SAR declarations.
ALTER TABLE sar_declarations
    ADD COLUMN structured_context jsonb,
    ADD COLUMN complement_of uuid REFERENCES sar_declarations(id) ON DELETE SET NULL,
    ADD COLUMN complement_of_receipt_reference text;

CREATE INDEX sar_declarations_complement_of_idx
    ON sar_declarations (complement_of)
    WHERE complement_of IS NOT NULL;

-- Linked case files and their SAR attachment metadata (one row per linked file).
CREATE TABLE sar_declaration_documents (
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    case_file_id uuid NOT NULL REFERENCES case_files(id) ON DELETE CASCADE,
    mime_type text NOT NULL DEFAULT '',
    size bigint,
    source text NOT NULL DEFAULT 'case_file'
        CHECK (source IN ('case_file', 'comment', 'screening', 'uploaded')),
    source_label text,
    delivery_mode text
        CHECK (delivery_mode IS NULL OR delivery_mode IN ('embedded_xml', 'zip_package', 'listed_only')),
    attachment_type text,
    label text,
    identity_details jsonb,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (declaration_id, case_file_id)
);

CREATE INDEX sar_declaration_documents_case_file_idx
    ON sar_declaration_documents (case_file_id);

-- Frozen documents and downloadable artifacts snapshot saved with each export.
ALTER TABLE sar_declaration_exports
    ADD COLUMN documents jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN artifacts jsonb NOT NULL DEFAULT '[]'::jsonb;

-- Expose the downloadable XML artifact for exports created before this migration.
UPDATE sar_declaration_exports
SET artifacts = jsonb_build_array(jsonb_build_object(
    'kind', 'xml',
    'file_name', declaration_id::text || '-' || id::text || '.xml',
    'download_path', '/sar-declarations/' || declaration_id::text || '/exports/' || id::text || '/download'
))
WHERE file_reference <> ''
  AND artifacts = '[]'::jsonb;

-- Per-section analyst and validator confidence ratings (never bumps SAR version).
CREATE TABLE sar_confidence_ratings (
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    section_key text NOT NULL,
    role text NOT NULL CHECK (role IN ('analyst', 'validator')),
    user_id uuid REFERENCES users(id) ON DELETE SET NULL,
    rating text NOT NULL CHECK (rating IN ('high', 'medium', 'low')),
    note text,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (declaration_id, section_key, role)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE sar_confidence_ratings;
ALTER TABLE sar_declaration_exports
    DROP COLUMN artifacts,
    DROP COLUMN documents;
DROP TABLE sar_declaration_documents;
DROP INDEX sar_declarations_complement_of_idx;
ALTER TABLE sar_declarations
    DROP COLUMN complement_of_receipt_reference,
    DROP COLUMN complement_of,
    DROP COLUMN structured_context;
-- +goose StatementEnd
