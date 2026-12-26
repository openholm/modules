-- +goose Up
-- When a message went to the Archive; the SQLite file explains the column.
ALTER TABLE forms_submissions ADD COLUMN archived_at TEXT COLLATE "C";
-- +goose Down
ALTER TABLE forms_submissions DROP COLUMN archived_at;
