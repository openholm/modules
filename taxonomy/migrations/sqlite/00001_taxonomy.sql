-- +goose Up
-- The tree of each vocabulary: one row per term document (its languages share it), live at once, no draft or history.
-- A trashed term keeps its row (a restore goes back under its parent while that parent is alive); a purged one loses it.
CREATE TABLE taxonomy_tree (
    site_id    INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    vocabulary TEXT    NOT NULL,
    term_doc   TEXT    NOT NULL,   -- term doc_id
    parent_doc TEXT,               -- NULL = top level; always NULL in flat vocabularies
    pos        INTEGER,            -- position among siblings; NULL = after the ordered ones, by title
    PRIMARY KEY (site_id, term_doc)
);
CREATE INDEX taxonomy_tree_parent ON taxonomy_tree (site_id, vocabulary, parent_doc);

-- The terms each entry row picks in its terms fields: live = 1 from the published copy, 0 from the draft.
CREATE TABLE taxonomy_links (
    site_id    INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    entry_id   TEXT    NOT NULL,   -- content_entries.id (one language row)
    doc_id     TEXT    NOT NULL,
    type       TEXT    NOT NULL,
    locale     TEXT    NOT NULL,
    vocabulary TEXT    NOT NULL,
    field      TEXT    NOT NULL,   -- field name in the entry ("categories")
    term_doc   TEXT    NOT NULL,   -- term doc_id
    pos        INTEGER NOT NULL,   -- position in the field
    live       INTEGER NOT NULL,
    PRIMARY KEY (entry_id, field, term_doc, live)
);
CREATE INDEX taxonomy_links_term ON taxonomy_links (site_id, vocabulary, term_doc, live, locale);

-- +goose Down
DROP TABLE taxonomy_links;
DROP TABLE taxonomy_tree;
