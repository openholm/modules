-- +goose Up
-- The flood guard's counts: one row per message judged, shared by every copy of Openholm on the database. key:
-- "<site>:<hex HMAC-SHA256 of the address under forms.key>", so no address is stored in clear. at: UTC time with
-- nanoseconds, fixed width so it sorts as text. A key keeps its newest 21 rows; rows older than an hour go when a
-- message is judged.
CREATE TABLE forms_flood (
    id INTEGER PRIMARY KEY,
    key TEXT NOT NULL,
    at TEXT NOT NULL
);
CREATE INDEX forms_flood_key_at ON forms_flood (key, at);
CREATE INDEX forms_flood_at ON forms_flood (at);
-- +goose Down
DROP TABLE forms_flood;
