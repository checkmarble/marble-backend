-- +goose Up
-- +goose NO TRANSACTION

create index concurrently if not exists idx_scenario_iteration_rules_scenario_iteration_id
    on scenario_iteration_rules (scenario_iteration_id);

-- +goose Down
-- +goose NO TRANSACTION

drop index concurrently if exists idx_scenario_iteration_rules_scenario_iteration_id;
