package forms

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/uptrace/bun"

	"openholm.com/core/adminapi"
	"openholm.com/core/auth"
	"openholm.com/core/media"
	"openholm.com/core/site"
)

const (
	// maxNoteLen is the longest private note, in characters.
	maxNoteLen = 1000
	// snippetLen is how much of a long text a list row shows.
	snippetLen = 160
	// defaultPage and maxPage are the list sizes.
	defaultPage = 50
	maxPage     = 100
)

type messagesIn struct {
	Site   int64  `path:"site"`
	Folder string `query:"folder" enum:"inbox,archive,spam" default:"inbox" doc:"The folder to list"`
	Form   int64  `query:"form" doc:"Only messages of this form"`
	Unread bool   `query:"unread" doc:"Only messages nobody opened"`
	Cursor string `query:"cursor" maxLength:"1000" doc:"The next value of the previous page"`
	Limit  int    `query:"limit" minimum:"0" maximum:"100" doc:"Messages per page; 0 is 50"`
}

type messageIn struct {
	Site int64 `path:"site"`
	ID   int64 `path:"id"`
}

// messageRow is one message in the list.
type messageRow struct {
	ID         int64  `json:"id"`
	FormID     int64  `json:"formId"`
	FormName   string `json:"formName"`
	Sender     string `json:"sender" doc:"The first short text, else the e-mail address, else Someone"`
	Email      string `json:"email" doc:"The first e-mail address in the message; empty when none"`
	Snippet    string `json:"snippet" doc:"The start of the first long text; empty when none"`
	CreatedAt  string `json:"createdAt"`
	Read       bool   `json:"read"`
	SpamReason string `json:"spamReason" doc:"Why a message was put in Spam; empty for a message moved there by hand"`
}

type messagesOut struct {
	Body struct {
		Messages []messageRow `json:"messages" nullable:"false"`
		Next     string       `json:"next" doc:"Cursor of the next page; empty on the last"`
	}
}

// folderCounts are the numbers of one form (or of all forms) in the folders pane.
type folderCounts struct {
	Inbox   int `json:"inbox"`
	Unread  int `json:"unread" doc:"Inbox messages not opened yet"`
	Archive int `json:"archive"`
	Spam    int `json:"spam"`
}

type formFolders struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	folderCounts
}

type foldersOut struct {
	Body struct {
		All     folderCounts  `json:"all"`
		Forms   []formFolders `json:"forms" nullable:"false"`
		Blocked int           `json:"blocked" doc:"Spam of today (UTC) that was counted but not stored: the daily cap was reached"`
	}
}

// deliveryView is one notification line of a message.
type deliveryView struct {
	Channel   string `json:"channel" enum:"email,telegram"`
	Status    string `json:"status" enum:"queued,sent,failed,skipped"`
	Attempts  int    `json:"attempts"`
	LastError string `json:"lastError" doc:"The short error of a failed send, or why the channel was skipped"`
	UpdatedAt string `json:"updatedAt"`
	Retryable bool   `json:"retryable" doc:"True when Retry would send it again: failed, or queued with no queued or running job behind it"`
}

// messageView is one message for the detail pane.
type messageView struct {
	ID            int64          `json:"id"`
	FormID        int64          `json:"formId"`
	FormName      string         `json:"formName"`
	Folder        string         `json:"folder" enum:"inbox,archive,spam"`
	SpamReason    string         `json:"spamReason"`
	Read          bool           `json:"read"`
	Sender        string         `json:"sender"`
	Email         string         `json:"email"`
	CreatedAt     string         `json:"createdAt"`
	Locale        string         `json:"locale"`
	PagePath      string         `json:"pagePath"`
	PageURL       string         `json:"pageUrl" doc:"The page's address on the site's main host"`
	Fields        []Value        `json:"fields" nullable:"false" doc:"The message as sent, with the labels of the sender's language"`
	Deliveries    []deliveryView `json:"deliveries" nullable:"false"`
	Note          string         `json:"note"`
	NoteUpdatedAt string         `json:"noteUpdatedAt" doc:"Empty when the note was never written"`
	NoteUpdatedBy string         `json:"noteUpdatedBy" doc:"The display name of the person who wrote the note; empty when unknown"`
}

type messageOut struct{ Body messageView }

type messagePatchIn struct {
	Site int64 `path:"site"`
	ID   int64 `path:"id"`
	Body struct {
		Read   *bool   `json:"read,omitempty" doc:"Mark the message read or unread"`
		Folder *string `json:"folder,omitempty" enum:"inbox,archive,spam" doc:"Move the message; a move sends nothing"`
		Note   *string `json:"note,omitempty" doc:"The private note, up to 1000 characters; empty clears it"`
	}
}

func messageNotFound() error {
	return adminapi.Error(http.StatusNotFound, "not_found", "no such message")
}

// snippet is the start of the first long text of a message, on one line.
func snippet(data []Value) string {
	for _, v := range data {
		if v.Type == TypeTextarea && strings.TrimSpace(v.Value) != "" {
			return oneLine(v.Value, snippetLen)
		}
	}
	return ""
}

func decodeData(raw string) ([]Value, error) {
	var data []Value
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}
	return data, nil
}

// encodeCursor is the opaque position after a row: its created_at and id.
func encodeCursor(createdAt string, id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt + "," + strconv.FormatInt(id, 10)))
}

func decodeCursor(c string) (createdAt string, id int64, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", 0, false
	}
	at, n, found := strings.Cut(string(raw), ",")
	if id, err = strconv.ParseInt(n, 10, 64); !found || err != nil || at == "" {
		return "", 0, false
	}
	return at, id, true
}

// listMessages reads one page of the folder, newest first; next is "" on the last page.
func (m *Module) listMessages(ctx context.Context, siteID int64, in *messagesIn) (rows []messageRow, next string, err error) {
	limit := in.Limit
	if limit <= 0 {
		limit = defaultPage
	}
	q := `SELECT s.id, s.form_id, f.name, s.spam_reason, s.read_at IS NOT NULL, s.created_at, s.data
		FROM forms_submissions s JOIN forms_forms f ON f.id = s.form_id
		WHERE s.site_id = ? AND ` + inFolder(in.Folder)
	args := []any{siteID}
	if in.Form != 0 {
		q += ` AND s.form_id = ?`
		args = append(args, in.Form)
	}
	if in.Unread {
		q += ` AND s.read_at IS NULL`
	}
	if in.Cursor != "" {
		at, id, ok := decodeCursor(in.Cursor)
		if !ok {
			return nil, "", errBadCursor
		}
		q += ` AND (s.created_at < ? OR (s.created_at = ? AND s.id < ?))`
		args = append(args, at, at, id)
	}
	q += ` ORDER BY s.created_at DESC, s.id DESC LIMIT ?`
	args = append(args, limit+1)
	res, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", fmt.Errorf("forms: list messages: %w", err)
	}
	defer res.Close()
	rows = []messageRow{}
	for res.Next() {
		var r messageRow
		var raw string
		if err := res.Scan(&r.ID, &r.FormID, &r.FormName, &r.SpamReason, &r.Read, &r.CreatedAt, &raw); err != nil {
			return nil, "", fmt.Errorf("forms: list messages: %w", err)
		}
		data, err := decodeData(raw)
		if err != nil {
			return nil, "", fmt.Errorf("forms: message %d: %w", r.ID, err)
		}
		r.Sender, r.Email, r.Snippet = sender(data), firstEmail(data), snippet(data)
		rows = append(rows, r)
	}
	if err := res.Err(); err != nil {
		return nil, "", fmt.Errorf("forms: list messages: %w", err)
	}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return rows, next, nil
}

var errBadCursor = errors.New("forms: bad cursor")

// folders counts the site's messages per form and for all forms.
func (m *Module) folders(ctx context.Context, siteID int64) (all folderCounts, per []formFolders, blocked int, err error) {
	fs, err := m.store.List(ctx, siteID)
	if err != nil {
		return all, nil, 0, err
	}
	rows, err := m.db.QueryContext(ctx,
		`SELECT form_id, COUNT(*) FILTER (WHERE `+inFolder(FolderInbox)+`),
		        COUNT(*) FILTER (WHERE `+inFolder(FolderInbox)+` AND read_at IS NULL),
		        COUNT(*) FILTER (WHERE `+inFolder(FolderArchive)+`), COUNT(*) FILTER (WHERE `+inFolder(FolderSpam)+`)
		 FROM forms_submissions WHERE site_id = ? GROUP BY form_id`, siteID)
	if err != nil {
		return all, nil, 0, fmt.Errorf("forms: folder counts: %w", err)
	}
	defer rows.Close()
	counts := map[int64]folderCounts{}
	for rows.Next() {
		var id int64
		var c folderCounts
		if err := rows.Scan(&id, &c.Inbox, &c.Unread, &c.Archive, &c.Spam); err != nil {
			return all, nil, 0, fmt.Errorf("forms: folder counts: %w", err)
		}
		counts[id] = c
		all.Inbox, all.Unread = all.Inbox+c.Inbox, all.Unread+c.Unread
		all.Archive, all.Spam = all.Archive+c.Archive, all.Spam+c.Spam
	}
	if err := rows.Err(); err != nil {
		return all, nil, 0, fmt.Errorf("forms: folder counts: %w", err)
	}
	per = make([]formFolders, 0, len(fs))
	for _, f := range fs {
		per = append(per, formFolders{ID: f.ID, Name: f.Name, folderCounts: counts[f.ID]})
	}
	err = m.db.QueryRowContext(ctx, `SELECT blocked FROM forms_spam_daily WHERE site_id = ? AND day = ?`,
		siteID, m.now().UTC().Format("2006-01-02")).Scan(&blocked)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return all, nil, 0, fmt.Errorf("forms: blocked today: %w", err)
	}
	return all, per, blocked, nil
}

// unreadInbox is the number of Inbox messages of the site nobody opened.
func (m *Module) unreadInbox(ctx context.Context, siteID int64) int {
	var n int
	if err := m.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM forms_submissions WHERE site_id = ? AND `+inFolder(FolderInbox)+` AND read_at IS NULL`, siteID).Scan(&n); err != nil {
		slog.ErrorContext(ctx, "forms: inbox badge", "site", siteID, "err", err)
		return 0 // the menu matters more than its badge
	}
	return n
}

// readMessage reads message id of site st; sql.ErrNoRows when the site has none.
func (m *Module) readMessage(ctx context.Context, st site.Site, id int64) (messageView, error) {
	var v messageView
	var raw string
	var by sql.NullInt64
	err := m.db.QueryRowContext(ctx,
		`SELECT s.id, s.form_id, f.name, `+folderColumn+`, s.spam_reason, s.read_at IS NOT NULL, s.created_at, s.locale, s.page_path,
		        s.data, s.note, COALESCE(s.note_updated_at, ''), s.note_updated_by
		 FROM forms_submissions s JOIN forms_forms f ON f.id = s.form_id WHERE s.site_id = ? AND s.id = ?`, st.ID, id).
		Scan(&v.ID, &v.FormID, &v.FormName, &v.Folder, &v.SpamReason, &v.Read, &v.CreatedAt, &v.Locale, &v.PagePath,
			&raw, &v.Note, &v.NoteUpdatedAt, &by)
	if err != nil {
		return messageView{}, err
	}
	if v.Fields, err = decodeData(raw); err != nil {
		return messageView{}, fmt.Errorf("forms: message %d: %w", id, err)
	}
	v.Fields = nonNil(v.Fields)
	v.Sender, v.Email = sender(v.Fields), firstEmail(v.Fields)
	v.PageURL = site.Origin(cmp.Or(st.PrimaryHost, st.Host), "") + v.PagePath

	rows, err := m.db.QueryContext(ctx,
		`SELECT channel, status, attempts, last_error, updated_at FROM forms_deliveries
		 WHERE submission_id = ? ORDER BY CASE channel WHEN 'email' THEN 0 ELSE 1 END`, id)
	if err != nil {
		return messageView{}, fmt.Errorf("forms: read deliveries: %w", err)
	}
	defer rows.Close()
	v.Deliveries = []deliveryView{}
	for rows.Next() {
		var d deliveryView
		if err := rows.Scan(&d.Channel, &d.Status, &d.Attempts, &d.LastError, &d.UpdatedAt); err != nil {
			return messageView{}, fmt.Errorf("forms: read deliveries: %w", err)
		}
		v.Deliveries = append(v.Deliveries, d)
	}
	if err := rows.Err(); err != nil {
		return messageView{}, fmt.Errorf("forms: read deliveries: %w", err)
	}
	for i, d := range v.Deliveries {
		if v.Deliveries[i].Retryable, err = retryable(ctx, m.db, d.Status, id, d.Channel); err != nil {
			return messageView{}, fmt.Errorf("forms: read deliveries: %w", err)
		}
	}
	if by.Valid {
		names, err := auth.NewStore(m.db).UserNames(ctx, []int64{by.Int64})
		if err != nil {
			return messageView{}, err
		}
		v.NoteUpdatedBy = names[by.Int64]
	}
	return v, nil
}

// markRead stamps message id of the site as read and announces it; it keeps an earlier stamp.
func (m *Module) markRead(ctx context.Context, siteID, id int64) error {
	res, err := m.db.ExecContext(ctx, `UPDATE forms_submissions SET read_at = ? WHERE site_id = ? AND id = ? AND read_at IS NULL`,
		stamp(m.now()), siteID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		m.inboxChanged(ctx, siteID)
	}
	return nil
}

// patchMessage applies the parts of p that are set to message id of the site, by user; found is false for a message
// of another site. A manual move to Spam leaves no reason and starts the 30-day purge clock; a move to the Inbox or
// the Archive clears both. No move sends anything or changes whether the message is read.
func (m *Module) patchMessage(ctx context.Context, siteID, by, id int64, read *bool, folder, note *string) (found bool, err error) {
	err = m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		var curFolder, curNote string
		err := tx.QueryRowContext(ctx, `SELECT `+folderColumn+`, note FROM forms_submissions WHERE site_id = ? AND id = ?`, siteID, id).
			Scan(&curFolder, &curNote)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		now := stamp(m.now())
		if folder != nil && *folder != curFolder {
			column, spamAt, archivedAt := FolderInbox, sql.NullString{}, sql.NullString{}
			switch *folder {
			case FolderSpam:
				column, spamAt = FolderSpam, sql.NullString{String: now, Valid: true}
			case FolderArchive:
				archivedAt = sql.NullString{String: now, Valid: true}
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE forms_submissions SET folder = ?, spam_reason = '', spam_at = ?, archived_at = ? WHERE id = ?`,
				column, spamAt, archivedAt, id); err != nil {
				return err
			}
		}
		if read != nil {
			q, args := `UPDATE forms_submissions SET read_at = COALESCE(read_at, ?) WHERE id = ?`, []any{now, id}
			if !*read {
				q, args = `UPDATE forms_submissions SET read_at = NULL WHERE id = ?`, []any{id}
			}
			if _, err := tx.ExecContext(ctx, q, args...); err != nil {
				return err
			}
		}
		if note != nil && *note != curNote {
			if _, err := tx.ExecContext(ctx,
				`UPDATE forms_submissions SET note = ?, note_updated_at = ?, note_updated_by = ? WHERE id = ?`,
				*note, now, by, id); err != nil {
				return err
			}
		}
		return nil
	})
	return found, err
}

// deleteMessage removes message id of the site with its deliveries (they cascade); false when the site has none.
func (m *Module) deleteMessage(ctx context.Context, siteID, id int64) (bool, error) {
	res, err := m.db.ExecContext(ctx, `DELETE FROM forms_submissions WHERE site_id = ? AND id = ?`, siteID, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// emptySpam deletes the Spam folder of the site, or of form formID when it is not 0, with its notification records.
func (m *Module) emptySpam(ctx context.Context, siteID, formID int64) (int, error) {
	q := `DELETE FROM forms_submissions WHERE site_id = ? AND folder = 'spam'`
	args := []any{siteID}
	if formID != 0 {
		q += ` AND form_id = ?`
		args = append(args, formID)
	}
	res, err := m.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, fmt.Errorf("forms: empty spam: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

type emptySpamIn struct {
	Site int64 `path:"site"`
	Body struct {
		Form int64 `json:"form" minimum:"0" doc:"Only the spam of this form; 0 is every form of the site"`
	}
}

type emptySpamOut struct {
	Body struct {
		Deleted int `json:"deleted" doc:"How many messages were deleted"`
	}
}

// registerInbox adds the Inbox operations; none is open to access tokens.
func (m *Module) registerInbox(api huma.API) {
	access := adminapi.Access{SitePerm: permInbox, Token: adminapi.TokenNever}
	tags := []string{"forms"}
	const base = "/modules/forms/{site}"

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-messages", Method: http.MethodGet, Path: base + "/messages", Tags: tags,
		Summary: "A page of the messages of a folder, newest first",
	}, func(ctx context.Context, in *messagesIn) (*messagesOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		rows, next, err := m.listMessages(ctx, s.ID, in)
		if errors.Is(err, errBadCursor) {
			return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_cursor", "not a cursor of this list")
		}
		if err != nil {
			return nil, adminapi.Internal(ctx, "list messages", err)
		}
		out := &messagesOut{}
		out.Body.Messages, out.Body.Next = rows, next
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-folders", Method: http.MethodGet, Path: base + "/folders", Tags: tags,
		Summary: "The Inbox, unread, Archive and Spam numbers of all forms and of each form, and today's blocked spam",
	}, func(ctx context.Context, _ *siteIn) (*foldersOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		all, per, blocked, err := m.folders(ctx, s.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "folder counts", err)
		}
		out := &foldersOut{}
		out.Body.All, out.Body.Forms, out.Body.Blocked = all, per, blocked
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-message", Method: http.MethodGet, Path: base + "/messages/{id}", Tags: tags,
		Summary: "One message with its notifications and note; opening it marks it read",
	}, func(ctx context.Context, in *messageIn) (*messageOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		if err := m.markRead(ctx, s.ID, in.ID); err != nil {
			return nil, adminapi.Internal(ctx, "mark message read", err)
		}
		return m.messageAnswer(ctx, s, in.ID)
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-message-put", Method: http.MethodPatch, Path: base + "/messages/{id}", Tags: tags,
		Summary: "Mark a message read or unread, move it to the Archive, to Spam or back to the Inbox, or write its note",
	}, func(ctx context.Context, in *messagePatchIn) (*messageOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		u, _ := adminapi.UserFrom(ctx)
		b := in.Body
		if b.Note != nil && utf8.RuneCountInString(*b.Note) > maxNoteLen {
			return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_message", "the message cannot be saved",
				FieldError{Pointer: "/note", Message: fmt.Sprintf("Up to %d characters", maxNoteLen)})
		}
		found, err := m.patchMessage(ctx, s.ID, u.ID, in.ID, b.Read, b.Folder, b.Note)
		if err != nil {
			return nil, adminapi.Internal(ctx, "change message", err)
		}
		if !found {
			return nil, messageNotFound()
		}
		if b.Read != nil || b.Folder != nil {
			m.inboxChanged(ctx, s.ID)
		}
		return m.messageAnswer(ctx, s, in.ID)
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-message-delete", Method: http.MethodDelete, Path: base + "/messages/{id}", Tags: tags,
		Summary: "Delete a message for good, with its notification records", DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *messageIn) (*struct{}, error) {
		s, _ := adminapi.SiteFrom(ctx)
		found, err := m.deleteMessage(ctx, s.ID, in.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "delete message", err)
		}
		if !found {
			return nil, messageNotFound()
		}
		m.inboxChanged(ctx, s.ID)
		return nil, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-messages-csv", Method: http.MethodGet, Path: base + "/messages.csv", Tags: tags,
		Summary: "Every message of a folder as a CSV file (UTF-8 with BOM), newest first; marks nothing read",
	}, func(ctx context.Context, in *csvIn) (*huma.StreamResponse, error) {
		s, _ := adminapi.SiteFrom(ctx)
		x, err := m.exportCSV(ctx, s, in.Folder, in.Form)
		if err != nil {
			return nil, adminapi.Internal(ctx, "export messages", err)
		}
		comma := ','
		if in.Sep == "semicolon" {
			comma = ';'
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			hc.SetHeader("Content-Type", "text/csv; charset=utf-8")
			hc.SetHeader("Content-Disposition", media.ContentDisposition("attachment", x.name))
			if err := writeCSV(hc.BodyWriter(), x.records, comma); err != nil {
				// The answer has started: the file ends short.
				slog.ErrorContext(ctx, "forms: send export", "err", err)
			}
		}}, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "forms-spam-empty", Method: http.MethodPost, Path: base + "/spam/empty", Tags: tags,
		Summary: "Delete the spam of the site, or of one form, for good", DefaultStatus: http.StatusOK,
	}, func(ctx context.Context, in *emptySpamIn) (*emptySpamOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		n, err := m.emptySpam(ctx, s.ID, in.Body.Form)
		if err != nil {
			return nil, adminapi.Internal(ctx, "empty spam", err)
		}
		if n > 0 {
			m.inboxChanged(ctx, s.ID)
		}
		out := &emptySpamOut{}
		out.Body.Deleted = n
		return out, nil
	})
}

// messageAnswer is message id of site s as the API answers it.
func (m *Module) messageAnswer(ctx context.Context, s site.Site, id int64) (*messageOut, error) {
	v, err := m.readMessage(ctx, s, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, messageNotFound()
	}
	if err != nil {
		return nil, adminapi.Internal(ctx, "read message", err)
	}
	return &messageOut{Body: v}, nil
}
