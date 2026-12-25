package forms_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"openholm.com/modules/forms"
)

const bom = "\xEF\xBB\xBF"

// readCSV checks the BOM of an export and reads its records with separator comma.
func readCSV(t *testing.T, rec *httptest.ResponseRecorder, comma rune) [][]string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	body := rec.Body.Bytes()
	if !bytes.HasPrefix(body, []byte(bom)) {
		t.Fatalf("no BOM: %q", body[:min(len(body), 20)])
	}
	r := csv.NewReader(bytes.NewReader(body[len(bom):]))
	r.Comma = comma
	r.FieldsPerRecord = -1
	all, err := r.ReadAll()
	if err != nil {
		t.Fatalf("read csv: %v\n%s", err, body)
	}
	return all
}

func (e env) setZone(t *testing.T, tz string) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `INSERT INTO core_settings (site_id, grp, value, updated_at) VALUES (?, 'general', ?, '2026-01-01T00:00:00Z')`,
		e.site.ID, `{"timeZone":"`+tz+`"}`); err != nil {
		t.Fatal(err)
	}
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("%s =\n %q\nwant\n %q", what, got, want)
	}
}

func TestCSVInboxOfAllForms(t *testing.T) {
	e := newEnv(t)
	e.setZone(t, "Europe/Kyiv")
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	order := e.create(t, admin, "Order", "order")
	e.insert(t, e.site.ID, contact.ID, "inbox", "2026-11-02T10:42:00.000Z", "", vals("Ann", "ann@example.com", "Hello"))
	e.insert(t, e.site.ID, order.ID, "inbox", "2026-11-03T08:00:00.000Z", "", []forms.Value{
		{Key: "name", Label: "Name", Type: "text", Value: "Bob"},
		{Key: "budget", Label: "Budget", Type: "select", Value: "Up to 1,000"},
	})
	old := e.insert(t, e.site.ID, contact.ID, "inbox", "2026-11-01T00:00:00.000Z", "", []forms.Value{
		{Key: "name", Label: "Name", Type: "text", Value: "Олена"},
		{Key: "company", Label: "Company", Type: "text", Value: "ТОВ «Сад»"},
	})
	if _, err := e.db.ExecContext(context.Background(), `UPDATE forms_submissions SET note = 'called back' WHERE id = ?`, old); err != nil {
		t.Fatal(err)
	}
	e.insert(t, e.site.ID, contact.ID, "spam", "2026-11-04T00:00:00.000Z", "links", vals("Bot", "bot@example.com", "Buy"))

	got := readCSV(t, admin("GET", e.mp("/messages.csv?folder=inbox"), nil), ',')
	if len(got) != 4 {
		t.Fatalf("records = %d, want header + 3: %q", len(got), got)
	}
	eq(t, "header", got[0], []string{"Date (Europe/Kyiv)", "Form", "Page", "Language",
		"Name", "E-mail", "Message", "Budget", "Deadline", "About the project", "Company", "Note"})
	eq(t, "row 1", got[1], []string{"2026-11-03 10:00", "Order", "http://p.localhost/contacts", "en", "Bob", "", "", "Up to 1,000", "", "", "", ""})
	eq(t, "row 2", got[2], []string{"2026-11-02 12:42", "Contact", "http://p.localhost/contacts", "en", "Ann", "ann@example.com", "Hello", "", "", "", "", ""})
	eq(t, "row 3", got[3], []string{"2026-11-01 02:00", "Contact", "http://p.localhost/contacts", "en", "Олена", "", "", "", "", "", "ТОВ «Сад»", "called back"})

	// Exporting reads nothing: every message stays unread.
	var unread int
	if err := e.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM forms_submissions WHERE read_at IS NULL`).Scan(&unread); err != nil || unread != 4 {
		t.Errorf("unread = %d (%v), want 4", unread, err)
	}
}

func TestCSVSpamOfOneForm(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	order := e.create(t, admin, "Order", "order")
	e.insert(t, e.site.ID, contact.ID, "spam", "2026-11-02T10:00:00.000Z", "Mostly links", vals("Bot", "bot@example.com", "=HYPERLINK(\"x\")"))
	e.insert(t, e.site.ID, contact.ID, "inbox", "2026-11-02T11:00:00.000Z", "", vals("Ann", "ann@example.com", "Hi"))
	e.insert(t, e.site.ID, order.ID, "spam", "2026-11-02T12:00:00.000Z", "Too fast", vals("Bot 2", "", ""))

	got := readCSV(t, admin("GET", e.mp(fmt.Sprintf("/messages.csv?folder=spam&form=%d", contact.ID)), nil), ',')
	if len(got) != 2 {
		t.Fatalf("records = %q, want header + 1", got)
	}
	eq(t, "header", got[0], []string{"Date (UTC)", "Form", "Page", "Language", "Spam reason", "Name", "E-mail", "Message", "Note"})
	eq(t, "row", got[1], []string{"2026-11-02 10:00", "Contact", "http://p.localhost/contacts", "en", "Mostly links", "Bot", "bot@example.com", "'=HYPERLINK(\"x\")", ""})
}

func TestCSVSemicolonRoundTrip(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	text := "He said \"hi\", then; left\nline 2"
	e.insert(t, e.site.ID, contact.ID, "inbox", "2026-11-02T10:00:00.000Z", "", vals("Ann; Bob", "ann@example.com", text))

	rec := admin("GET", e.mp("/messages.csv?sep=semicolon"), nil)
	if !strings.Contains(rec.Body.String(), "\r\n") || strings.Contains(strings.ReplaceAll(rec.Body.String(), "\r\n", ""), "\r") {
		t.Errorf("lines do not end in CRLF: %q", rec.Body.String())
	}
	got := readCSV(t, rec, ';')
	if len(got) != 2 || got[1][4] != "Ann; Bob" || got[1][6] != text {
		t.Errorf("records = %q", got)
	}
	wantProblem(t, admin("GET", e.mp("/messages.csv?sep=tab"), nil), 400, "validation")
}

func TestCSVFileName(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Заявка", "contact")
	e.msg(t, f.ID, "inbox", "2026-11-02T10:00:00.000Z")
	day := time.Now().UTC().Format("2006-01-02")

	cd := admin("GET", e.mp(fmt.Sprintf("/messages.csv?form=%d", f.ID)), nil).Header().Get("Content-Disposition")
	if want := "attachment; filename*=UTF-8''p.localhost-inbox-%D0%B7%D0%B0%D1%8F%D0%B2%D0%BA%D0%B0-" + day + ".csv"; cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}
	cd = admin("GET", e.mp("/messages.csv?folder=spam"), nil).Header().Get("Content-Disposition")
	if want := "attachment; filename*=UTF-8''p.localhost-spam-all-forms-" + day + ".csv"; cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}
}

func TestCSVNeedsInbox(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	e.msg(t, f.ID, "inbox", "2026-11-02T10:00:00.000Z")
	if rec := e.adminAs(t, "editor")("GET", e.mp("/messages.csv"), nil); rec.Code != http.StatusForbidden {
		t.Errorf("editor = %d, want 403", rec.Code)
	}
	wantProblem(t, e.tokenAs(t, "admin")("GET", e.mp("/messages.csv"), nil), 403, "token_forbidden")
}

func TestCSVOtherSite(t *testing.T) {
	e := newEnv(t)
	q, both := e.other(t)
	f := e.create(t, both, "Contact", "contact")
	e.msg(t, f.ID, "inbox", "2026-11-02T10:00:00.000Z")
	got := readCSV(t, both("GET", msgPath(q.ID, fmt.Sprintf("/messages.csv?form=%d", f.ID)), nil), ',')
	if len(got) != 1 {
		t.Errorf("site Q exports P's messages: %q", got)
	}
}

// A spreadsheet may split a file on the other separator (Excel with European settings splits on ";"): every cell is
// quoted, so no part of a value can start a cell of its own.
func TestCSVQuotesEveryCell(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	e.insert(t, e.site.ID, contact.ID, "inbox", "2026-11-02T10:00:00.000Z", "", vals("x;=1+1", "a,=2+2", "x\n=3+3"))
	for _, sep := range []string{"comma", "semicolon"} {
		body := strings.TrimPrefix(admin("GET", e.mp("/messages.csv?sep="+sep), nil).Body.String(), bom)
		for _, want := range []string{`"x;'=1+1"`, `"a,'=2+2"`, "\"x\n'=3+3\"", `"Contact"`, `"Date (UTC)"`} {
			if !strings.Contains(body, want) {
				t.Errorf("sep=%s: no %q in\n%s", sep, want, body)
			}
		}
	}
}

// Opened with the other separator (the wrong variant picked, or Excel guessing), quotes may not hold, yet no cell
// starts a formula.
func TestCSVOtherSeparatorStartsNoFormula(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	contact := e.create(t, admin, "Contact", "contact")
	e.insert(t, e.site.ID, contact.ID, "inbox", "2026-11-02T10:00:00.000Z", "",
		vals("x;=HYPERLINK(\"http://e.test\")", "a,@SUM(A1)", "line\n-2+3\r\n+cmd|' /C calc'!A0"))
	for sep, other := range map[string]rune{"comma": ';', "semicolon": ','} {
		body := strings.TrimPrefix(admin("GET", e.mp("/messages.csv?sep="+sep), nil).Body.String(), bom)
		// Excel takes a quote only at the start of a cell: split on the other separator and on line breaks alone.
		for _, line := range strings.FieldsFunc(body, func(r rune) bool { return r == '\n' || r == '\r' }) {
			for _, cell := range strings.Split(line, string(other)) {
				c := strings.TrimLeft(cell, " \"")
				if c != "" && strings.ContainsRune("=+-@", rune(c[0])) {
					t.Errorf("sep=%s read with %q: a cell starts a formula: %q", sep, other, cell)
				}
			}
		}
	}
}
