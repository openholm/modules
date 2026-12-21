-- +goose Up
-- A translation names the language it was made from and the version of that source it
-- matches; both are NULL for the original. Outdated is computed on read.
ALTER TABLE content_entries ADD COLUMN source_locale TEXT;
ALTER TABLE content_entries ADD COLUMN source_version INTEGER;

-- One entry per document and language.
CREATE UNIQUE INDEX content_entries_doc_locale ON content_entries (doc_id, locale);

-- +goose Down
DROP INDEX content_entries_doc_locale;
ALTER TABLE content_entries DROP COLUMN source_version;
ALTER TABLE content_entries DROP COLUMN source_locale;
