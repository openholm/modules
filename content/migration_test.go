package content

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"regexp"
	"testing"
	"testing/fstest"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
	"openholm.com/core/db/dbtest"
	"openholm.com/core/migrate"
	"openholm.com/modules/content/migrations"
)

var hex10 = regexp.MustCompile(`^[0-9a-f]{10}$`)

// m3DB returns a database migrated to the M3 shape (migrations 1 and 2) with seed rows:
// "about" published with three blocks, "wip" a draft with two, "empty" published without blocks.
func m3DB(t *testing.T) *bun.DB {
	t.Helper()
	ctx := context.Background()
	b, err := db.Open(ctx, db.Options{Path: filepath.Join(t.TempDir(), "openholm.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	m3 := fstest.MapFS{}
	for _, name := range []string{"00001_entries.sql", "00002_authors.sql"} {
		raw, err := fs.ReadFile(migrations.FS, "sqlite/"+name)
		if err != nil {
			t.Fatal(err)
		}
		m3["sqlite/"+name] = &fstest.MapFile{Data: raw}
	}
	if err := migrate.Up(ctx, b, []migrate.Set{{Owner: "content", FS: m3}}); err != nil {
		t.Fatal(err)
	}
	// The sites table is not part of this test: single connection, so the pragma sticks.
	if _, err := b.DB.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	para := `{"type":"paragraph","data":{"spans":[{"text":"one"}]}}`
	hero := `{"type":"hero","anchor":"top","data":{"title":"Big"}}`
	other := `{"type":"gone","id":"keepme01","data":{"x":1}}`
	rows := []struct{ id, slug, status, blocks, published string }{
		{"e1", "about", "published", "[" + para + "," + hero + "," + other + "]", "2026-11-01T10:00:00.000000000Z"},
		{"e2", "wip", "draft", "[" + hero + "," + para + "]", ""},
		{"e3", "empty", "published", "[]", "2026-11-02T10:00:00Z"},
	}
	for _, r := range rows {
		var pub any
		if r.published != "" {
			pub = r.published
		}
		_, err := b.DB.Exec(`INSERT INTO content_entries
			(id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, published_at, created_by, updated_by)
			VALUES (?, 1, 'test.doc', 'en', ?, ?, '{"title":"T"}', ?, '2026-10-30T09:00:00.000000000Z',
			        '2026-11-03T09:00:00.000000000Z', ?, 3, 5)`,
			r.id, r.slug, r.status, r.blocks, pub)
		if err != nil {
			t.Fatal(err)
		}
	}
	return b
}

func migrateAll(t *testing.T, d *bun.DB) {
	t.Helper()
	if err := migrate.Up(context.Background(), d, []migrate.Set{{Owner: "content", FS: migrations.FS}}); err != nil {
		t.Fatal(err)
	}
}

func blockList(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("blocks %q: %v", raw, err)
	}
	return out
}

func TestMigrationCopiesLive(t *testing.T) {
	dbtest.SQLiteOnly(t) // the data steps of SQLite migration 00003
	d := m3DB(t)
	migrateAll(t, d)

	type row struct {
		docID, slug, status, fields, blocks       string
		pSlug, pFields, pBlocks, pAt, lastAt, pBy sql.NullString
		pVersion, pByNum, changed, token          sql.NullInt64
	}
	get := func(id string) row {
		var r row
		err := d.QueryRow(`SELECT doc_id, slug, status, fields, blocks, published_slug, published_fields,
			published_blocks, published_at, last_published_at, published_by, published_version, draft_changed, updated_by_token
			FROM content_entries WHERE id = ?`, id).Scan(&r.docID, &r.slug, &r.status, &r.fields, &r.blocks,
			&r.pSlug, &r.pFields, &r.pBlocks, &r.pAt, &r.lastAt, &r.pBy, &r.pVersion, &r.changed, &r.token)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	about := get("e1")
	if about.docID != "e1" {
		t.Errorf("doc_id = %q, want the id", about.docID)
	}
	if about.pSlug.String != "about" || about.pFields.String != about.fields || about.pBlocks.String != about.blocks {
		t.Errorf("live copy = %+v, want the draft columns", about)
	}
	if about.pVersion.Int64 != 1 || about.changed.Int64 != 0 || about.token.Valid {
		t.Errorf("version %v changed %v token %v", about.pVersion, about.changed, about.token)
	}
	if about.lastAt.String != "2026-11-01T10:00:00.000000000Z" || about.pAt.String != about.lastAt.String || about.pBy.String != "5" {
		t.Errorf("last_published_at %q published_at %q published_by %q", about.lastAt.String, about.pAt.String, about.pBy.String)
	}

	wip := get("e2")
	if wip.docID != "e2" || wip.pSlug.Valid || wip.pFields.Valid || wip.pBlocks.Valid || wip.pVersion.Valid || wip.lastAt.Valid || wip.changed.Int64 != 0 {
		t.Errorf("draft row got a live copy: %+v", wip)
	}
	if empty := get("e3"); empty.pBlocks.String != "[]" || empty.pVersion.Int64 != 1 {
		t.Errorf("empty = %+v", empty)
	}

	// One version revision per published row, none for drafts.
	type revision struct {
		entry, kind, slug, fields, blocks, created string
		site, n                                    int64
		by, token, restored, note                  sql.NullString
	}
	rows, err := d.Query(`SELECT entry_id, site_id, kind, n, slug, fields, blocks, created_at, created_by, created_by_token, note, restored_from
		FROM content_revisions ORDER BY entry_id`)
	if err != nil {
		t.Fatal(err)
	}
	var revs []revision
	for rows.Next() { // read fully first: the database has a single connection
		var r revision
		if err := rows.Scan(&r.entry, &r.site, &r.kind, &r.n, &r.slug, &r.fields, &r.blocks, &r.created, &r.by, &r.token, &r.note, &r.restored); err != nil {
			t.Fatal(err)
		}
		revs = append(revs, r)
	}
	rows.Close()
	if len(revs) != 2 || revs[0].entry != "e1" || revs[1].entry != "e3" {
		t.Fatalf("revisions = %+v, want e1 and e3", revs)
	}
	for _, r := range revs {
		src := get(r.entry)
		if r.kind != "version" || r.n != 1 || r.site != 1 || r.slug != src.slug || r.fields != src.fields || r.blocks != src.blocks {
			t.Errorf("revision of %s = kind %s n %d slug %s", r.entry, r.kind, r.n, r.slug)
		}
		if r.created != src.lastAt.String || r.by.String != "5" || r.token.Valid || r.note.Valid || r.restored.Valid {
			t.Errorf("revision of %s: created %q by %q token %v note %v restored %v", r.entry, r.created, r.by.String, r.token, r.note, r.restored)
		}
	}

	// The live slug is unique per (site, type, locale); the draft slug unique constraint stays.
	_, err = d.Exec(`INSERT INTO content_entries (id, doc_id, site_id, type, locale, slug, status, fields, blocks, created_at, updated_at, published_slug)
		VALUES ('x', 'x', 1, 'test.doc', 'en', 'other', 'draft', '{}', '[]', 'a', 'a', 'about')`)
	if err == nil {
		t.Error("two live copies with the same slug accepted")
	}
	// Slug history table exists and is empty.
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM content_slugs`).Scan(&n); err != nil || n != 0 {
		t.Errorf("content_slugs count = %d, err %v", n, err)
	}
}

func TestMigrationBlockIDs(t *testing.T) {
	dbtest.SQLiteOnly(t) // the data steps of SQLite migration 00003
	d := m3DB(t)
	migrateAll(t, d)

	wantTypes := map[string][]string{"e1": {"paragraph", "hero", "gone"}, "e2": {"hero", "paragraph"}, "e3": {}}
	for id, types := range wantTypes {
		var draft string
		if err := d.QueryRow(`SELECT blocks FROM content_entries WHERE id = ?`, id).Scan(&draft); err != nil {
			t.Fatal(err)
		}
		bs := blockList(t, draft)
		if len(bs) != len(types) {
			t.Fatalf("%s: %d blocks, want %d: %s", id, len(bs), len(types), draft)
		}
		seen := map[string]bool{}
		for i, b := range bs {
			if b["type"] != types[i] {
				t.Errorf("%s block %d type = %v, want %s (order changed)", id, i, b["type"], types[i])
			}
			bid, _ := b["id"].(string)
			if !hex10.MatchString(bid) && bid != "keepme01" {
				t.Errorf("%s block %d id = %q, want 10 hex chars", id, i, bid)
			}
			if seen[bid] {
				t.Errorf("%s: duplicate id %q", id, bid)
			}
			seen[bid] = true
			if b["data"] == nil {
				t.Errorf("%s block %d lost its data", id, i)
			}
		}
	}
	// An existing id is kept, anchors survive, and the live copy and revision carry the same ids.
	var draft, live, rev string
	if err := d.QueryRow(`SELECT blocks, published_blocks FROM content_entries WHERE id = 'e1'`).Scan(&draft, &live); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT blocks FROM content_revisions WHERE entry_id = 'e1'`).Scan(&rev); err != nil {
		t.Fatal(err)
	}
	if draft != live || draft != rev {
		t.Errorf("draft, live and revision blocks differ:\n%s\n%s\n%s", draft, live, rev)
	}
	bs := blockList(t, draft)
	if bs[2]["id"] != "keepme01" || bs[1]["anchor"] != "top" {
		t.Errorf("kept id / anchor lost: %v", bs)
	}
}
