-- +goose Up
-- +goose StatementBegin
alter table scenario_iterations
    add column version_note text,
    add column committed_at timestamp with time zone,
    add column committed_by uuid,
    add constraint fk_scenario_iterations_committed_by foreign key (committed_by) references users (id) on delete set null;

alter table scenario_publications
    add column published_by uuid,
    add constraint fk_scenario_publications_published_by foreign key (published_by) references users (id) on delete set null;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
alter table scenario_publications
    drop column published_by;

alter table scenario_iterations
    drop column committed_by,
    drop column committed_at,
    drop column version_note;
-- +goose StatementEnd
