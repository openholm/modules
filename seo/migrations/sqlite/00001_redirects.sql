-- +goose Up
-- Manual redirects: from_path is an exact public path with its language prefix, no query and no trailing
-- slash (the root is "/"); "to" is a path on the site or an https URL. Answered with 301 only when no live
-- page and no former page address answered the request.
CREATE TABLE seo_redirects (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    from_path TEXT NOT NULL,
    "to" TEXT NOT NULL,
    created_by INTEGER REFERENCES core_users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL,
    UNIQUE (site_id, from_path)
);
-- +goose Down
DROP TABLE seo_redirects;
