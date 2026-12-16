-- +goose Up
-- +goose StatementBegin
-- The organization's mapping of its data model to the facts of a SAR: for a
-- table, the kind of item its objects are declared as (natural_person,
-- legal_person, transaction…) and, per field, the fact it feeds (a kind of item
-- and the chain of fact keys below it). A table without a row here uses the
-- defaults the backend derives from the semantic types of the data model; a
-- row replaces them for that table. Facts are format-agnostic: a format that
-- has no such fact does not use the mapping.
CREATE TABLE sar_table_mappings (
    organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    table_name text NOT NULL,
    item_kind text NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (organization_id, table_name)
);

CREATE TABLE sar_field_mappings (
    organization_id uuid NOT NULL,
    table_name text NOT NULL,
    field_name text NOT NULL,
    item_kind text NOT NULL,
    fact_path text NOT NULL,
    PRIMARY KEY (organization_id, table_name, field_name),
    FOREIGN KEY (organization_id, table_name)
        REFERENCES sar_table_mappings(organization_id, table_name) ON DELETE CASCADE
);

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE sar_field_mappings;
DROP TABLE sar_table_mappings;
-- +goose StatementEnd
