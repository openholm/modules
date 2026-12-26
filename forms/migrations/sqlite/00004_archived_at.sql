-- +goose Up
-- When a message went to the Archive (NULL in the Inbox and in Spam). An archived message keeps folder = 'inbox': the
-- CHECK of folder stays as it is, and a version without the Archive shows the message in the Inbox.
ALTER TABLE forms_submissions ADD COLUMN archived_at TEXT;
-- +goose Down
ALTER TABLE forms_submissions DROP COLUMN archived_at;
