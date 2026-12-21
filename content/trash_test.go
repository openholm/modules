package content

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"openholm.com/core/db"
	"openholm.com/core/db/dbtest"
	"openholm.com/core/migrate"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/content/migrations"
)

// trash moves entry en to the trash as user 8 and returns the trash id.
func (e env) trash(t *testing.T, en module.Entry) string {
	t.Helper()
	id, err := e.coll().Delete(context.Background(), e.site.ID, en.ID, e.get(t, en.ID).Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("Delete returned no trash id")
	}
	return id
}

func (e env) trashList(t *testing.T) []module.TrashedDoc {
	t.Helper()
	docs, err := e.coll().Trash(context.Background(), e.site.ID)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func (e env) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.c.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The trash migration adds columns only: entries, their revisions and old addresses stay as they were.
func TestTrashMigrationKeepsData(t *testing.T) {
	dbtest.SQLiteOnly(t) // SQLite migration 00007 on SQLite data
	ctx := context.Background()
	b, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "openholm.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	upTo6 := fstest.MapFS{}
	for _, name := range []string{"00001_entries.sql", "00002_authors.sql", "00003_drafts.sql", "00004_restored_from.sql",
		"00005_translations.sql", "00006_created_by_token.sql"} {
		raw, err := fs.ReadFile(migrations.FS, "sqlite/"+name)
		if err != nil {
			t.Fatal(err)
		}
		upTo6["sqlite/"+name] = &fstest.MapFile{Data: raw}
	}
	if err := migrate.Up(ctx, b, []migrate.Set{{Owner: "content", FS: upTo6}}); err != nil {
		t.Fatal(err)
	}
	d := b
	if _, err := d.Exec(`PRAGMA foreign_keys = OFF`); err != nil { // no sites table here
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at,
		   published_slug, published_fields, published_blocks, published_version, last_published_at)
		 VALUES ('e1', 'e1', 1, 'test.doc', 'en', 'b', 'published', '{"title":"T"}', '[]', '2026-11-01T10:00:00.000000000Z',
		   '2026-11-02T10:00:00.000000000Z', 'b', '{"title":"T"}', '[]', 2, '2026-11-02T10:00:00.000000000Z')`,
		`INSERT INTO content_revisions (entry_id, site_id, kind, n, slug, fields, blocks, created_at)
		 VALUES ('e1', 1, 'version', 1, 'a', '{"title":"T"}', '[]', '2026-11-01T10:00:00.000000000Z')`,
		`INSERT INTO content_revisions (entry_id, site_id, kind, n, slug, fields, blocks, created_at)
		 VALUES ('e1', 1, 'version', 2, 'b', '{"title":"T"}', '[]', '2026-11-02T10:00:00.000000000Z')`,
		`INSERT INTO content_slugs (site_id, type, locale, slug, entry_id, created_at)
		 VALUES (1, 'test.doc', 'en', 'a', 'e1', '2026-11-02T10:00:00.000000000Z')`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	migrateAll(t, d)

	var slug, live, fields string
	var trashed sql.NullString
	if err := d.QueryRow(`SELECT slug, published_slug, fields, trashed_at FROM content_entries WHERE id = 'e1'`).
		Scan(&slug, &live, &fields, &trashed); err != nil {
		t.Fatal(err)
	}
	if slug != "b" || live != "b" || fields != `{"title":"T"}` || trashed.Valid {
		t.Errorf("entry after the migration = slug %q live %q fields %s trashed %v", slug, live, fields, trashed)
	}
	var revs, slugs int
	d.QueryRow(`SELECT count(*) FROM content_revisions WHERE entry_id = 'e1'`).Scan(&revs)
	d.QueryRow(`SELECT count(*) FROM content_slugs WHERE entry_id = 'e1' AND slug = 'a'`).Scan(&slugs)
	if revs != 2 || slugs != 1 {
		t.Errorf("after the migration: %d revisions, %d old slugs; want 2 and 1", revs, slugs)
	}
	// One entry per document and language among the entries outside the trash only.
	insert := `INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, trashed_at)
		VALUES (?, 'e1', 1, 'test.doc', 'en', ?, 'draft', '{}', '[]', 'a', 'a', ?)`
	if _, err := d.Exec(insert, "e2", "~trash-e2", "2026-11-03T10:00:00.000000000Z"); err != nil {
		t.Errorf("a trashed entry of the same language refused: %v", err)
	}
	if _, err := d.Exec(insert, "e3", "c", nil); err == nil {
		t.Error("two entries of one document and language outside the trash accepted")
	}
}

// The trash migration can be undone also when a trashed language was translated again: the trash is emptied first, so
// the unique index of a document's languages comes back.
func TestTrashMigrationDownEmptiesTrash(t *testing.T) {
	dbtest.SQLiteOnly(t) // the Down of SQLite migration 00007
	d := m3DB(t)
	migrateAll(t, d)
	insert := `INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, trashed_at)
		VALUES (?, 'doc', 1, 'test.doc', 'en', ?, 'draft', '{}', '[]', 'a', 'a', ?)`
	// The same language twice: one trashed, one translated again meanwhile.
	for _, r := range []struct {
		id, slug string
		at       any
	}{{"t1", "~trash-t1", "2026-11-03T10:00:00.000000000Z"}, {"l1", "again", nil}} {
		if _, err := d.Exec(insert, r.id, r.slug, r.at); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := fs.ReadFile(migrations.FS, "sqlite/00007_trash.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, down, ok := strings.Cut(string(raw), "-- +goose Down")
	if !ok {
		t.Fatal("00007_trash.sql has no Down section")
	}
	if _, err := d.Exec(down); err != nil {
		t.Fatalf("Down with a trashed language translated again: %v", err)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM content_entries WHERE doc_id = 'doc'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("entries of the document after Down = %d, err %v; want the one outside the trash", n, err)
	}
}

// A live page whose draft has another address loses no public address when it is trashed: the address it was live at
// stays an old address of the entry, so after a restore and a publish it redirects to the new one.
func TestTrashKeepsLiveAddressOfRenamedDraft(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.edit(t, e.publish(t, e.create(t, "about"), 7, ""), 7, "me", "Hello") // live at "about", the draft says "me"
	if n := e.count(t, `SELECT count(*) FROM content_slugs WHERE entry_id = ?`, en.ID); n != 0 {
		t.Fatalf("old addresses before the delete = %d, want 0", n)
	}
	trashID := e.trash(t, en)
	if n := e.count(t, `SELECT count(*) FROM content_slugs WHERE entry_id = ? AND slug = 'about'`, en.ID); n != 1 {
		t.Errorf("old addresses after the delete = %d, want the live address kept", n)
	}
	// Nothing answers while it is in the trash.
	if got, ok := e.redirect("about"); ok {
		t.Errorf("Redirect(about) in the trash = %q, want no page", got)
	}
	back, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9)
	if err != nil || len(back) != 1 {
		t.Fatalf("restore = %+v, %v", back, err)
	}
	e.publish(t, back[0], 7, "")
	if got, ok := e.redirect("about"); !ok || got != "me" {
		t.Errorf("Redirect(about) after restore and publish = %q, %v; want me", got, ok)
	}
}

// Delete moves an entry to the trash: it is gone from every read but the trash, and its rows stay.
func TestDeleteMovesToTrash(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.rename(t, e.publish(t, e.create(t, "about"), 7, ""), "me") // "about" becomes an old address

	if _, err := e.coll().Delete(ctx, e.site.ID, en.ID, "stale", 8); !errors.Is(err, module.ErrConflict) {
		t.Fatalf("stale delete err = %v, want ErrConflict", err)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID+1, en.ID, en.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("delete on another site err = %v, want ErrEntryNotFound", err)
	}
	trashID := e.trash(t, en)

	if _, err := e.coll().Get(ctx, e.site.ID, en.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("Get of a trashed entry err = %v, want ErrEntryNotFound", err)
	}
	if _, err := e.coll().History(ctx, e.site.ID, en.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("History of a trashed entry err = %v, want ErrEntryNotFound", err)
	}
	if list, _ := e.coll().List(ctx, e.site.ID, "en"); len(list) != 0 {
		t.Errorf("list = %+v, want the trashed entry left out", list)
	}
	if _, err := e.coll().Delete(ctx, e.site.ID, en.ID, en.Version, 8); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("second delete err = %v, want ErrEntryNotFound", err)
	}
	in := e.save("me", "[]")
	in.Version = en.Version
	if _, err := e.coll().Update(ctx, en.ID, in); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("update of a trashed entry err = %v, want ErrEntryNotFound", err)
	}

	docs := e.trashList(t)
	if len(docs) != 1 || docs[0].TrashID != trashID || docs[0].DocID != en.DocID || docs[0].TrashedBy != 8 || docs[0].TrashedAt.IsZero() {
		t.Fatalf("trash = %+v", docs)
	}
	want := module.TrashedEntry{ID: en.ID, Locale: "en", Slug: "me", Title: "Hello", Before: "published"}
	if len(docs[0].Entries) != 1 || docs[0].Entries[0] != want {
		t.Errorf("trash entries = %+v, want %+v", docs[0].Entries, want)
	}

	// No page, no old address, no link.
	if _, err := e.c.Published(ctx, e.site.ID, "test.doc", "en", "me"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Published(me) err = %v, want ErrNotFound", err)
	}
	if got, ok := e.redirect("about"); ok {
		t.Errorf("Redirect(about) = %q, want no page", got)
	}
	if got, ok := e.urlOf("test.doc", en.DocID, "en"); ok {
		t.Errorf("URLOf = %q, want none", got)
	}
	if live, _ := e.c.Live(ctx, e.site.ID, "test.doc"); len(live) != 0 {
		t.Errorf("Live = %+v, want none", live)
	}
	if n := e.count(t, `SELECT count(*) FROM content_slugs WHERE entry_id = ?`, en.ID); n != 1 {
		t.Errorf("old addresses kept = %d, want 1", n)
	}
	if n := e.count(t, `SELECT count(*) FROM content_revisions WHERE entry_id = ?`, en.ID); n != 2 {
		t.Errorf("revisions kept = %d, want 2", n)
	}
}

// DeleteDocument moves every language of the document under one trash id: one trash row.
func TestDeleteDocumentOneRow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")

	trashID, gone, err := e.coll().DeleteDocument(ctx, e.site.ID, uk.ID, e.get(t, uk.ID).Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if trashID == "" || len(gone) != 2 || gone[0].Locale != "en" || gone[1].Locale != "uk" || gone[0].Slug != "about" || gone[0].Live == nil {
		t.Errorf("trash id %q, gone = %+v; want en (live) and uk as they were", trashID, gone)
	}
	docs := e.trashList(t)
	if len(docs) != 1 || docs[0].TrashID != trashID || len(docs[0].Entries) != 2 {
		t.Fatalf("trash = %+v, want one row of two entries", docs)
	}
	if got := docs[0].Entries; got[0].Locale != "en" || got[0].Before != "published" || got[1].Locale != "uk" || got[1].Before != "draft" {
		t.Errorf("trash entries = %+v", got)
	}
	for _, id := range []string{en.ID, uk.ID} {
		if _, err := e.coll().Get(ctx, e.site.ID, id); !errors.Is(err, module.ErrEntryNotFound) {
			t.Errorf("%s still there: %v", id, err)
		}
	}
	for _, l := range []string{"en", "uk"} {
		if list, _ := e.coll().List(ctx, e.site.ID, l); len(list) != 0 {
			t.Errorf("list %s = %+v, want none", l, list)
		}
	}
	// The row comes back together: uk is still the translation of en.
	if _, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9); err != nil {
		t.Fatal(err)
	}
	if got := e.get(t, uk.ID); got.SourceLocale != "en" || got.SourceVersion != 1 {
		t.Errorf("uk after the restore = source %q v%d, want en v1", got.SourceLocale, got.SourceVersion)
	}
}

// While an entry is in the trash, its address and its language are free.
func TestTrashFreesAddressAndLanguage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.publish(t, e.translate(t, en, "uk", "copy"), 7, "")
	e.trash(t, uk)

	again := e.translate(t, e.get(t, en.ID), "uk", "copy")
	if again.Slug != "about" || again.ID == uk.ID {
		t.Errorf("new uk = %+v, want a new entry at about", again)
	}

	team := e.publish(t, e.create(t, "team"), 7, "")
	e.trash(t, team)
	if _, err := e.coll().Create(ctx, e.save("team", "[]")); err != nil {
		t.Errorf("create at a trashed page's address: %v", err)
	}
}

// Restore brings the entry back as a draft at its address, with its history; an old address another page took
// meanwhile is gone, the others are back.
func TestRestoreAsDraft(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.publish(t, e.create(t, "a"), 7, "")
	en = e.rename(t, en, "b")
	en = e.rename(t, en, "c") // old addresses a, b
	trashID := e.trash(t, en)

	other := e.publish(t, e.create(t, "a"), 7, "") // takes the old address a
	_ = other

	back, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 1 || back[0].ID != en.ID || back[0].Status != "draft" || back[0].Live != nil || back[0].Slug != "c" {
		t.Fatalf("restored = %+v", back)
	}
	got := e.get(t, en.ID)
	if got.Status != "draft" || got.Slug != "c" || got.Title != "Hello" || got.Version == en.Version {
		t.Errorf("after restore = %+v", got)
	}
	if h := e.history(t, en.ID); len(h) != 3 {
		t.Errorf("history = %d revisions, want 3", len(h))
	}
	if n := e.count(t, `SELECT count(*) FROM content_entries WHERE id = ? AND trashed_at IS NULL AND trashed_by IS NULL
		AND trash_id IS NULL AND trashed_slug IS NULL AND trashed_status IS NULL`, en.ID); n != 1 {
		t.Error("trash marks left on the restored entry")
	}
	if len(e.trashList(t)) != 0 {
		t.Error("the trash still lists the restored row")
	}
	var slugs []string
	rows, err := e.c.db.Query(`SELECT slug FROM content_slugs WHERE entry_id = ? ORDER BY slug`, en.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		rows.Scan(&s)
		slugs = append(slugs, s)
	}
	rows.Close()
	if !slices.Equal(slugs, []string{"b"}) {
		t.Errorf("old addresses = %v, want [b]", slugs)
	}
	e.publish(t, got, 7, "")
	if target, ok := e.redirect("b"); !ok || target != "c" {
		t.Errorf("Redirect(b) = %q, %v; want c", target, ok)
	}
	if _, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("second restore err = %v, want ErrEntryNotFound", err)
	}
}

// The trash keeps the newest draft: a live entry with newer edits comes back with those edits.
func TestTrashKeepsNewestDraft(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.publish(t, e.create(t, "about"), 7, "")
	en = e.edit(t, en, 7, "about", "Newer")
	trashID := e.trash(t, en)
	if docs := e.trashList(t); len(docs) != 1 || docs[0].Entries[0].Before != "changed" || docs[0].Entries[0].Title != "Newer" {
		t.Errorf("trash = %+v, want Before changed", docs)
	}
	if _, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9); err != nil {
		t.Fatal(err)
	}
	got := e.get(t, en.ID)
	if got.Title != "Newer" || got.Status != "draft" || got.Live != nil || got.Changed {
		t.Errorf("restored = title %q status %s live %v changed %v", got.Title, got.Status, got.Live, got.Changed)
	}
}

// A restore with addresses or languages taken meanwhile is refused whole, with the proposals; with new addresses
// it goes.
func TestRestoreConflicts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")
	trashID, _, err := e.coll().DeleteDocument(ctx, e.site.ID, en.ID, e.get(t, en.ID).Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	// Another document takes both addresses.
	e.translate(t, e.create(t, "about"), "uk", "copy")

	_, err = e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9)
	var ce *module.RestoreConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want RestoreConflictError", err)
	}
	want := []module.TakenSlug{{EntryID: en.ID, Locale: "en", Slug: "about", Proposed: "about-2"},
		{EntryID: uk.ID, Locale: "uk", Slug: "about", Proposed: "about-2"}}
	if !slices.Equal(ce.Taken, want) || len(ce.LocalesTaken) != 0 {
		t.Errorf("conflict = %+v, want taken %+v", ce, want)
	}
	if _, err := e.coll().Get(ctx, e.site.ID, en.ID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Error("a refused restore brought en back")
	}
	if len(e.trashList(t)) != 1 {
		t.Error("a refused restore left the trash")
	}

	back, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, map[string]string{en.ID: "about-2", uk.ID: "pro-nas"}, 9)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 2 || e.get(t, en.ID).Slug != "about-2" || e.get(t, uk.ID).Slug != "pro-nas" {
		t.Errorf("restored with new addresses = %+v", back)
	}

	// A language translated again meanwhile: the whole row stays in the trash.
	e.addLocale(t, "de")
	team := e.create(t, "team")
	de := e.translate(t, team, "de", "copy")
	ukTeam := e.translate(t, team, "uk", "copy")
	deTrash := e.trash(t, de) // de alone, so the document keeps a source for uk below
	rowID, _, err := e.coll().DeleteDocument(ctx, e.site.ID, team.ID, e.get(t, team.ID).Version, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.coll().RestoreTrash(ctx, e.site.ID, deTrash, nil, 9); err != nil {
		t.Fatal(err)
	}
	e.translate(t, e.get(t, de.ID), "uk", "empty") // a newer uk
	_, err = e.coll().RestoreTrash(ctx, e.site.ID, rowID, nil, 9)
	if !errors.As(err, &ce) || !slices.Equal(ce.LocalesTaken, []string{"uk"}) {
		t.Fatalf("err = %v, want languages taken [uk]", err)
	}
	for _, id := range []string{team.ID, ukTeam.ID} {
		if _, err := e.coll().Get(ctx, e.site.ID, id); !errors.Is(err, module.ErrEntryNotFound) {
			t.Errorf("%s restored in part: %v", id, err)
		}
	}
}

// Trashing the source language frees its translations; a restore of the source does not tie them again.
func TestTrashSourceLanguage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.addLocale(t, "uk")
	en := e.publish(t, e.create(t, "about"), 7, "")
	uk := e.translate(t, en, "uk", "copy")
	trashID := e.trash(t, en)
	if got := e.get(t, uk.ID); got.SourceLocale != "" || got.SourceVersion != 0 || got.Outdated {
		t.Errorf("uk after its source went = source %q v%d outdated %v", got.SourceLocale, got.SourceVersion, got.Outdated)
	}
	if _, err := e.coll().RestoreTrash(ctx, e.site.ID, trashID, nil, 9); err != nil {
		t.Fatal(err)
	}
	if got := e.get(t, uk.ID); got.SourceLocale != "" {
		t.Errorf("uk after the restore = source %q, want none", got.SourceLocale)
	}
}

// PurgeTrash erases a row with its history; PurgeTrashBefore erases older rows of every site.
func TestPurge(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.rename(t, e.publish(t, e.create(t, "a"), 7, ""), "b")
	trashID := e.trash(t, en)
	gone, err := e.coll().PurgeTrash(ctx, e.site.ID, trashID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gone) != 1 || gone[0].ID != en.ID || gone[0].Slug != "b" {
		t.Errorf("purged = %+v", gone)
	}
	for _, q := range []string{`SELECT count(*) FROM content_entries WHERE id = ?`,
		`SELECT count(*) FROM content_revisions WHERE entry_id = ?`, `SELECT count(*) FROM content_slugs WHERE entry_id = ?`} {
		if n := e.count(t, q, en.ID); n != 0 {
			t.Errorf("%s = %d after the purge", q, n)
		}
	}
	if _, err := e.coll().PurgeTrash(ctx, e.site.ID, trashID); !errors.Is(err, module.ErrEntryNotFound) {
		t.Errorf("second purge err = %v, want ErrEntryNotFound", err)
	}

	// Older than the cutoff on two sites go; a newer one stays.
	s2, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "U", Host: "u.localhost", DefaultLocale: "en", Theme: "t"})
	if err != nil {
		t.Fatal(err)
	}
	old1, fresh := e.create(t, "old"), e.create(t, "fresh")
	in := e.save("old", "[]")
	in.SiteID = s2.ID
	old2, err := e.coll().Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	e.c.now = func() time.Time { return now.Add(-40 * 24 * time.Hour) }
	e.trash(t, old1)
	if _, err := e.coll().Delete(ctx, s2.ID, old2.ID, old2.Version, 8); err != nil {
		t.Fatal(err)
	}
	e.c.now = func() time.Time { return now }
	e.trash(t, fresh)

	gone, err = e.coll().PurgeTrashBefore(ctx, now.Add(-module.TrashDays*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, g := range gone {
		ids = append(ids, g.ID)
	}
	slices.Sort(ids)
	want := []string{old1.ID, old2.ID}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Errorf("purged = %v, want %v", ids, want)
	}
	if docs := e.trashList(t); len(docs) != 1 || docs[0].Entries[0].ID != fresh.ID {
		t.Errorf("trash left = %+v, want fresh only", docs)
	}
}
