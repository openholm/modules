-- +goose Up
-- Personal access token a page was created through; NULL for a signed-in user or the CLI.
ALTER TABLE content_entries ADD COLUMN created_by_token INTEGER;

-- +goose Down
ALTER TABLE content_entries DROP COLUMN created_by_token;
