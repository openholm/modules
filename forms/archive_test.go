package forms_test

import (
	"context"
	"fmt"
	"testing"
)

// archive moves message id of the site to the Archive.
func (e env) archive(t *testing.T, as caller, id int64) {
	t.Helper()
	m := decode[messageOut](t, as("PATCH", e.mp(fmt.Sprintf("/messages/%d", id)), map[string]any{"folder": "archive"}), 200)
	if m.Folder != "archive" {
		t.Fatalf("archived message answers folder %q", m.Folder)
	}
}

func TestArchiveAndBack(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	stay := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:01:00.000Z")
	one := e.mp(fmt.Sprintf("/messages/%d", id))
	want := func(step, folder string, list ...int64) {
		t.Helper()
		got := ids(decode[pageOut](t, admin("GET", e.mp("/messages?folder="+folder), nil), 200).Messages)
		if fmt.Sprint(got) != fmt.Sprint(list) {
			t.Errorf("%s: %s = %v, want %v", step, folder, got, list)
		}
	}
	state := func() (folder string, spamAt, archivedAt, readAt *string) {
		t.Helper()
		if err := e.db.QueryRowContext(context.Background(),
			`SELECT folder, spam_at, archived_at, read_at FROM forms_submissions WHERE id = ?`, id).
			Scan(&folder, &spamAt, &archivedAt, &readAt); err != nil {
			t.Fatal(err)
		}
		return
	}

	e.archive(t, admin, id)
	want("archived", "inbox", stay)
	want("archived", "archive", id)
	want("archived", "spam")
	if folder, spamAt, archivedAt, readAt := state(); folder != "inbox" || spamAt != nil || archivedAt == nil || readAt != nil {
		t.Errorf("archived row = %q %v %v %v", folder, spamAt, archivedAt, readAt)
	}

	admin("PATCH", one, map[string]any{"folder": "spam"})
	want("archive to spam", "archive")
	want("archive to spam", "spam", id)
	if folder, spamAt, archivedAt, _ := state(); folder != "spam" || spamAt == nil || archivedAt != nil {
		t.Errorf("spam row = %q %v %v", folder, spamAt, archivedAt)
	}

	// Out of Spam into the Archive: the purge clock stops.
	e.archive(t, admin, id)
	want("spam to archive", "spam")
	want("spam to archive", "archive", id)
	if folder, spamAt, _, _ := state(); folder != "inbox" || spamAt != nil {
		t.Errorf("row archived from Spam = %q %v", folder, spamAt)
	}

	admin("PATCH", one, map[string]any{"folder": "inbox"})
	want("back", "inbox", id, stay)
	want("back", "archive")
}

// The form's messages go with it, so archived ones keep it like those of the Inbox.
func TestArchiveKeepsTheForm(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	id := e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	e.archive(t, admin, id)
	wantProblem(t, admin("DELETE", e.path(fmt.Sprintf("/%d", f.ID)), nil), 409, "has_messages")
	if rec := admin("DELETE", e.mp(fmt.Sprintf("/messages/%d", id)), nil); rec.Code != 204 {
		t.Fatalf("delete message = %d %s", rec.Code, rec.Body)
	}
	if rec := admin("DELETE", e.path(fmt.Sprintf("/%d", f.ID)), nil); rec.Code != 200 {
		t.Errorf("delete form = %d %s", rec.Code, rec.Body)
	}
}

func TestCSVOfTheArchive(t *testing.T) {
	e := newEnv(t)
	admin := e.adminAs(t, "admin")
	f := e.create(t, admin, "Contact", "contact")
	e.msg(t, f.ID, "inbox", "2026-11-23T10:00:00.000Z")
	id := e.insert(t, e.site.ID, f.ID, "inbox", "2026-11-23T10:01:00.000Z", "", vals("Archived", "", "x"))
	e.archive(t, admin, id)
	for folder, name := range map[string]string{"inbox": "Ann", "archive": "Archived"} {
		got := readCSV(t, admin("GET", e.mp("/messages.csv?folder="+folder), nil), ',')
		if len(got) != 2 || got[1][4] != name {
			t.Errorf("%s export = %q, want one message of %s", folder, got, name)
		}
	}
}
