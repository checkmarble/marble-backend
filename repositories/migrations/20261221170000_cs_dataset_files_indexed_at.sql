-- +goose Up
-- When the screening provider (Motiva) was first seen with this file's version (or a newer one)
-- loaded in its index. Null while the file is not indexed yet.
alter table continuous_screening_dataset_files add column indexed_at timestamp with time zone;

-- +goose Down
alter table continuous_screening_dataset_files drop column indexed_at;
