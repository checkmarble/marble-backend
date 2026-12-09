-- +goose Up
CREATE TABLE sar_declarations (
    id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    case_id uuid NOT NULL REFERENCES cases(id) ON DELETE CASCADE,
    format_key text NOT NULL,
    document jsonb NOT NULL,
    version integer NOT NULL DEFAULT 1,
    analysis text NOT NULL DEFAULT '',
    extra_info text NOT NULL DEFAULT '',
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX sar_declarations_case_idx ON sar_declarations (case_id);

CREATE TABLE sar_org_format_settings (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    format_family text NOT NULL,
    "values" jsonb NOT NULL,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, format_family)
);

-- The file lives in the case-manager bucket of the configuration, like the
-- case files: only its key is stored.
CREATE TABLE sar_declaration_exports (
    id uuid PRIMARY KEY,
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    declaration_version integer NOT NULL,
    document jsonb NOT NULL,
    file_reference text NOT NULL DEFAULT '',
    sha256 text NOT NULL DEFAULT '',
    created_by uuid REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX sar_declaration_exports_declaration_idx ON sar_declaration_exports (declaration_id);

-- Objects selected for a declaration, each with its frozen snapshot.
-- source_decision_id: the decision the snapshot of a trigger object was copied
-- from (origin 'decision' only; no foreign key, the decision may be purged).
-- auto_added: the server added the object as a direct parent of an analyst
-- choice; it is context to read and cite, never declared on its own.
CREATE TABLE sar_declaration_selections (
    id uuid PRIMARY KEY,
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    table_name text NOT NULL,
    object_id text NOT NULL,
    snapshot jsonb NOT NULL,
    origin text NOT NULL CHECK (origin IN ('decision', 'ingested')),
    source_decision_id uuid,
    reached_from jsonb,
    auto_added boolean NOT NULL DEFAULT false,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT sar_declaration_selections_object_unique UNIQUE (declaration_id, table_name, object_id),
    CONSTRAINT sar_declaration_selections_source_decision CHECK ((origin = 'decision') = (source_decision_id IS NOT NULL))
);

-- Objects the analyst removed although the server had added them on its own:
-- later additions must not bring them back.
CREATE TABLE sar_declaration_selection_exclusions (
    declaration_id uuid NOT NULL REFERENCES sar_declarations(id) ON DELETE CASCADE,
    table_name text NOT NULL,
    object_id text NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (declaration_id, table_name, object_id)
);

-- +goose Down
DROP TABLE sar_declaration_selection_exclusions;
DROP TABLE sar_declaration_selections;
DROP TABLE sar_declaration_exports;
DROP TABLE sar_org_format_settings;
DROP TABLE sar_declarations;
