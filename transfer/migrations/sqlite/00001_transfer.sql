-- +goose Up
-- Each bundle key the importer wrote, with the entry it made. hash is the SHA-256 of the entry's draft (slug, fields
-- and blocks, canonical JSON) right after the import: a re-run updates the entry only while its draft still has it.
-- redirect_from is the old path to redirect once the entry is published; redirect_id is the seo redirect made then.
CREATE TABLE transfer_items (
    site_id       INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    key           TEXT    NOT NULL,
    doc_id        TEXT    NOT NULL,
    locale        TEXT    NOT NULL,
    entry_id      TEXT    NOT NULL,
    hash          TEXT    NOT NULL,
    imported_at   TEXT    NOT NULL,
    redirect_from TEXT,
    redirect_id   INTEGER,
    PRIMARY KEY (site_id, key)
);
CREATE UNIQUE INDEX transfer_items_entry ON transfer_items (entry_id);

-- A record of every import and export run, for its status and its report (JSON).
CREATE TABLE transfer_runs (
    id          INTEGER PRIMARY KEY,
    site_id     INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    kind        TEXT    NOT NULL,   -- import | export
    dry_run     INTEGER NOT NULL,
    force       INTEGER NOT NULL,
    status      TEXT    NOT NULL,   -- queued | running | done | failed | stopped
    file        TEXT,
    started_at  TEXT    NOT NULL,
    finished_at TEXT,
    report      TEXT,
    stop        INTEGER NOT NULL DEFAULT 0,
    created_by  INTEGER
);

-- +goose Down
DROP TABLE transfer_runs;
DROP TABLE transfer_items;
