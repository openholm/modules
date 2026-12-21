-- +goose Up
-- The releases schema of SQLite migration 00001 on Postgres: integers BIGINT, times and JSON TEXT, every TEXT column
-- COLLATE "C", the foreign key DEFERRABLE INITIALLY IMMEDIATE. The SQLite file explains the columns.
CREATE TABLE releases_latest (
    site_id BIGINT NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE,
    key TEXT COLLATE "C" NOT NULL,
    repo TEXT COLLATE "C" NOT NULL,
    version TEXT COLLATE "C" NOT NULL DEFAULT '',
    tag TEXT COLLATE "C" NOT NULL DEFAULT '',
    notes_url TEXT COLLATE "C" NOT NULL DEFAULT '',
    published_at TEXT COLLATE "C" NOT NULL DEFAULT '',
    assets TEXT COLLATE "C" NOT NULL DEFAULT '[]',
    fetched_at TEXT COLLATE "C",
    error TEXT COLLATE "C" NOT NULL DEFAULT '',
    error_at TEXT COLLATE "C",
    PRIMARY KEY (site_id, key)
);

-- +goose Down
DROP TABLE releases_latest;
