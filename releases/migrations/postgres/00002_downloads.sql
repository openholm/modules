-- +goose Up
-- The download count columns of SQLite migration 00002 on Postgres; the SQLite file explains them.
ALTER TABLE releases_latest ADD COLUMN downloads BIGINT;
ALTER TABLE releases_latest ADD COLUMN downloads_at TEXT COLLATE "C";
ALTER TABLE releases_latest ADD COLUMN downloads_error TEXT COLLATE "C" NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE releases_latest DROP COLUMN downloads_error;
ALTER TABLE releases_latest DROP COLUMN downloads_at;
ALTER TABLE releases_latest DROP COLUMN downloads;
