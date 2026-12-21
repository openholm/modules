-- +goose Up
CREATE TABLE content_entries (
    id TEXT PRIMARY KEY,
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    type TEXT NOT NULL,
    locale TEXT NOT NULL,
    slug TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('draft', 'published')),
    fields TEXT NOT NULL,
    blocks TEXT NOT NULL,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    published_at TEXT,
    UNIQUE (site_id, type, locale, slug)
);
-- +goose Down
DROP TABLE content_entries;
