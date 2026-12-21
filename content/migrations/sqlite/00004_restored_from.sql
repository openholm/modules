-- +goose Up
-- Version number the draft was restored from; cleared by the next draft write, recorded by
-- the next publish.
ALTER TABLE content_entries ADD COLUMN restored_from INTEGER;

-- +goose Down
ALTER TABLE content_entries DROP COLUMN restored_from;
