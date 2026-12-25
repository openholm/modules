package forms_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"
)

type emptied struct {
	Deleted int `json:"deleted"`
}

// countFolder is the number of messages of site siteID in folder (of form formID when not 0).
func (e env) countFolder(t *testing.T, siteID, formID int64, folder string) int {
	t.Helper()
	q := `SELECT COUNT(*) FROM forms_submissions WHERE site_id = ? AND folder = ?`
	args := []any{siteID, folder}
	if formID != 0 {
		q += ` AND form_id = ?`
		args = append(args, formID)
	}
	var n int
	if err := e.db.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// spamSetup: on site P, Contact has 2 spam and 1 inbox message and Order 1 spam; site Q has 1 spam of its own form.
func spamSetup(t *testing.T) (e env, admin caller, contact, order formOut, qSite int64, qForm formOut) {
	t.Helper()
	e = newEnv(t)
	q, both := e.other(t)
	admin = both
	contact = e.create(t, admin, "Contact", "contact")
	order = e.create(t, admin, "Order", "order")
	e.msg(t, contact.ID, "spam", "2026-11-23T10:00:00.000Z")
	e.msg(t, contact.ID, "spam", "2026-11-23T10:01:00.000Z")
	e.msg(t, contact.ID, "inbox", "2026-11-23T10:02:00.000Z")
	e.msg(t, order.ID, "spam", "2026-11-23T10:03:00.000Z")
	qForm = decode[formOut](t, admin("POST", fmt.Sprintf("/modules/forms/%d/forms", q.ID), map[string]any{"name": "Q form", "preset": "contact"}), 201)
	e.insert(t, q.ID, qForm.ID, "spam", "2026-11-23T10:04:00.000Z", "", vals("Bot", "bot@example.com", "Buy"))
	return e, admin, contact, order, q.ID, qForm
}

func TestEmptySpamDeletesOnlyTheSitesSpam(t *testing.T) {
	e, admin, contact, _, q, _ := spamSetup(t)
	if got := decode[emptied](t, admin("POST", e.mp("/spam/empty"), map[string]any{"form": 0}), 200); got.Deleted != 3 {
		t.Errorf("deleted = %d, want 3", got.Deleted)
	}
	if n := e.countFolder(t, e.site.ID, 0, "spam"); n != 0 {
		t.Errorf("site spam left = %d", n)
	}
	if n := e.countFolder(t, e.site.ID, contact.ID, "inbox"); n != 1 {
		t.Errorf("inbox = %d, want 1", n)
	}
	if n := e.countFolder(t, q, 0, "spam"); n != 1 {
		t.Errorf("other site's spam = %d, want 1", n)
	}
}

func TestEmptySpamOfOneForm(t *testing.T) {
	e, admin, contact, order, _, _ := spamSetup(t)
	if got := decode[emptied](t, admin("POST", e.mp("/spam/empty"), map[string]any{"form": contact.ID}), 200); got.Deleted != 2 {
		t.Errorf("deleted = %d, want 2", got.Deleted)
	}
	if n := e.countFolder(t, e.site.ID, order.ID, "spam"); n != 1 {
		t.Errorf("Order spam = %d, want 1", n)
	}
	if n := e.countFolder(t, e.site.ID, contact.ID, "inbox"); n != 1 {
		t.Errorf("Contact inbox = %d, want 1", n)
	}
}

func TestEmptySpamForeignOrEmpty(t *testing.T) {
	e, admin, _, _, q, qForm := spamSetup(t)
	if got := decode[emptied](t, admin("POST", e.mp("/spam/empty"), map[string]any{"form": qForm.ID}), 200); got.Deleted != 0 {
		t.Errorf("deleted by a foreign form id = %d, want 0", got.Deleted)
	}
	if n := e.countFolder(t, q, 0, "spam"); n != 1 {
		t.Errorf("other site's spam = %d, want 1", n)
	}
	if n := e.countFolder(t, e.site.ID, 0, "spam"); n != 3 {
		t.Errorf("site spam = %d, want 3", n)
	}
	decode[emptied](t, admin("POST", e.mp("/spam/empty"), map[string]any{"form": 0}), 200)
	if got := decode[emptied](t, admin("POST", e.mp("/spam/empty"), map[string]any{"form": 0}), 200); got.Deleted != 0 {
		t.Errorf("second empty deleted %d", got.Deleted)
	}
}

func TestEmptySpamNeedsInbox(t *testing.T) {
	e, _, _, _, _, _ := spamSetup(t)
	editor := e.adminAs(t, "editor")
	if rec := editor("POST", e.mp("/spam/empty"), map[string]any{"form": 0}); rec.Code != http.StatusForbidden {
		t.Errorf("editor = %d, want 403: %s", rec.Code, rec.Body)
	}
	wantProblem(t, e.tokenAs(t, "admin")("POST", e.mp("/spam/empty"), map[string]any{"form": 0}), 403, "token_forbidden")
	if n := e.countFolder(t, e.site.ID, 0, "spam"); n != 3 {
		t.Errorf("refused calls deleted spam: %d left", n)
	}
}
