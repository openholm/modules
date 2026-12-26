package forms

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
)

// stampLayout is the stored time: UTC with milliseconds, so two saves in one second still get different versions.
const stampLayout = "2006-01-02T15:04:05.000Z"

var (
	// ErrNotFound means the site has no form with that id.
	ErrNotFound = errors.New("forms: no such form")
	// ErrConflict means a save carried a version other than the form's current one.
	ErrConflict = errors.New("forms: the form changed since it was read")
	// ErrNameTaken means another form of the site has the name.
	ErrNameTaken = errors.New("forms: the name is taken")
)

// ErrHasMessages refuses deleting a form that holds N messages in its Inbox and Archive.
type ErrHasMessages struct{ N int }

func (e ErrHasMessages) Error() string { return fmt.Sprintf("forms: the form holds %d messages", e.N) }

// PageRef is a published page (a content entry) carrying a form.
type PageRef struct {
	ID     string `json:"id" doc:"The entry id"`
	Type   string `json:"type" doc:"The content type, e.g. pages.page"`
	Locale string `json:"locale"`
	Slug   string `json:"slug"`
	Title  string `json:"title" doc:"The entry's title, or its slug when it has none"`
}

// Counts are the Inbox numbers of a form.
type Counts struct{ Messages, Unread int }

// Store keeps the form definitions.
type Store struct {
	db  *bun.DB
	now func() time.Time
}

// NewStore returns the store over db.
func NewStore(db *bun.DB) *Store { return &Store{db: db, now: time.Now} }

const formCols = `id, site_id, name, fields, texts, notify_emails, telegram_chat_id, created_at, updated_at`

type scanner interface{ Scan(dest ...any) error }

func scanForm(r scanner) (Form, error) {
	var f Form
	var fields, texts, emails string
	if err := r.Scan(&f.ID, &f.SiteID, &f.Name, &fields, &texts, &emails, &f.TelegramChatID, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return Form{}, err
	}
	for _, p := range []struct {
		raw string
		to  any
	}{{fields, &f.Fields}, {texts, &f.Texts}, {emails, &f.NotifyEmails}} {
		if err := json.Unmarshal([]byte(p.raw), p.to); err != nil {
			return Form{}, fmt.Errorf("forms: form %d: %w", f.ID, err)
		}
	}
	if f.Fields == nil {
		f.Fields = []Field{}
	}
	if f.Texts == nil {
		f.Texts = map[string]FormText{}
	}
	if f.NotifyEmails == nil {
		f.NotifyEmails = []string{}
	}
	return f, nil
}

// encode is the stored JSON of f's fields, texts and notify list. PrevKey is a request detail and is dropped.
// Callers store it as string: a []byte argument is a BLOB on SQLite and bytea on Postgres.
func encode(f Form) (fields, texts, emails []byte, err error) {
	fs := make([]Field, len(f.Fields))
	copy(fs, f.Fields)
	for i := range fs {
		fs[i].PrevKey = ""
	}
	if f.Texts == nil {
		f.Texts = map[string]FormText{}
	}
	if f.NotifyEmails == nil {
		f.NotifyEmails = []string{}
	}
	if fields, err = json.Marshal(fs); err != nil {
		return nil, nil, nil, fmt.Errorf("forms: encode fields: %w", err)
	}
	if texts, err = json.Marshal(f.Texts); err != nil {
		return nil, nil, nil, fmt.Errorf("forms: encode texts: %w", err)
	}
	if emails, err = json.Marshal(f.NotifyEmails); err != nil {
		return nil, nil, nil, fmt.Errorf("forms: encode notify emails: %w", err)
	}
	return fields, texts, emails, nil
}

func stamp(t time.Time) string { return t.UTC().Format(stampLayout) }

// Get returns form id of the site, or ErrNotFound.
func (s *Store) Get(ctx context.Context, siteID, id int64) (Form, error) {
	f, err := scanForm(s.db.QueryRowContext(ctx, `SELECT `+formCols+` FROM forms_forms WHERE site_id = ? AND id = ?`, siteID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Form{}, ErrNotFound
	}
	return f, err
}

// List returns the site's forms by name.
func (s *Store) List(ctx context.Context, siteID int64) ([]Form, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+formCols+` FROM forms_forms WHERE site_id = ? ORDER BY lower(name), id`, siteID)
	if err != nil {
		return nil, fmt.Errorf("forms: list: %w", err)
	}
	defer rows.Close()
	out := []Form{}
	for rows.Next() {
		f, err := scanForm(rows)
		if err != nil {
			return nil, fmt.Errorf("forms: list: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Create stores f (ID, SiteID, versions are set here) as made by user by and returns it, or ErrNameTaken.
func (s *Store) Create(ctx context.Context, f Form, by int64) (Form, error) {
	fields, texts, emails, err := encode(f)
	if err != nil {
		return Form{}, err
	}
	now := stamp(s.now())
	var id int64
	err = s.db.QueryRowContext(ctx,
		`INSERT INTO forms_forms (site_id, name, fields, texts, notify_emails, telegram_chat_id, created_at, created_by, updated_at, updated_by)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		f.SiteID, f.Name, string(fields), string(texts), string(emails), f.TelegramChatID, now, by, now, by).Scan(&id)
	if db.IsUnique(err, "name") {
		return Form{}, ErrNameTaken
	}
	if err != nil {
		return Form{}, fmt.Errorf("forms: create: %w", err)
	}
	return s.Get(ctx, f.SiteID, id)
}

// Update replaces the definition of form f.ID with f if version is still its UpdatedAt, as user by; else it returns
// ErrConflict (ErrNotFound when the form is gone, ErrNameTaken for a name in use).
func (s *Store) Update(ctx context.Context, f Form, version string, by int64) (Form, error) {
	fields, texts, emails, err := encode(f)
	if err != nil {
		return Form{}, err
	}
	next := s.now().UTC().Truncate(time.Millisecond)
	if prev, err := time.Parse(stampLayout, version); err == nil && !next.After(prev) {
		next = prev.Add(time.Millisecond)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE forms_forms SET name = ?, fields = ?, texts = ?, notify_emails = ?, telegram_chat_id = ?, updated_at = ?, updated_by = ?
		 WHERE site_id = ? AND id = ? AND updated_at = ?`,
		f.Name, string(fields), string(texts), string(emails), f.TelegramChatID, stamp(next), by, f.SiteID, f.ID, version)
	if db.IsUnique(err, "name") {
		return Form{}, ErrNameTaken
	}
	if err != nil {
		return Form{}, fmt.Errorf("forms: update: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.Get(ctx, f.SiteID, f.ID); err != nil {
			return Form{}, err
		}
		return Form{}, ErrConflict
	}
	return s.Get(ctx, f.SiteID, f.ID)
}

// HasMessages is the number of messages in the Inbox and the Archive of form id (the Spam folder does not count).
func (s *Store) HasMessages(ctx context.Context, formID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM forms_submissions WHERE form_id = ? AND folder = 'inbox'`, formID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("forms: count messages: %w", err)
	}
	return n, nil
}

// Delete removes form id with its Spam folder, or returns ErrHasMessages when the Inbox or the Archive holds messages and
// ErrNotFound when the site has no such form.
func (s *Store) Delete(ctx context.Context, siteID, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM forms_forms WHERE site_id = ? AND id = ?
		 AND NOT EXISTS (SELECT 1 FROM forms_submissions WHERE form_id = forms_forms.id AND folder = 'inbox')`, siteID, id)
	if err != nil {
		return fmt.Errorf("forms: delete: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	if _, err := s.Get(ctx, siteID, id); err != nil {
		return err
	}
	n, err := s.HasMessages(ctx, id)
	if err != nil {
		return err
	}
	return ErrHasMessages{N: n}
}

// Counts returns the Inbox numbers of the site's forms by form id; a form without messages is absent.
func (s *Store) Counts(ctx context.Context, siteID int64) (map[int64]Counts, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT form_id, COUNT(*), COUNT(*) - COUNT(read_at) FROM forms_submissions
		 WHERE site_id = ? AND `+inFolder(FolderInbox)+` GROUP BY form_id`, siteID)
	if err != nil {
		return nil, fmt.Errorf("forms: counts: %w", err)
	}
	defer rows.Close()
	out := map[int64]Counts{}
	for rows.Next() {
		var id int64
		var c Counts
		if err := rows.Scan(&id, &c.Messages, &c.Unread); err != nil {
			return nil, fmt.Errorf("forms: counts: %w", err)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// LockedKeys are the field keys of form id that appear in any of its messages (in any folder), in byte order.
func (s *Store) LockedKeys(ctx context.Context, siteID, id int64) ([]string, error) {
	d := db.DialectOf(s.db)
	key := db.JSONField(d, "j.value", "key")
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT `+key+` FROM forms_submissions s, `+db.JSONArrayElements(d, "s.data")+` j
		 WHERE s.site_id = ? AND s.form_id = ? AND `+key+` IS NOT NULL`, siteID, id)
	if err != nil {
		return nil, fmt.Errorf("forms: locked keys: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("forms: locked keys: %w", err)
		}
		out = append(out, k)
	}
	// Sorted here, not by the query: the collation of an expression differs per dialect, byte order does not.
	slices.Sort(out)
	return out, rows.Err()
}

// UsedOn lists the published pages that show form formID, or any form when formID is 0, by form id: in a form block or
// in an intro block of the sections module (both keep the id in data.form; BlockView), on the page itself or inside a
// live global block the page shows (module globals: a "global" block naming a globals.block document). One query: a page counts for
// every language it is published in; a page in the trash does not.
func (s *Store) UsedOn(ctx context.Context, siteID, formID int64) (map[int64][]PageRef, error) {
	d := db.DialectOf(s.db)
	formRef := db.JSONPath(d, "b.value", "data", "form") // NULL when data is not an object
	// One comma list: a JOIN ... ON could not see e past the table function in Postgres.
	title := `COALESCE(` + db.JSONField(d, "e.published_fields", "title") + `, '')`
	live := `e.site_id = ? AND e.status = 'published' AND e.published_slug IS NOT NULL AND e.trashed_at IS NULL`
	// The second part: a page that shows the form through a global block (module globals): a "global" block of the page
	// names a live global block, outside the trash, that holds the form.
	innerRef := db.JSONPath(d, "gb.value", "data", "form")
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT * FROM (
		   SELECT f.id AS form_id, e.id AS entry_id, e.type AS type, e.locale AS locale, e.published_slug AS slug, `+title+` AS title
		   FROM content_entries e, `+db.JSONArrayElements(d, "e.published_blocks")+` b, forms_forms f
		   WHERE f.site_id = e.site_id AND CAST(`+formRef+` AS TEXT) = CAST(f.id AS TEXT) AND `+live+`
		     AND `+db.JSONField(d, "b.value", "type")+` IN ('form', 'intro') AND (? = 0 OR f.id = ?)
		   UNION
		   SELECT f.id, e.id, e.type, e.locale, e.published_slug, `+title+`
		   FROM content_entries e, `+db.JSONArrayElements(d, "e.published_blocks")+` b, content_entries g,
		        `+db.JSONArrayElements(d, "g.published_blocks")+` gb, forms_forms f
		   WHERE `+live+` AND `+db.JSONField(d, "b.value", "type")+` = 'global'
		     AND g.site_id = e.site_id AND g.type = 'globals.block' AND g.status = 'published' AND g.trashed_at IS NULL
		     AND g.doc_id = `+db.JSONPath(d, "b.value", "data", "doc")+`
		     AND f.site_id = e.site_id AND CAST(`+innerRef+` AS TEXT) = CAST(f.id AS TEXT)
		     AND `+db.JSONField(d, "gb.value", "type")+` IN ('form', 'intro') AND (? = 0 OR f.id = ?)
		 ) u ORDER BY form_id, type, locale, slug`, siteID, formID, formID, siteID, formID, formID)
	if err != nil {
		return nil, fmt.Errorf("forms: used on: %w", err)
	}
	defer rows.Close()
	out := map[int64][]PageRef{}
	for rows.Next() {
		var id int64
		var p PageRef
		var title any
		if err := rows.Scan(&id, &p.ID, &p.Type, &p.Locale, &p.Slug, &title); err != nil {
			return nil, fmt.Errorf("forms: used on: %w", err)
		}
		p.Title, _ = title.(string)
		if p.Title == "" {
			p.Title = p.Slug
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}

// Folders of a message. The column folder holds only inbox and spam: an archived message is one of the Inbox with
// archived_at set.
const (
	FolderInbox   = "inbox"
	FolderArchive = "archive"
	FolderSpam    = "spam"
)

// folderColumn is the SQL value of a message's folder.
const folderColumn = `CASE WHEN folder = 'spam' THEN 'spam' WHEN archived_at IS NOT NULL THEN 'archive' ELSE 'inbox' END`

// inFolder is the SQL condition that a message is in folder.
func inFolder(folder string) string {
	switch folder {
	case FolderSpam:
		return `folder = 'spam'`
	case FolderArchive:
		return `(folder = 'inbox' AND archived_at IS NOT NULL)`
	}
	return `(folder = 'inbox' AND archived_at IS NULL)`
}

// Value is one field of a message as sent: its key, its label in the sender's language, its type and the value as
// text (the chosen options' labels, comma-separated, for select, radio and checkbox). A message keeps this snapshot,
// so renaming or removing a field never changes it.
type Value struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Submission is a message to store.
type Submission struct {
	SiteID, FormID   int64
	Folder           string // FolderInbox or FolderSpam
	SpamReason       string
	Locale, PagePath string
	Data             []Value
}

// Outcomes of Submit.
const (
	Stored  = iota // the message is stored
	Reused         // the token was used already: nothing stored
	Blocked        // spam over the site's daily cap: only counted
)

// Submit stores sub at now, recording the token's nonce (kept until nonceExpires) in the same transaction: a nonce
// used before stores nothing (Reused). Spam beyond the daily cap of the site is only counted (Blocked). For a message
// stored in the Inbox, inTx runs in the transaction with its id. It returns the outcome and the message id (0 when
// none was stored).
func (s *Store) Submit(ctx context.Context, sub Submission, nonce string, nonceExpires, now time.Time,
	inTx func(ctx context.Context, tx bun.Tx, id int64) error) (outcome int, id int64, err error) {
	data, err := json.Marshal(sub.Data)
	if err != nil {
		return 0, 0, fmt.Errorf("forms: encode message: %w", err)
	}
	err = s.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO forms_nonces (nonce, expires_at) VALUES (?, ?) ON CONFLICT DO NOTHING`,
			nonce, stamp(nonceExpires))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			outcome = Reused
			return nil
		}
		if sub.Folder == FolderSpam {
			day := now.UTC().Format("2006-01-02")
			var stored int
			err := tx.QueryRowContext(ctx,
				`INSERT INTO forms_spam_daily (site_id, day) VALUES (?, ?)
				 ON CONFLICT (site_id, day) DO UPDATE SET day = excluded.day RETURNING stored`, sub.SiteID, day).Scan(&stored)
			if err != nil {
				return err
			}
			col := "stored"
			if stored >= dailySpamCap {
				col, outcome = "blocked", Blocked
			}
			if _, err := tx.ExecContext(ctx, `UPDATE forms_spam_daily SET `+col+` = `+col+` + 1 WHERE site_id = ? AND day = ?`,
				sub.SiteID, day); err != nil {
				return err
			}
			if outcome == Blocked {
				return nil
			}
		}
		err = tx.QueryRowContext(ctx,
			`INSERT INTO forms_submissions (site_id, form_id, folder, spam_reason, locale, page_path, data, created_at, spam_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, CASE WHEN ? = 'spam' THEN ? END) RETURNING id`,
			sub.SiteID, sub.FormID, sub.Folder, sub.SpamReason, sub.Locale, sub.PagePath, string(data), stamp(now),
			sub.Folder, stamp(now)).Scan(&id)
		if err != nil {
			return err
		}
		outcome = Stored
		if sub.Folder == FolderInbox && inTx != nil {
			return inTx(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("forms: store message: %w", err)
	}
	return outcome, id, nil
}
