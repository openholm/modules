-- +goose Up
-- The latest stable GitHub release of each release source of a site: one row per (site, key), no history. repo is the
-- source's repository the data came from; version is empty until a fetch succeeded. assets is JSON [{name, size,
-- url}]. fetched_at is the last success; error and error_at the failure since then ('' and NULL after a success). A
-- failed fetch never touches the data. Times are UTC text.
CREATE TABLE releases_latest (
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    key TEXT NOT NULL,
    repo TEXT NOT NULL,
    version TEXT NOT NULL DEFAULT '',
    tag TEXT NOT NULL DEFAULT '',
    notes_url TEXT NOT NULL DEFAULT '',
    published_at TEXT NOT NULL DEFAULT '',
    assets TEXT NOT NULL DEFAULT '[]',
    fetched_at TEXT,
    error TEXT NOT NULL DEFAULT '',
    error_at TEXT,
    PRIMARY KEY (site_id, key)
);
-- +goose Down
DROP TABLE releases_latest;
