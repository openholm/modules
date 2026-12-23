-- +goose Up
-- The global blocks each entry row shows: live = 1 from its published copy, 0 from its draft. Kept from the content
-- events; a trashed entry keeps its rows (the queries skip it), a purged one loses them.
CREATE TABLE globals_uses (
    site_id    INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    entry_id   TEXT    NOT NULL,   -- content_entries.id (one language row)
    doc_id     TEXT    NOT NULL,
    type       TEXT    NOT NULL,
    locale     TEXT    NOT NULL,
    global_doc TEXT    NOT NULL,   -- the global block's doc_id
    live       INTEGER NOT NULL,
    PRIMARY KEY (entry_id, global_doc, live)
);
CREATE INDEX globals_uses_global ON globals_uses (site_id, global_doc);

-- +goose Down
DROP TABLE globals_uses;
