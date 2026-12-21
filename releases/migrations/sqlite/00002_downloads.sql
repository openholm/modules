-- +goose Up
-- The download count of each source's repository: downloads is the sum of the download counts of the assets of all its
-- releases, checksums and signatures left out; NULL until a count succeeded. downloads_at is the last successful
-- count; downloads_error why the counts since then failed ('' after a success). A failed count keeps the last one.
-- Times are UTC text.
ALTER TABLE releases_latest ADD COLUMN downloads INTEGER;
ALTER TABLE releases_latest ADD COLUMN downloads_at TEXT;
ALTER TABLE releases_latest ADD COLUMN downloads_error TEXT NOT NULL DEFAULT '';
-- +goose Down
ALTER TABLE releases_latest DROP COLUMN downloads_error;
ALTER TABLE releases_latest DROP COLUMN downloads_at;
ALTER TABLE releases_latest DROP COLUMN downloads;
