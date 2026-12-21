-- +goose Up
-- When a message went to the Spam folder (NULL in the Inbox): the 30-day purge counts from here, so an old message the
-- owner moves to Spam is not purged at once.
ALTER TABLE forms_submissions ADD COLUMN spam_at TEXT;
UPDATE forms_submissions SET spam_at = created_at WHERE folder = 'spam';
-- +goose Down
ALTER TABLE forms_submissions DROP COLUMN spam_at;
