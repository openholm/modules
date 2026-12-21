-- +goose Up
-- The trash: a deleted entry keeps its row, revisions and old addresses, marked with when, by whom and under which
-- trash row (one id per delete) it went. While trashed it is a draft (the live copy cleared, as by an unpublish) whose
-- slug is the placeholder '~trash-<id>', so the table's UNIQUE (site_id, type, locale, slug) leaves its address
-- free; trashed_slug keeps the real one and trashed_status what the entry was ('changed': live with a newer draft).
ALTER TABLE content_entries ADD COLUMN trashed_at TEXT;
ALTER TABLE content_entries ADD COLUMN trashed_by INTEGER;
ALTER TABLE content_entries ADD COLUMN trash_id TEXT;
ALTER TABLE content_entries ADD COLUMN trashed_slug TEXT;
ALTER TABLE content_entries ADD COLUMN trashed_status TEXT CHECK (trashed_status IN ('published', 'changed', 'draft'));

-- One entry per document and language outside the trash: a language is free while its entry is trashed.
DROP INDEX content_entries_doc_locale;
CREATE UNIQUE INDEX content_entries_doc_locale ON content_entries (doc_id, locale) WHERE trashed_at IS NULL;

CREATE INDEX content_entries_trash ON content_entries (site_id, trashed_at) WHERE trashed_at IS NOT NULL;

-- +goose Down
-- Down empties the trash: a trashed language may have been translated again, and the full unique index below could
-- not hold both. Their revisions and old addresses go with them (ON DELETE CASCADE).
DELETE FROM content_entries WHERE trashed_at IS NOT NULL;
DROP INDEX content_entries_trash;
DROP INDEX content_entries_doc_locale;
CREATE UNIQUE INDEX content_entries_doc_locale ON content_entries (doc_id, locale);
ALTER TABLE content_entries DROP COLUMN trashed_status;
ALTER TABLE content_entries DROP COLUMN trashed_slug;
ALTER TABLE content_entries DROP COLUMN trash_id;
ALTER TABLE content_entries DROP COLUMN trashed_by;
ALTER TABLE content_entries DROP COLUMN trashed_at;
