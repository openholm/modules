-- +goose Up
ALTER TABLE content_entries ADD COLUMN created_by INTEGER;
ALTER TABLE content_entries ADD COLUMN updated_by INTEGER;
-- +goose Down
ALTER TABLE content_entries DROP COLUMN updated_by;
ALTER TABLE content_entries DROP COLUMN created_by;
