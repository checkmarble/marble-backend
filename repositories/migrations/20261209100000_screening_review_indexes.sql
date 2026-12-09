-- +goose Up
-- +goose NO TRANSACTION

-- Replace idx_cases_continuous_screening_listing (only used for screening review) with an
-- assignee + open-status + ASC-ordered index serving to_review and all/validated (via UNION ALL)
-- without sorting. Uses new names + DROP INDEX CONCURRENTLY to avoid ALTER INDEX AccessExclusiveLock.
-- Dropping the new name first guarantees a retry after an interrupted build never keeps an INVALID index.
drop index concurrently if exists idx_cases_cs_review_listing;
create index concurrently idx_cases_cs_review_listing
    on cases (org_id, assigned_to, ((status = 'closed')::int), (boost is null) asc, created_at asc, id asc)
    where type = 'continuous_screening';
drop index concurrently if exists idx_cases_continuous_screening_listing;

-- Replace idx_continuous_screenings_case_id with a covering index including status for index-only scans.
drop index concurrently if exists idx_continuous_screenings_case_id_status;
create index concurrently idx_continuous_screenings_case_id_status
    on continuous_screenings (org_id, case_id)
    include (status)
    where case_id is not null;
drop index concurrently if exists idx_continuous_screenings_case_id;

-- Replace idx_continuous_screening_matches_continuous_screening_id with a covering index including status.
drop index concurrently if exists idx_cs_matches_screening_id_status;
create index concurrently idx_cs_matches_screening_id_status
    on continuous_screening_matches (continuous_screening_id)
    include (status);
drop index concurrently if exists idx_continuous_screening_matches_continuous_screening_id;

-- +goose Down
-- +goose NO TRANSACTION

drop index concurrently if exists idx_continuous_screening_matches_continuous_screening_id;
create index concurrently idx_continuous_screening_matches_continuous_screening_id
    on continuous_screening_matches (continuous_screening_id);
drop index concurrently if exists idx_cs_matches_screening_id_status;

drop index concurrently if exists idx_continuous_screenings_case_id;
create index concurrently idx_continuous_screenings_case_id
    on continuous_screenings (org_id, case_id)
    where case_id is not null;
drop index concurrently if exists idx_continuous_screenings_case_id_status;

drop index concurrently if exists idx_cases_continuous_screening_listing;
create index concurrently idx_cases_continuous_screening_listing
    on cases (org_id, inbox_id, (boost is null), created_at desc, id desc)
    where type = 'continuous_screening';
drop index concurrently if exists idx_cases_cs_review_listing;
