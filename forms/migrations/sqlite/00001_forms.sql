-- +goose Up
-- Form definitions: fields, per-locale texts and notify_emails are JSON; updated_at is the version a save carries
-- back (a stale one answers 409). A name is unique per site.
CREATE TABLE forms_forms (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    fields TEXT NOT NULL,
    texts TEXT NOT NULL,
    notify_emails TEXT NOT NULL,
    telegram_chat_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    created_by INTEGER REFERENCES core_users(id) ON DELETE SET NULL,
    updated_at TEXT NOT NULL,
    updated_by INTEGER REFERENCES core_users(id) ON DELETE SET NULL,
    UNIQUE (site_id, name)
);

-- Messages. data is a snapshot [{key, label, type, value}] in the locale of the sender, so renaming or removing a
-- field never breaks an old message. No IP and no user agent are kept.
CREATE TABLE forms_submissions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    form_id INTEGER NOT NULL REFERENCES forms_forms(id) ON DELETE CASCADE,
    folder TEXT NOT NULL DEFAULT 'inbox' CHECK (folder IN ('inbox', 'spam')),
    spam_reason TEXT NOT NULL DEFAULT '',
    read_at TEXT,
    locale TEXT NOT NULL,
    page_path TEXT NOT NULL,
    data TEXT NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    note_updated_at TEXT,
    note_updated_by INTEGER REFERENCES core_users(id) ON DELETE SET NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX forms_submissions_folder ON forms_submissions (site_id, folder, created_at);
CREATE INDEX forms_submissions_form ON forms_submissions (form_id, folder);

-- One row per notification channel of a message.
CREATE TABLE forms_deliveries (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    submission_id INTEGER NOT NULL REFERENCES forms_submissions(id) ON DELETE CASCADE,
    channel TEXT NOT NULL CHECK (channel IN ('email', 'telegram')),
    status TEXT NOT NULL CHECK (status IN ('queued', 'sent', 'failed', 'skipped')),
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL,
    UNIQUE (submission_id, channel)
);

-- Form tokens already used (single use, cleaned after 24 hours).
CREATE TABLE forms_nonces (
    nonce TEXT PRIMARY KEY,
    expires_at TEXT NOT NULL
);
CREATE INDEX forms_nonces_expires ON forms_nonces (expires_at);

-- Spam per site and UTC day (YYYY-MM-DD): stored in the Spam folder, and blocked (counted only) over the daily cap.
CREATE TABLE forms_spam_daily (
    site_id INTEGER NOT NULL REFERENCES core_sites(id) ON DELETE CASCADE,
    day TEXT NOT NULL,
    stored INTEGER NOT NULL DEFAULT 0,
    blocked INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (site_id, day)
);
-- +goose Down
DROP TABLE forms_spam_daily;
DROP TABLE forms_nonces;
DROP TABLE forms_deliveries;
DROP TABLE forms_submissions;
DROP TABLE forms_forms;
