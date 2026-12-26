package forms_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"openholm.com/core/auth"
	"openholm.com/core/site"
	"openholm.com/modules/forms"
)

// msgPath is the address of the Inbox operations of site id: /messages, /messages/7, /folders.
func msgPath(siteID int64, suffix string) string {
	return fmt.Sprintf("/modules/forms/%d%s", siteID, suffix)
}

func (e env) mp(suffix string) string { return msgPath(e.site.ID, suffix) }

// vals is a message of a person: a name, an address and a long text.
func vals(name, email, text string) []forms.Value {
	return []forms.Value{
		{Key: "name", Label: "Name", Type: "text", Value: name},
		{Key: "email", Label: "E-mail", Type: "email", Value: email},
		{Key: "message", Label: "Message", Type: "textarea", Value: text},
	}
}

// insert stores a message of form formID on site siteID and returns its id.
func (e env) insert(t *testing.T, siteID, formID int64, folder, createdAt, reason string, data []forms.Value) int64 {
	t.Helper()
	raw, _ := json.Marshal(data)
	var spamAt any
	if folder == "spam" {
		spamAt = createdAt
	}
	var id int64
	err := e.db.QueryRowContext(context.Background(),
		`INSERT INTO forms_submissions (site_id, form_id, folder, spam_reason, locale, page_path, data, created_at, spam_at)
		 VALUES (?, ?, ?, ?, 'en', '/contacts', ?, ?, ?) RETURNING id`,
		siteID, formID, folder, reason, string(raw), createdAt, spamAt).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e env) msg(t *testing.T, id int64, folder, createdAt string) int64 {
	return e.insert(t, e.site.ID, id, folder, createdAt, "", vals("Ann", "ann@example.com", "Hello"))
}

type rowOut struct {
	ID         int64  `json:"id"`
	FormID     int64  `json:"formId"`
	FormName   string `json:"formName"`
	Sender     string `json:"sender"`
	Email      string `json:"email"`
	Snippet    string `json:"snippet"`
	CreatedAt  string `json:"createdAt"`
	Read       bool   `json:"read"`
	SpamReason string `json:"spamReason"`
}

type pageOut struct {
	Messages []rowOut `json:"messages"`
	Next     string   `json:"next"`
}

type deliveryOut struct {
	Channel, Status, LastError string
	Attempts                   int
}

type messageOut struct {
	ID            int64         `json:"id"`
	FormName      string        `json:"formName"`
	Folder        string        `json:"folder"`
	SpamReason    string        `json:"spamReason"`
	Read          bool          `json:"read"`
	Sender        string        `json:"sender"`
	Email         string        `json:"email"`
	CreatedAt     string        `json:"createdAt"`
	Locale        string        `json:"locale"`
	PagePath      string        `json:"pagePath"`
	PageURL       string        `json:"pageUrl"`
	Fields        []forms.Value `json:"fields"`
	Deliveries    []deliveryOut `json:"deliveries"`
	Note          string        `json:"note"`
	NoteUpdatedAt string        `json:"noteUpdatedAt"`
	NoteUpdatedBy string        `json:"noteUpdatedBy"`
}

func ids(rows []rowOut) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func TestMessagesPaging(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	// Five messages share each second, so the cursor must break ties by id.
	for i := 0; i < 125; i++ {
		e.msg(t, f.ID, "inbox", fmt.Sprintf("2026-11-23T10:%02d:%02d.000Z", i/50, i/5%50))
	}
	e.msg(t, f.ID, "spam", "2026-11-23T11:00:00.000Z")

	first := decode[pageOut](t, admin("GET", e.mp("/messages?limit=100"), nil), 200)
	if len(first.Messages) != 100 || first.Next == "" {
		t.Fatalf("first page = %d rows, next %q", len(first.Messages), first.Next)
	}
	second := decode[pageOut](t, admin("GET", e.mp("/messages?limit=100&cursor="+first.Next), nil), 200)
	if len(second.Messages) != 25 || second.Next != "" {
		t.Fatalf("second page = %d rows, next %q", len(second.Messages), second.Next)
	}
	all := append(ids(first.Messages), ids(second.Messages)...)
	seen := map[int64]bool{}
	for _, id := range all {
		if seen[id] {
			t.Fatalf("message %d on two pages", id)
		}
		seen[id] = true
	}
	rows := append(first.Messages, second.Messages...)
	for i := 1; i < len(rows); i++ {
		a, b := rows[i-1], rows[i]
		if a.CreatedAt < b.CreatedAt || (a.CreatedAt == b.CreatedAt && a.ID < b.ID) {
			t.Fatalf("row %d (%s #%d) is not older than row %d (%s #%d)", i, b.CreatedAt, b.ID, i-1, a.CreatedAt, a.ID)
		}
	}

	// The default page is 50; the last page of an exact multiple has no next.
	def := decode[pageOut](t, admin("GET", e.mp("/messages"), nil), 200)
	if len(def.Messages) != 50 || def.Next == "" {
		t.Errorf("default page = %d rows, next %q", len(def.Messages), def.Next)
	}
	exact := decode[pageOut](t, admin("GET", e.mp("/messages?folder=spam&limit=1"), nil), 200)
	if len(exact.Messages) != 1 || exact.Next != "" {
		t.Errorf("one spam row on a page of one = %d rows, next %q", len(exact.Messages), exact.Next)
	}

	wantProblem(t, admin("GET", e.mp("/messages?limit=101"), nil), 400, "validation")
	wantProblem(t, admin("GET", e.mp("/messages?cursor=not-a-cursor"), nil), 422, "invalid_cursor")
}

func TestMessagesFilter(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	order := e.create(t, admin, "Order", "order")
	m1 := e.msg(t, contact.ID, "inbox", "2026-11-23T10:00:00.000Z")
	m2 := e.msg(t, order.ID, "inbox", "2026-11-23T10:01:00.000Z")
	m3 := e.insert(t, e.site.ID, contact.ID, "spam", "2026-11-23T10:02:00.000Z", "Mostly links", vals("Bot", "", "x"))
	m4 := e.msg(t, order.ID, "spam", "2026-11-23T10:03:00.000Z")

	list := func(q string) pageOut { return decode[pageOut](t, admin("GET", e.mp("/messages"+q), nil), 200) }
	for _, c := range []struct {
		q    string
		want []int64
	}{
		{"", []int64{m2, m1}},
		{"?folder=inbox", []int64{m2, m1}},
		{"?folder=spam", []int64{m4, m3}},
		{fmt.Sprintf("?folder=inbox&form=%d", contact.ID), []int64{m1}},
		{fmt.Sprintf("?folder=spam&form=%d", contact.ID), []int64{m3}},
		{fmt.Sprintf("?form=%d", order.ID), []int64{m2}},
		{"?form=99999", []int64{}},
	} {
		if got := ids(list(c.q).Messages); !slices.Equal(got, c.want) {
			t.Errorf("%q = %v, want %v", c.q, got, c.want)
		}
	}
	wantProblem(t, admin("GET", e.mp("/messages?folder=trash"), nil), 400, "validation")

	row := list("?folder=spam&form=" + fmt.Sprint(contact.ID)).Messages[0]
	if row.FormID != contact.ID || row.FormName != "Contact" || row.SpamReason != "Mostly links" || row.Sender != "Bot" ||
		row.Email != "" || row.Snippet != "x" || row.Read || row.CreatedAt != "2026-11-23T10:02:00.000Z" {
		t.Errorf("spam row = %+v", row)
	}
	if r := list("?folder=inbox&form=" + fmt.Sprint(contact.ID)).Messages[0]; r.SpamReason != "" || r.Email != "ann@example.com" || r.Snippet != "Hello" {
		t.Errorf("inbox row = %+v", r)
	}
}

// unread=1 lists only the messages nobody opened, newest first, in the folder and form asked for (the admin's bell).
func TestInboxListUnread(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	order := e.create(t, admin, "Order", "order")
	m1 := e.msg(t, contact.ID, "inbox", "2026-11-23T10:00:00.000Z")
	m2 := e.msg(t, order.ID, "inbox", "2026-11-23T10:01:00.000Z")
	m3 := e.msg(t, contact.ID, "inbox", "2026-11-23T10:02:00.000Z")
	s1 := e.msg(t, contact.ID, "spam", "2026-11-23T10:03:00.000Z")
	s2 := e.msg(t, contact.ID, "spam", "2026-11-23T10:04:00.000Z")
	for _, id := range []int64{m3, s2} { // opening marks read
		admin("GET", e.mp(fmt.Sprintf("/messages/%d", id)), nil)
	}
	list := func(q string) []int64 {
		return ids(decode[pageOut](t, admin("GET", e.mp("/messages"+q), nil), 200).Messages)
	}
	for _, c := range []struct {
		q    string
		want []int64
	}{
		{"?unread=1", []int64{m2, m1}},
		{fmt.Sprintf("?unread=1&form=%d", contact.ID), []int64{m1}},
		{"?unread=1&folder=spam", []int64{s1}},
		{"?folder=inbox", []int64{m3, m2, m1}},
	} {
		if got := list(c.q); !slices.Equal(got, c.want) {
			t.Errorf("%q = %v, want %v", c.q, got, c.want)
		}
	}
}

func TestMessagesRowFields(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	text := func(v string) forms.Value { return forms.Value{Key: "t", Label: "T", Type: "text", Value: v} }
	mail := func(v string) forms.Value { return forms.Value{Key: "m", Label: "M", Type: "email", Value: v} }
	area := func(v string) forms.Value { return forms.Value{Key: "a", Label: "A", Type: "textarea", Value: v} }
	cases := []struct {
		name                   string
		data                   []forms.Value
		sender, email, snippet string
	}{
		{"text wins over email", []forms.Value{mail("a@b.io"), text("Ann")}, "Ann", "a@b.io", ""},
		{"email when no text", []forms.Value{area("Hi"), mail("a@b.io")}, "a@b.io", "a@b.io", "Hi"},
		{"someone", []forms.Value{area("Only text")}, "Someone", "", "Only text"},
		{"empty text skipped", []forms.Value{text(" "), text("Bob"), mail("")}, "Bob", "", ""},
		{"first email", []forms.Value{mail(""), mail("x@y.io"), mail("z@y.io")}, "x@y.io", "x@y.io", ""},
		{"first long text", []forms.Value{area(""), area("Second"), area("Third")}, "Someone", "", "Second"},
		{"snippet on one line", []forms.Value{area("Line one\r\n\n  line   two")}, "Someone", "", "Line one line two"},
		{"snippet cut", []forms.Value{area(strings.Repeat("я", 300))}, "Someone", "", strings.Repeat("я", 159) + "…"},
		{"no fields", nil, "Someone", "", ""},
	}
	for _, c := range cases {
		id := e.insert(t, e.site.ID, f.ID, "inbox", "2026-11-23T10:00:00.000Z", "", c.data)
		got := decode[pageOut](t, admin("GET", e.mp("/messages?limit=1"), nil), 200).Messages
		if len(got) != 1 || got[0].ID != id || got[0].Sender != c.sender || got[0].Email != c.email || got[0].Snippet != c.snippet {
			t.Errorf("%s: row = %+v, want sender %q email %q snippet %q", c.name, got, c.sender, c.email, c.snippet)
		}
		// Newest first: the next case is newer.
		if _, err := e.db.ExecContext(context.Background(), `UPDATE forms_submissions SET created_at = '2026-11-22T10:00:00.000Z' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInboxFolders(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	order := e.create(t, admin, "Order", "order")
	e.create(t, admin, "Blank", "blank")
	e.msg(t, contact.ID, "inbox", "2026-11-23T10:00:00.000Z")
	read := e.msg(t, contact.ID, "inbox", "2026-11-23T10:01:00.000Z")
	e.msg(t, order.ID, "inbox", "2026-11-23T10:02:00.000Z")
	e.msg(t, contact.ID, "spam", "2026-11-23T10:03:00.000Z")
	e.msg(t, order.ID, "spam", "2026-11-23T10:04:00.000Z")
	e.msg(t, order.ID, "spam", "2026-11-23T10:05:00.000Z")
	// An unread archived message counts in the Archive only.
	e.archive(t, admin, e.msg(t, contact.ID, "inbox", "2026-11-23T10:06:00.000Z"))
	if rec := admin("GET", e.mp(fmt.Sprintf("/messages/%d", read)), nil); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	today := time.Now().UTC().Format("2006-01-02")
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO forms_spam_daily (site_id, day, stored, blocked) VALUES (?, ?, 200, 7), (?, '2020-01-01', 5, 99)`, e.site.ID, today, e.site.ID); err != nil {
		t.Fatal(err)
	}

	type counts struct{ Inbox, Unread, Archive, Spam int }
	got := decode[struct {
		All   counts `json:"all"`
		Forms []struct {
			ID   int64
			Name string
			counts
		} `json:"forms"`
		Blocked int `json:"blocked"`
	}](t, admin("GET", e.mp("/folders"), nil), 200)
	if got.All != (counts{3, 2, 1, 3}) || got.Blocked != 7 {
		t.Errorf("all = %+v blocked %d", got.All, got.Blocked)
	}
	want := map[string]counts{"Blank": {}, "Contact": {2, 1, 1, 1}, "Order": {1, 1, 0, 2}}
	if len(got.Forms) != 3 || got.Forms[0].Name != "Blank" || got.Forms[1].Name != "Contact" || got.Forms[2].Name != "Order" {
		t.Fatalf("forms = %+v", got.Forms)
	}
	for _, f := range got.Forms {
		if f.counts != want[f.Name] {
			t.Errorf("%s = %+v, want %+v", f.Name, f.counts, want[f.Name])
		}
	}
}

func TestOpenMarksRead(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO forms_deliveries (submission_id, channel, status, attempts, last_error, updated_at)
		 VALUES (?, 'telegram', 'skipped', 0, 'Telegram is not configured', '2026-11-23T10:00:00.000Z'),
		        (?, 'email', 'failed', 6, 'dial tcp: refused', '2026-11-23T10:05:00.000Z')`, id, id); err != nil {
		t.Fatal(err)
	}
	one := e.mp(fmt.Sprintf("/messages/%d", id))
	unread := func() int {
		return decode[struct{ All struct{ Unread int } }](t, admin("GET", e.mp("/folders"), nil), 200).All.Unread
	}
	if unread() != 1 {
		t.Fatal("the message starts unread")
	}

	m := decode[messageOut](t, admin("GET", one, nil), 200)
	if !m.Read || m.ID != id || m.FormName != "Contact" || m.Folder != "inbox" || m.Sender != "Ann" || m.Email != "ann@example.com" ||
		m.Locale != "en" || m.PagePath != "/contacts" || m.PageURL != "http://p.localhost/contacts" || m.CreatedAt != "2026-11-23T10:00:00.000Z" {
		t.Errorf("message = %+v", m)
	}
	if len(m.Fields) != 3 || m.Fields[0] != (forms.Value{Key: "name", Label: "Name", Type: "text", Value: "Ann"}) || m.Fields[2].Value != "Hello" {
		t.Errorf("fields = %+v", m.Fields)
	}
	if len(m.Deliveries) != 2 || m.Deliveries[0] != (deliveryOut{"email", "failed", "dial tcp: refused", 6}) ||
		m.Deliveries[1].Channel != "telegram" || m.Deliveries[1].LastError != "Telegram is not configured" {
		t.Errorf("deliveries = %+v", m.Deliveries)
	}
	if m.Note != "" || m.NoteUpdatedAt != "" || m.NoteUpdatedBy != "" {
		t.Errorf("note = %q %q %q", m.Note, m.NoteUpdatedAt, m.NoteUpdatedBy)
	}
	if unread() != 0 {
		t.Error("opening did not mark the message read")
	}
	if rows := decode[pageOut](t, admin("GET", e.mp("/messages"), nil), 200).Messages; len(rows) != 1 || !rows[0].Read {
		t.Errorf("list row = %+v", rows)
	}

	// Opening again keeps the first stamp; Mark unread and opening again mark it read once more.
	var first string
	if err := e.db.QueryRowContext(context.Background(), `SELECT read_at FROM forms_submissions WHERE id = ?`, id).Scan(&first); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Millisecond)
	admin("GET", one, nil)
	var again string
	if err := e.db.QueryRowContext(context.Background(), `SELECT read_at FROM forms_submissions WHERE id = ?`, id).Scan(&again); err != nil || again != first {
		t.Errorf("read_at changed: %q -> %q (%v)", first, again, err)
	}
	if m := decode[messageOut](t, admin("PATCH", one, map[string]any{"read": false}), 200); m.Read {
		t.Error("PATCH read=false answers a read message")
	}
	if unread() != 1 {
		t.Error("Mark unread did not take")
	}
	if m := decode[messageOut](t, admin("PATCH", one, map[string]any{"read": true}), 200); !m.Read || unread() != 0 {
		t.Error("PATCH read=true did not take")
	}

	// A message with no deliveries lists an empty array, not null.
	bare := e.msg(t, f.ID, "inbox", "2026-11-23T10:09:00.000Z")
	if rec := admin("GET", e.mp(fmt.Sprintf("/messages/%d", bare)), nil); !strings.Contains(rec.Body.String(), `"deliveries":[]`) {
		t.Errorf("body = %s", rec.Body)
	}
	wantProblem(t, admin("GET", e.mp("/messages/99999"), nil), 404, "not_found")
}

func TestMoveToSpamAndBack(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	one := e.mp(fmt.Sprintf("/messages/%d", id))
	state := func() (folder, reason string, spamAt *string) {
		if err := e.db.QueryRowContext(context.Background(), `SELECT folder, spam_reason, spam_at FROM forms_submissions WHERE id = ?`, id).
			Scan(&folder, &reason, &spamAt); err != nil {
			t.Fatal(err)
		}
		return
	}

	before := time.Now().UTC().Add(-time.Second).Format("2006-01-02T15:04:05.000Z")
	m := decode[messageOut](t, admin("PATCH", one, map[string]any{"folder": "spam"}), 200)
	folder, reason, spamAt := state()
	if m.Folder != "spam" || m.SpamReason != "" || folder != "spam" || reason != "" || spamAt == nil || *spamAt < before {
		t.Errorf("after Spam: answer %+v, row %q %q %v", m, folder, reason, spamAt)
	}
	if rows := decode[pageOut](t, admin("GET", e.mp("/messages?folder=spam"), nil), 200).Messages; len(rows) != 1 || rows[0].SpamReason != "" {
		t.Errorf("spam list = %+v", rows)
	}
	// Spam again changes nothing: the purge clock keeps its start.
	stamped := *spamAt
	time.Sleep(3 * time.Millisecond)
	admin("PATCH", one, map[string]any{"folder": "spam"})
	if _, _, again := state(); again == nil || *again != stamped {
		t.Errorf("spam_at moved: %q -> %v", stamped, again)
	}

	m = decode[messageOut](t, admin("PATCH", one, map[string]any{"folder": "inbox"}), 200)
	folder, reason, spamAt = state()
	if m.Folder != "inbox" || folder != "inbox" || reason != "" || spamAt != nil {
		t.Errorf("after Not spam: answer %+v, row %q %q %v", m, folder, reason, spamAt)
	}

	// An automatic Spam keeps its reason until a person moves the message to the Inbox, which clears it.
	auto := e.insert(t, e.site.ID, f.ID, "spam", "2026-11-23T10:05:00.000Z", "Mostly links", vals("Bot", "", "x"))
	admin("PATCH", e.mp(fmt.Sprintf("/messages/%d", auto)), map[string]any{"folder": "spam"})
	var autoReason string
	if err := e.db.QueryRowContext(context.Background(), `SELECT spam_reason FROM forms_submissions WHERE id = ?`, auto).Scan(&autoReason); err != nil || autoReason != "Mostly links" {
		t.Errorf("auto reason = %q (%v)", autoReason, err)
	}
	admin("PATCH", e.mp(fmt.Sprintf("/messages/%d", auto)), map[string]any{"folder": "inbox"})
	var n int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM forms_submissions WHERE id = ? AND folder = 'inbox' AND spam_reason = '' AND spam_at IS NULL`, auto).Scan(&n); err != nil || n != 1 {
		t.Errorf("auto spam moved to the Inbox: %d rows clean (%v)", n, err)
	}

	// Moving between folders sends nothing: no delivery row, no job.
	for _, q := range []string{`SELECT COUNT(*) FROM forms_deliveries`, `SELECT COUNT(*) FROM core_jobs WHERE name = 'forms.notify'`} {
		if err := e.db.QueryRowContext(context.Background(), q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d (%v)", q, n, err)
		}
	}

	wantProblem(t, admin("PATCH", one, map[string]any{"folder": "trash"}), 400, "validation")
	if m := decode[messageOut](t, admin("PATCH", one, map[string]any{}), 200); m.Folder != "inbox" || m.Read {
		t.Errorf("empty patch = %+v", m)
	}
}

func TestNoteLimit(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	one := e.mp(fmt.Sprintf("/messages/%d", id))

	// Characters count, not bytes.
	ok := strings.Repeat("я", 1000)
	m := decode[messageOut](t, admin("PATCH", one, map[string]any{"note": ok}), 200)
	if m.Note != ok || m.NoteUpdatedAt == "" || m.NoteUpdatedBy != "Ed admin" {
		t.Errorf("note = %d chars at %q by %q", len([]rune(m.Note)), m.NoteUpdatedAt, m.NoteUpdatedBy)
	}
	rec := admin("PATCH", one, map[string]any{"note": ok + "я"})
	p := wantProblem(t, rec, 422, "invalid_message")
	if len(p.Errors) != 1 || p.Errors[0].Location != "/note" {
		t.Errorf("errors = %+v", p.Errors)
	}
	if got := decode[messageOut](t, admin("GET", one, nil), 200); got.Note != ok {
		t.Error("a refused note changed the stored one")
	}

	// The name shown is the account's display name now.
	if _, err := e.db.ExecContext(context.Background(), `UPDATE core_users SET name = 'Zed' WHERE id = (SELECT note_updated_by FROM forms_submissions WHERE id = ?)`, id); err != nil {
		t.Fatal(err)
	}
	if got := decode[messageOut](t, admin("GET", one, nil), 200); got.NoteUpdatedBy != "Zed" {
		t.Errorf("author = %q", got.NoteUpdatedBy)
	}
	if got := decode[messageOut](t, admin("PATCH", one, map[string]any{"note": ""}), 200); got.Note != "" {
		t.Errorf("cleared note = %q", got.Note)
	}
	// Removing the author's account leaves the note without a name.
	if _, err := e.db.ExecContext(context.Background(), `UPDATE forms_submissions SET note_updated_by = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if got := decode[messageOut](t, admin("GET", one, nil), 200); got.NoteUpdatedBy != "" {
		t.Errorf("author of a removed account = %q", got.NoteUpdatedBy)
	}
}

func TestDeleteMessage(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	keep := e.msg(t, f.ID, "inbox", "2026-11-23T10:01:00.000Z")
	for _, who := range []int64{id, keep} {
		if _, err := e.db.ExecContext(context.Background(),
			`INSERT INTO forms_deliveries (submission_id, channel, status, attempts, last_error, updated_at) VALUES (?, 'email', 'sent', 1, '', '2026-11-23T10:00:00.000Z')`, who); err != nil {
			t.Fatal(err)
		}
	}
	one := e.mp(fmt.Sprintf("/messages/%d", id))
	if rec := admin("DELETE", one, nil); rec.Code != 204 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	var n int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM forms_submissions WHERE id = ?`, id).Scan(&n); err != nil || n != 0 {
		t.Errorf("message rows = %d (%v)", n, err)
	}
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM forms_deliveries WHERE submission_id = ?`, id).Scan(&n); err != nil || n != 0 {
		t.Errorf("delivery rows = %d (%v)", n, err)
	}
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM forms_deliveries WHERE submission_id = ?`, keep).Scan(&n); err != nil || n != 1 {
		t.Errorf("other message's deliveries = %d (%v)", n, err)
	}
	wantProblem(t, admin("GET", one, nil), 404, "not_found")
	wantProblem(t, admin("DELETE", one, nil), 404, "not_found")

	// With its last message gone, the form can be deleted.
	admin("DELETE", e.mp(fmt.Sprintf("/messages/%d", keep)), nil)
	if rec := admin("DELETE", e.path(fmt.Sprintf("/%d", f.ID)), nil); rec.Code != 200 {
		t.Errorf("delete form = %d %s", rec.Code, rec.Body)
	}
}

func TestInboxBadge(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	badge := func() string {
		t.Helper()
		m := decode[struct {
			Sections []struct {
				Items []struct {
					ID    string
					Badge *struct {
						Count int
						Label string
						Route string
					}
				}
			}
		}](t, admin("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), 200)
		for _, s := range m.Sections {
			for _, it := range s.Items {
				if it.ID == "inbox" && it.Badge != nil {
					return fmt.Sprintf("%d %s %s", it.Badge.Count, it.Badge.Label, it.Badge.Route)
				}
			}
		}
		return ""
	}
	if got := badge(); got != "" {
		t.Errorf("empty inbox badge = %q", got)
	}
	var first int64
	for i := 0; i < 3; i++ {
		id := e.msg(t, f.ID, "inbox", fmt.Sprintf("2026-11-23T10:0%d:00.000Z", i))
		if i == 0 {
			first = id
		}
	}
	read := e.msg(t, f.ID, "inbox", "2026-11-23T10:09:00.000Z")
	e.msg(t, f.ID, "spam", "2026-11-23T10:10:00.000Z")
	admin("GET", e.mp(fmt.Sprintf("/messages/%d", read)), nil)
	if got := badge(); got != "3 forms.badge.inbox /inbox" {
		t.Errorf("badge = %q", got)
	}
	admin("GET", e.mp(fmt.Sprintf("/messages/%d", first)), nil)
	if got := badge(); got != "2 forms.badge.inbox /inbox" {
		t.Errorf("badge after opening one = %q", got)
	}
	admin("PATCH", e.mp(fmt.Sprintf("/messages/%d", first)), map[string]any{"folder": "spam"})
	admin("PATCH", e.mp(fmt.Sprintf("/messages/%d", read)), map[string]any{"read": false})
	if got := badge(); got != "3 forms.badge.inbox /inbox" {
		t.Errorf("badge after a move and an unread = %q", got)
	}
}

// A badge that cannot be counted leaves the menu as it is, and says why in the log.
func TestInboxBadgeErrorLogged(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if _, err := e.db.Exec(`ALTER TABLE forms_submissions RENAME TO forms_submissions_gone`); err != nil {
		t.Fatal(err)
	}
	rec := admin("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"badge"`) {
		t.Errorf("manifest = %d %s", rec.Code, rec.Body)
	}
	if out := logged.String(); !strings.Contains(out, "forms: inbox badge") || !strings.Contains(out, "forms_submissions") {
		t.Errorf("log = %q", out)
	}
}

func TestInboxPerms(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	one := e.mp(fmt.Sprintf("/messages/%d", id))
	ops := []struct {
		method, path string
		body         any
	}{
		{"GET", e.mp("/messages"), nil},
		{"GET", e.mp("/folders"), nil},
		{"GET", one, nil},
		{"PATCH", one, map[string]any{"read": true}},
		{"DELETE", one, nil},
	}
	editor := e.adminAs(t, "editor")
	for _, op := range ops {
		if rec := editor(op.method, op.path, op.body); rec.Code != http.StatusForbidden {
			t.Errorf("editor %s %s = %d, want 403: %s", op.method, op.path, rec.Code, rec.Body)
		}
	}
	token := e.tokenAs(t, "admin")
	for _, op := range ops {
		wantProblem(t, token(op.method, op.path, op.body), 403, "token_forbidden")
	}
	var read any
	var n int
	if err := e.db.QueryRowContext(context.Background(), `SELECT read_at, (SELECT COUNT(*) FROM forms_submissions) FROM forms_submissions WHERE id = ?`, id).Scan(&read, &n); err != nil || read != nil || n != 1 {
		t.Errorf("the refused calls changed the message: read_at %v, %d rows (%v)", read, n, err)
	}
}

// other adds a second site "Q" and an admin who is Admin on both sites.
func (e env) other(t *testing.T) (q site.Site, both caller) {
	t.Helper()
	ctx := context.Background()
	q, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "Q", Host: "q.localhost", DefaultLocale: "en", Theme: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	u := e.user(t, "admin", "-both")
	users := auth.NewStore(e.db)
	roles, err := users.ListRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if r.Key == "admin" {
			if err := users.SetSiteRole(ctx, u.ID, q.ID, &r.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	session, err := users.NewSession(ctx, u.ID, "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return q, func(method, path string, body any) *httptest.ResponseRecorder {
		return e.request(method, path, body, func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "openholm_session", Value: session}) })
	}
}

func TestCrossSiteMessages(t *testing.T) {
	e := newEnv(t)
	q, both := e.other(t)
	f := e.create(t, both, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	if _, err := e.db.ExecContext(context.Background(),
		`INSERT INTO forms_deliveries (submission_id, channel, status, attempts, last_error, updated_at) VALUES (?, 'email', 'failed', 6, 'x', '2026-11-23T10:00:00.000Z')`, id); err != nil {
		t.Fatal(err)
	}
	foreign := msgPath(q.ID, fmt.Sprintf("/messages/%d", id))
	for _, op := range []struct {
		method string
		path   string
		body   any
	}{
		{"GET", foreign, nil},
		{"PATCH", foreign, map[string]any{"read": true, "folder": "spam", "note": "mine now"}},
		{"DELETE", foreign, nil},
		{"POST", foreign + "/deliveries/email/retry", nil},
	} {
		wantProblem(t, both(op.method, op.path, op.body), 404, "not_found")
	}

	// Site Q sees none of site P's messages or counts, and P's message is untouched.
	if rows := decode[pageOut](t, both("GET", msgPath(q.ID, "/messages"), nil), 200).Messages; len(rows) != 0 {
		t.Errorf("site Q lists %+v", rows)
	}
	if rows := decode[pageOut](t, both("GET", msgPath(q.ID, fmt.Sprintf("/messages?form=%d", f.ID)), nil), 200).Messages; len(rows) != 0 {
		t.Errorf("site Q lists by P's form id: %+v", rows)
	}
	folders := decode[struct {
		All   struct{ Inbox, Unread, Spam int }
		Forms []struct{ ID int64 }
	}](t, both("GET", msgPath(q.ID, "/folders"), nil), 200)
	if folders.All.Inbox != 0 || folders.All.Unread != 0 || len(folders.Forms) != 0 {
		t.Errorf("site Q folders = %+v", folders)
	}
	var folder, note string
	var read any
	var status string
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT s.folder, s.note, s.read_at, d.status FROM forms_submissions s JOIN forms_deliveries d ON d.submission_id = s.id WHERE s.id = ?`, id).
		Scan(&folder, &note, &read, &status); err != nil || folder != "inbox" || note != "" || read != nil || status != "failed" {
		t.Errorf("site P's message changed: %q %q %v %q (%v)", folder, note, read, status, err)
	}
	// Under its own site the same calls work.
	if rec := both("GET", e.mp(fmt.Sprintf("/messages/%d", id)), nil); rec.Code != 200 {
		t.Errorf("own site: %d %s", rec.Code, rec.Body)
	}
}

func TestCrossSiteForms(t *testing.T) {
	e := newEnv(t)
	q, both := e.other(t)
	qPath := func(suffix string) string { return msgPath(q.ID, "/forms"+suffix) }
	f := e.create(t, both, "Contact", "contact")
	e.pageWith(t, "en", "home", "Home", f.ID)
	e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	e.msg(t, f.ID, "inbox", "2026-11-23T10:01:00.000Z")
	one := fmt.Sprintf("/%d", f.ID)

	wantProblem(t, both("GET", qPath(one), nil), 404, "not_found")
	wantProblem(t, both("PUT", qPath(one), map[string]any{"name": "Hijacked", "version": f.Version}), 404, "not_found")
	wantProblem(t, both("DELETE", qPath(one), nil), 404, "not_found")
	wantProblem(t, both("POST", qPath(one+"/test"), nil), 404, "not_found")

	// Site Q's own form is empty: nothing of site P's counts or pages shows in its list.
	g := decode[formOut](t, both("POST", qPath(""), map[string]any{"name": "Contact", "preset": "contact"}), 201)
	list := decode[struct {
		Forms []struct {
			ID       int64
			Name     string
			Messages int
			Unread   int
			UsedOn   []forms.PageRef
		}
	}](t, both("GET", qPath(""), nil), 200)
	if len(list.Forms) != 1 || list.Forms[0].ID != g.ID || list.Forms[0].Messages != 0 || list.Forms[0].Unread != 0 || len(list.Forms[0].UsedOn) != 0 {
		t.Errorf("site Q list = %+v", list.Forms)
	}
	if got := decode[formOut](t, both("GET", qPath(fmt.Sprintf("/%d", g.ID)), nil), 200); len(got.UsedOn) != 0 || len(got.LockedKeys) != 0 {
		t.Errorf("site Q form = %+v", got)
	}
	// Site P still has everything.
	own := decode[struct {
		Forms []struct {
			Name     string
			Messages int
			UsedOn   []forms.PageRef
		}
	}](t, both("GET", e.path(""), nil), 200)
	if len(own.Forms) != 1 || own.Forms[0].Name != "Contact" || own.Forms[0].Messages != 2 || len(own.Forms[0].UsedOn) != 1 {
		t.Errorf("site P list = %+v", own.Forms)
	}
	if got := decode[formOut](t, both("GET", e.path(one), nil), 200); got.Name != "Contact" {
		t.Errorf("site P form = %+v", got)
	}
}

// A form text or an option label for a language the site does not have is refused at its own pointer.
func TestFormLocalesRefused(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	f.Texts["de"] = forms.FormText{Button: "Senden"}
	p := wantProblem(t, e.save(admin, f), 422, "invalid_form")
	if len(p.Errors) != 1 || p.Errors[0].Location != "/texts/de" {
		t.Errorf("errors = %+v", p.Errors)
	}
	delete(f.Texts, "de")
	f.Fields[0].Texts["de"] = forms.FieldText{Label: "Name"}
	p = wantProblem(t, e.save(admin, f), 422, "invalid_form")
	if len(p.Errors) != 1 || p.Errors[0].Location != "/fields/0/texts/de" {
		t.Errorf("errors = %+v", p.Errors)
	}
	delete(f.Fields[0].Texts, "de")
	if rec := e.save(admin, f); rec.Code != 200 {
		t.Errorf("a form in the site's languages = %d %s", rec.Code, rec.Body)
	}
}
