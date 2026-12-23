-- +goose Up
-- The globals schema of SQLite migration 00001 on Postgres: integers BIGINT, the live flag BOOLEAN, every TEXT column
-- COLLATE "C", every foreign key DEFERRABLE INITIALLY IMMEDIATE. The SQLite file explains the columns.
CREATE TABLE globals_uses (
    site_id    BIGINT NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE DEFERRABLE INITIALLY IMMEDIATE,
    entry_id   TEXT COLLATE "C" NOT NULL,
    doc_id     TEXT COLLATE "C" NOT NULL,
    type       TEXT COLLATE "C" NOT NULL,
    locale     TEXT COLLATE "C" NOT NULL,
    global_doc TEXT COLLATE "C" NOT NULL,
    live       BOOLEAN NOT NULL,
    PRIMARY KEY (entry_id, global_doc, live)
);
CREATE INDEX globals_uses_global ON globals_uses (site_id, global_doc);

-- +goose Down
DROP TABLE globals_uses;
