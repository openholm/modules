package forms_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"openholm.com/modules/forms"
)

// A page in the trash uses no form, even with its live columns still set: the trash marks alone leave it out.
func TestUsedOnSkipsTrashed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := e.create(t, e.adminAs(t, "admin"), "Contact", "contact")
	home := e.pageWith(t, "en", "home", "Home", f.ID)
	gone := e.pageWith(t, "en", "about", "About", f.ID)
	if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET trashed_at = '2026-12-02T10:00:00.000000000Z' WHERE id = ?`,
		gone); err != nil {
		t.Fatal(err)
	}
	used, err := forms.NewStore(e.db).UsedOn(ctx, e.site.ID, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := used[f.ID]; len(got) != 1 || got[0].ID != home {
		t.Errorf("used on = %+v, want home only", got)
	}
}

// The locked keys are read out of the JSON of the messages: every key of every message once, in byte order.
func TestFormsSubmissionKeysFromJSON(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := e.create(t, e.adminAs(t, "admin"), "Contact", "contact")
	st := forms.NewStore(e.db)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for i, keys := range [][]string{{"name", "email"}, {"name", "phone"}} {
		var data []forms.Value
		for _, k := range keys {
			data = append(data, forms.Value{Key: k, Label: k, Type: "text", Value: "x"})
		}
		sub := forms.Submission{SiteID: e.site.ID, FormID: f.ID, Folder: forms.FolderInbox, Locale: "en", PagePath: "/", Data: data}
		out, _, err := st.Submit(ctx, sub, "nonce-"+string(rune('a'+i)), now.Add(time.Hour), now, nil)
		if err != nil || out != forms.Stored {
			t.Fatalf("submit %d = %d, %v", i, out, err)
		}
	}
	got, err := st.LockedKeys(ctx, e.site.ID, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"email", "name", "phone"}; !slices.Equal(got, want) {
		t.Errorf("locked keys = %v, want %v", got, want)
	}
}

// A form block whose data is not an object (stored blocks are not validated here) matches no form and is no error.
func TestUsedOnToleratesNonObjectData(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := e.create(t, e.adminAs(t, "admin"), "Contact", "contact")
	home := e.pageWith(t, "en", "home", "Home", f.ID)
	blocks := `[{"id":"b1","type":"form","data":"text"},{"id":"b2","type":"form","data":7},{"id":"b3","type":"form","data":null}]`
	if _, err := e.db.ExecContext(ctx,
		`INSERT INTO content_entries (id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, doc_id,
		   published_slug, published_fields, published_blocks)
		 VALUES ('odd', ?, 'pages.page', 'en', 'odd', 'published', '{"title":"Odd"}', ?, '2026-11-23T10:00:00Z', '2026-11-23T10:00:00Z', 'odd',
		   'odd', '{"title":"Odd"}', ?)`, e.site.ID, blocks, blocks); err != nil {
		t.Fatal(err)
	}
	used, err := forms.NewStore(e.db).UsedOn(ctx, e.site.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := used[f.ID]; len(got) != 1 || got[0].ID != home {
		t.Errorf("used on = %+v, want home only", got)
	}
}

// The intro block (module sections) holds a form too: its page is listed as a form block's is. No other type counts.
func TestUsedOnIntroForm(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	f := e.create(t, e.adminAs(t, "admin"), "Contact", "contact")
	e.pageWith(t, "en", "contacts", "Contacts", f.ID)
	e.pageWith(t, "en", "about", "About", f.ID)
	for slug, typ := range map[string]string{"contacts": "intro", "about": "cards"} {
		b := fmt.Sprintf(`[{"id":"b1","type":%q,"data":{"title":"T","form":%d}}]`, typ, f.ID)
		if _, err := e.db.ExecContext(ctx, `UPDATE content_entries SET blocks = ?, published_blocks = ? WHERE slug = ?`, b, b, slug); err != nil {
			t.Fatal(err)
		}
	}
	used, err := forms.NewStore(e.db).UsedOn(ctx, e.site.ID, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := used[f.ID]; len(got) != 1 || got[0].Slug != "contacts" {
		t.Errorf("used on = %+v, want contacts only", got)
	}
}
