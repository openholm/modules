-- +goose Up
-- The taxonomy schema of SQLite migration 00001 on Postgres: integers BIGINT, the live flag BOOLEAN, every TEXT column
-- COLLATE "C", every foreign key DEFERRABLE INITIALLY IMMEDIATE. Table and index names are those of SQLite; the SQLite
-- file explains the columns.
CREATE TABLE taxonomy_tree (
    site_id    BIGINT NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE,
    vocabulary TEXT COLLATE "C" NOT NULL,
    term_doc   TEXT COLLATE "C" NOT NULL,
    parent_doc TEXT COLLATE "C",
    pos        BIGINT,
    PRIMARY KEY (site_id, term_doc)
);
CREATE INDEX taxonomy_tree_parent ON taxonomy_tree (site_id, vocabulary, parent_doc);

CREATE TABLE taxonomy_links (
    site_id    BIGINT NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE,
    entry_id   TEXT COLLATE "C" NOT NULL,
    doc_id     TEXT COLLATE "C" NOT NULL,
    type       TEXT COLLATE "C" NOT NULL,
    locale     TEXT COLLATE "C" NOT NULL,
    vocabulary TEXT COLLATE "C" NOT NULL,
    field      TEXT COLLATE "C" NOT NULL,
    term_doc   TEXT COLLATE "C" NOT NULL,
    pos        BIGINT NOT NULL,
    live       BOOLEAN NOT NULL,
    PRIMARY KEY (entry_id, field, term_doc, live)
);
CREATE INDEX taxonomy_links_term ON taxonomy_links (site_id, vocabulary, term_doc, live, locale);

-- +goose Down
DROP TABLE taxonomy_links;
DROP TABLE taxonomy_tree;
