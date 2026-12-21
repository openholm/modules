-- +goose Up
-- The files the importer took into the library, so a re-run takes them again without fetching or uploading. src is
-- the https address a picture was fetched from, or "sha256:<hex>" of a file of a bundle (the same path in another
-- bundle may hold other bytes). A pid that is no longer live in the library is taken again and replaced here.
CREATE TABLE transfer_media (
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    src     TEXT    NOT NULL,
    pid     TEXT    NOT NULL,
    PRIMARY KEY (site_id, src)
);

-- Why seo refused the redirect of an imported entry at its last publish; NULL when it was made (or none was needed).
-- The next import of the key reports it, as the publish could only log it.
ALTER TABLE transfer_items ADD COLUMN redirect_error TEXT;

-- +goose Down
ALTER TABLE transfer_items DROP COLUMN redirect_error;
DROP TABLE transfer_media;
