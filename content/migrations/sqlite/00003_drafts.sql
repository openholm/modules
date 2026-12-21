-- +goose Up
-- content_entries keeps its columns as the working draft; published_* hold the live copy.
-- doc_id has an empty default only because SQLite cannot add a NOT NULL column without one;
-- the code always sets it and the data step below fills existing rows.
ALTER TABLE content_entries ADD COLUMN doc_id TEXT NOT NULL DEFAULT '';
ALTER TABLE content_entries ADD COLUMN published_slug TEXT;
ALTER TABLE content_entries ADD COLUMN published_fields TEXT;
ALTER TABLE content_entries ADD COLUMN published_blocks TEXT;
ALTER TABLE content_entries ADD COLUMN last_published_at TEXT;
ALTER TABLE content_entries ADD COLUMN published_by INTEGER;
ALTER TABLE content_entries ADD COLUMN published_version INTEGER;
ALTER TABLE content_entries ADD COLUMN draft_changed INTEGER NOT NULL DEFAULT 0;
ALTER TABLE content_entries ADD COLUMN updated_by_token INTEGER;

CREATE UNIQUE INDEX content_entries_published_slug
    ON content_entries (site_id, type, locale, published_slug)
    WHERE published_slug IS NOT NULL;

CREATE TABLE content_revisions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    entry_id TEXT NOT NULL REFERENCES content_entries(id) ON DELETE CASCADE,
    site_id INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('version', 'checkpoint')),
    n INTEGER, -- version number per entry; NULL for checkpoints
    slug TEXT NOT NULL,
    fields TEXT NOT NULL,
    blocks TEXT NOT NULL,
    created_at TEXT NOT NULL,
    created_by INTEGER,
    created_by_token INTEGER,
    note TEXT, -- versions only, at most 200 characters
    restored_from INTEGER -- version number this one was restored from
);
CREATE UNIQUE INDEX content_revisions_version ON content_revisions (entry_id, n) WHERE n IS NOT NULL;
CREATE INDEX content_revisions_entry ON content_revisions (entry_id, created_at);

CREATE TABLE content_slugs (
    site_id INTEGER NOT NULL,
    type TEXT NOT NULL,
    locale TEXT NOT NULL,
    slug TEXT NOT NULL,
    entry_id TEXT NOT NULL REFERENCES content_entries(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    UNIQUE (site_id, type, locale, slug)
);
CREATE INDEX content_slugs_entry ON content_slugs (entry_id);

-- Data: every row is its own document.
UPDATE content_entries SET doc_id = id;

-- Every block gets a 10-hex id (an existing one is kept); order is preserved by the key of
-- json_each. ORDER BY inside the aggregate needs SQLite 3.44.
UPDATE content_entries SET blocks = (
    SELECT json_group_array(
        json_set(value, '$.id', COALESCE(json_extract(value, '$.id'), lower(hex(randomblob(5)))))
        ORDER BY key)
    FROM json_each(content_entries.blocks));

-- Published rows: the live copy is today's content, version 1.
UPDATE content_entries SET
    published_slug = slug,
    published_fields = fields,
    published_blocks = blocks,
    published_version = 1,
    last_published_at = COALESCE(published_at, updated_at),
    published_by = updated_by
WHERE status = 'published';

INSERT INTO content_revisions (entry_id, site_id, kind, n, slug, fields, blocks, created_at, created_by)
SELECT id, site_id, 'version', 1, slug, fields, blocks, last_published_at, updated_by
FROM content_entries WHERE status = 'published';

-- +goose Down
DROP TABLE content_slugs;
DROP TABLE content_revisions;
DROP INDEX content_entries_published_slug;
ALTER TABLE content_entries DROP COLUMN updated_by_token;
ALTER TABLE content_entries DROP COLUMN draft_changed;
ALTER TABLE content_entries DROP COLUMN published_version;
ALTER TABLE content_entries DROP COLUMN published_by;
ALTER TABLE content_entries DROP COLUMN last_published_at;
ALTER TABLE content_entries DROP COLUMN published_blocks;
ALTER TABLE content_entries DROP COLUMN published_fields;
ALTER TABLE content_entries DROP COLUMN published_slug;
ALTER TABLE content_entries DROP COLUMN doc_id;
