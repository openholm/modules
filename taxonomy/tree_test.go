package taxonomy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"openholm.com/core/app"
	"openholm.com/core/config"
	"openholm.com/core/module"
	"openholm.com/core/themekit"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
	"openholm.com/modules/seo"
	"openholm.com/modules/taxonomy"
)

func TestFieldSchema(t *testing.T) {
	var f struct {
		Type     string `json:"type"`
		Title    string `json:"title"`
		Widget   string `json:"x-openholm-widget"`
		MaxItems *int   `json:"maxItems"`
		Unique   bool   `json:"uniqueItems"`
		Terms    struct {
			Vocabulary string `json:"vocabulary"`
			Max        int    `json:"max"`
			Create     bool   `json:"create"`
		} `json:"x-openholm-terms"`
		Items struct {
			Type string `json:"type"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(taxonomy.Field(taxonomy.FieldOpts{Vocabulary: labels, Max: 3, Create: true, Title: "Labels"})), &f); err != nil {
		t.Fatal(err)
	}
	if f.Type != "array" || f.Title != "Labels" || f.Widget != "terms" || f.MaxItems == nil || *f.MaxItems != 3 || !f.Unique || f.Items.Type != "string" {
		t.Errorf("field = %+v", f)
	}
	if f.Terms.Vocabulary != labels || f.Terms.Max != 3 || !f.Terms.Create {
		t.Errorf("x-openholm-terms = %+v", f.Terms)
	}

	var unlimited map[string]any
	if err := json.Unmarshal([]byte(taxonomy.Field(taxonomy.FieldOpts{Vocabulary: topics})), &unlimited); err != nil {
		t.Fatal(err)
	}
	if _, ok := unlimited["maxItems"]; ok {
		t.Errorf("Max 0 set maxItems: %v", unlimited)
	}
}

func TestDefineVocabularyRegistersCollection(t *testing.T) {
	e := newEnv(t)
	type manifest struct {
		Sections []struct {
			ID     string                       `json:"id"`
			Groups []struct{ ID, Label string } `json:"groups"`
			Items  []struct {
				ID    string `json:"id"`
				Route string `json:"route"`
				Group string `json:"group"`
				Icon  string `json:"icon"`
			} `json:"items"`
		} `json:"sections"`
		Collections map[string]struct {
			Kind   string `json:"kind"`
			Fields struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"fields"`
		} `json:"collections"`
	}
	m := decode[manifest](t, e.api("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), 200)
	routes := map[string]string{}
	groups := map[string]string{}
	icons := map[string]string{}
	for _, s := range m.Sections {
		if s.ID == "content" && fmt.Sprint(s.Groups) != "[{test Test}]" {
			t.Errorf("content groups = %v, want [{test Test}]", s.Groups)
		}
		for _, it := range s.Items {
			routes[it.ID], groups[it.ID], icons[it.ID] = it.Route, it.Group, it.Icon
		}
	}
	if icons["taxonomy."+labels] != "tag" || icons["taxonomy."+topics] != "" {
		t.Errorf("icons = %v, want labels tag, topics none", icons)
	}
	for _, typ := range []string{"taxonomy." + topics, "taxonomy." + labels} {
		if routes[typ] != "/t/"+typ || groups[typ] != "test" {
			t.Errorf("menu item %s: route %q group %q", typ, routes[typ], groups[typ])
		}
		c, ok := m.Collections[typ]
		if !ok || c.Kind != "taxonomy" {
			t.Errorf("collection %s = %+v (present %v)", typ, c, ok)
		}
		if _, ok := c.Fields.Properties["title"]; !ok {
			t.Errorf("%s has no title field", typ)
		}
		if _, ok := c.Fields.Properties["description"]; !ok {
			t.Errorf("%s has no description field", typ)
		}
	}
	// Only a vocabulary with term pages has SEO fields.
	if _, ok := m.Collections["taxonomy."+topics].Fields.Properties["seo"]; !ok {
		t.Error("topics have no seo field")
	}
	if _, ok := m.Collections["taxonomy."+labels].Fields.Properties["seo"]; ok {
		t.Error("labels have a seo field")
	}

	for name, v := range map[string]taxonomy.Vocabulary{
		"duplicate":            {Name: topics, Label: "Again", Perms: termPerms},
		"bad name":             {Name: "Topics", Label: "Topics", Perms: termPerms},
		"no module prefix":     {Name: "topics", Label: "Topics", Perms: termPerms},
		"publish not .publish": {Name: "test_other", Label: "Other", Perms: module.CollectionPerms{Publish: "test.terms.go"}},
	} {
		if err := e.tax.DefineVocabulary(v); err == nil {
			t.Errorf("%s: DefineVocabulary(%+v) = nil, want an error", name, v)
		}
	}
	// A Mode needs a Path of the form <base>/<slug> (checked before the start check).
	for name, v := range map[string]taxonomy.Vocabulary{
		"mode without path": {Name: "test_other", Label: "Other", Perms: termPerms, Mode: nestedMode},
		"mode, path not <base>/<slug>": {Name: "test_other", Label: "Other", Perms: termPerms, Mode: nestedMode,
			Path: func(slug string) string { return "/c/" + slug + "/" }},
	} {
		if err := e.tax.DefineVocabulary(v); err == nil || !strings.Contains(err.Error(), "Mode") {
			t.Errorf("%s: DefineVocabulary = %v, want an error about the Mode", name, err)
		}
	}
}

func TestMoveRefusesCycle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	c := e.term(t, topics, "c", "C")
	e.move(t, topics, b.DocID, a.DocID, 0)
	e.move(t, topics, c.DocID, b.DocID, 0)
	if got := e.ancestors(t, topics, c.DocID); !slices.Equal(got, []string{a.DocID, b.DocID}) {
		t.Fatalf("ancestors of C = %v", got)
	}
	if got, err := e.tax.Descendants(ctx, e.site.ID, topics, a.DocID); err != nil || !slices.Equal(got, []string{b.DocID, c.DocID}) {
		t.Fatalf("descendants of A = %v, %v", got, err)
	}

	for _, parent := range []string{c.DocID, b.DocID, a.DocID} {
		if err := e.tax.Move(ctx, e.site.ID, topics, a.DocID, parent, 0); !errors.Is(err, taxonomy.ErrCycle) {
			t.Errorf("Move(A under %s) = %v, want ErrCycle", parent, err)
		}
	}
	if got := e.ancestors(t, topics, c.DocID); !slices.Equal(got, []string{a.DocID, b.DocID}) {
		t.Errorf("tree changed by a refused move: ancestors of C = %v", got)
	}
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{a.DocID}) {
		t.Errorf("top level after a refused move = %v", got)
	}

	e.move(t, topics, c.DocID, "", 0)
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{c.DocID, a.DocID}) {
		t.Errorf("top level = %v, want C, A", got)
	}
	if got := e.ancestors(t, topics, c.DocID); len(got) != 0 {
		t.Errorf("ancestors of C at the top = %v", got)
	}

	// A flat vocabulary has no parents; unknown terms and vocabularies are not found.
	x := e.term(t, labels, "x", "X")
	y := e.term(t, labels, "y", "Y")
	if err := e.tax.Move(ctx, e.site.ID, labels, x.DocID, y.DocID, 0); !errors.Is(err, taxonomy.ErrFlat) {
		t.Errorf("Move in a flat vocabulary = %v, want ErrFlat", err)
	}
	if err := e.tax.Move(ctx, e.site.ID, topics, "nope", "", 0); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("Move(unknown term) = %v, want ErrNotFound", err)
	}
	if err := e.tax.Move(ctx, e.site.ID, topics, a.DocID, x.DocID, 0); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("Move(under a term of another vocabulary) = %v, want ErrNotFound", err)
	}
	if _, err := e.tax.Children(ctx, e.site.ID, "test_none", ""); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("Children(unknown vocabulary) = %v, want ErrNotFound", err)
	}
}

func TestUnpositionedSortByTitle(t *testing.T) {
	e := newEnv(t)
	cherry := e.term(t, topics, "cherry", "Cherry")
	apple := e.term(t, topics, "apple", "apple")
	banana := e.term(t, topics, "banana", "Banana")
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{apple.DocID, banana.DocID, cherry.DocID}) {
		t.Fatalf("unpositioned = %v, want apple, Banana, Cherry", got)
	}

	e.move(t, topics, cherry.DocID, "", 0)
	nodes, err := e.tax.Children(context.Background(), e.site.ID, topics, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 3 || nodes[0].Doc != cherry.DocID || nodes[0].Pos == nil || *nodes[0].Pos != 0 || nodes[1].Pos != nil || nodes[2].Pos != nil {
		t.Fatalf("after moving Cherry first: %+v", nodes)
	}
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{cherry.DocID, apple.DocID, banana.DocID}) {
		t.Errorf("order = %v, want Cherry, apple, Banana", got)
	}

	// A new term has no place: after the positioned ones, by title.
	avocado := e.term(t, topics, "avocado", "Avocado")
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{cherry.DocID, apple.DocID, avocado.DocID, banana.DocID}) {
		t.Errorf("order = %v, want Cherry, apple, Avocado, Banana", got)
	}

	// Moving into the unpositioned part places the terms before it.
	e.move(t, topics, banana.DocID, "", 1)
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{cherry.DocID, banana.DocID, apple.DocID, avocado.DocID}) {
		t.Errorf("order = %v, want Cherry, Banana, apple, Avocado", got)
	}
	// A negative position takes the place away.
	e.move(t, topics, cherry.DocID, "", -1)
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{banana.DocID, apple.DocID, avocado.DocID, cherry.DocID}) {
		t.Errorf("order = %v, want Banana, apple, Avocado, Cherry", got)
	}
}

// Two copies of Openholm moving sibling terms at once keep the level's places apart: the row lock taxonomy.tree:<site>
// runs one Move after the other, so the second reads the places the first wrote.
func TestTaxonomyMoveConcurrent(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	other := copyOf(t, e)
	var docs []string
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		docs = append(docs, e.term(t, topics, name, strings.ToUpper(name)).DocID)
	}
	for round := range 12 {
		x, y := docs[round%len(docs)], docs[(round+3)%len(docs)]
		var wg sync.WaitGroup
		errs := make([]error, 2)
		gate := make(chan struct{})
		for i, c := range []struct {
			env env
			doc string
		}{{e, x}, {other, y}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				errs[i] = c.env.tax.Move(ctx, e.site.ID, topics, c.doc, "", round%2)
			}()
		}
		close(gate)
		wg.Wait()
		for _, err := range errs {
			if err != nil {
				t.Fatalf("round %d: move: %v", round, err)
			}
		}
		rows, err := e.db.QueryContext(ctx, `SELECT pos FROM taxonomy_tree WHERE site_id = ? AND vocabulary = ?
			AND parent_doc IS NULL AND pos IS NOT NULL ORDER BY pos`, e.site.ID, topics)
		if err != nil {
			t.Fatal(err)
		}
		var places []int
		for rows.Next() {
			var p int
			if err := rows.Scan(&p); err != nil {
				t.Fatal(err)
			}
			places = append(places, p)
		}
		rows.Close()
		for i, p := range places {
			if p != i {
				t.Fatalf("round %d: places %v, want 0..%d each once", round, places, len(places)-1)
			}
		}
		if got := e.children(t, topics, ""); len(got) != len(docs) {
			t.Fatalf("round %d: %d top-level terms, want %d", round, len(got), len(docs))
		}
	}
}

func TestTrashLiftsChildrenRestoreToTop(t *testing.T) {
	e := newEnv(t)
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	c := e.term(t, topics, "c", "C")
	e.move(t, topics, b.DocID, a.DocID, 0)
	e.move(t, topics, c.DocID, b.DocID, 0)

	// Trashing B lifts C to A; B keeps its own row.
	trashB := e.trash(t, topics, b, true)
	if got := e.ancestors(t, topics, c.DocID); !slices.Equal(got, []string{a.DocID}) {
		t.Errorf("ancestors of C after trashing B = %v, want A", got)
	}
	if p, ok := e.row(t, b.DocID); !ok || p != a.DocID {
		t.Errorf("row of trashed B: parent %q, present %v", p, ok)
	}
	if got := e.children(t, topics, a.DocID); !slices.Equal(got, []string{c.DocID}) {
		t.Errorf("children of A = %v, want C only (B is trashed)", got)
	}

	// Trashing A lifts C to the top; the trashed B is not lifted.
	trashA := e.trash(t, topics, a, true)
	if got := e.ancestors(t, topics, c.DocID); len(got) != 0 {
		t.Errorf("ancestors of C after trashing A = %v", got)
	}
	if p, _ := e.row(t, b.DocID); p != a.DocID {
		t.Errorf("trashed B was lifted to %q", p)
	}

	// B comes back at the top: its old parent is in the trash. C stays where it was lifted.
	e.trashOp(t, "restore", topics, trashB)
	if p, ok := e.row(t, b.DocID); !ok || p != "" {
		t.Errorf("restored B: parent %q, present %v", p, ok)
	}
	if got := e.children(t, topics, ""); !slices.Equal(got, []string{b.DocID, c.DocID}) {
		t.Errorf("top level = %v, want B, C", got)
	}

	// Erasing A removes its row.
	e.trashOp(t, "purge", topics, trashA)
	if _, ok := e.row(t, a.DocID); ok {
		t.Error("purged A still has a tree row")
	}

	// A term restored while its parent is alive goes back under it.
	x := e.term(t, topics, "x", "X")
	y := e.term(t, topics, "y", "Y")
	e.move(t, topics, y.DocID, x.DocID, 0)
	e.trashOp(t, "restore", topics, e.trash(t, topics, y, true))
	if got := e.ancestors(t, topics, y.DocID); !slices.Equal(got, []string{x.DocID}) {
		t.Errorf("ancestors of restored Y = %v, want X", got)
	}

	// Deleting one language of a term leaves the tree alone.
	z := e.term(t, topics, "z", "Z")
	e.move(t, topics, z.DocID, x.DocID, 1)
	zUK := e.translate(t, topics, z, "uk", "z-uk", "Зет")
	zz := e.term(t, topics, "zz", "ZZ")
	e.move(t, topics, zz.DocID, z.DocID, 0)
	e.trash(t, topics, zUK, false)
	if got := e.ancestors(t, topics, zz.DocID); !slices.Equal(got, []string{x.DocID, z.DocID}) {
		t.Errorf("ancestors of ZZ after deleting Z's uk = %v, want X, Z", got)
	}
}

func TestLiftSkipsTrashedAncestors(t *testing.T) {
	e := newEnv(t)
	r := e.term(t, topics, "r", "R")
	a := e.term(t, topics, "a", "A")
	b := e.term(t, topics, "b", "B")
	c := e.term(t, topics, "c", "C")
	e.move(t, topics, a.DocID, r.DocID, 0)
	e.move(t, topics, b.DocID, a.DocID, 0)
	e.move(t, topics, c.DocID, b.DocID, 0)

	// A and B go to the trash together: A is already there (its event not seen yet, so B was not lifted) when B's
	// trash lifts C. C must not land under the trashed A, but under R, the nearest ancestor outside the trash.
	if _, err := e.db.ExecContext(context.Background(),
		`UPDATE content_entries SET trashed_at = CURRENT_TIMESTAMP WHERE site_id = ? AND doc_id = ?`, e.site.ID, a.DocID); err != nil {
		t.Fatal(err)
	}
	e.trash(t, topics, b, true)
	if p, _ := e.row(t, c.DocID); p != r.DocID {
		t.Errorf("C lifted under %q, want R %q", p, r.DocID)
	}
	if got := e.ancestors(t, topics, c.DocID); !slices.Equal(got, []string{r.DocID}) {
		t.Errorf("ancestors of C = %v, want R", got)
	}
}

func TestDefineVocabularyAfterStart(t *testing.T) {
	e := newEnv(t)
	late := taxonomy.Vocabulary{Name: "test_late", Label: "Late", Perms: termPerms}
	if err := e.tax.DefineVocabulary(late); err == nil {
		t.Error("DefineVocabulary after the start = nil, want an error")
	}
}

// attacher attaches a type whose terms field names vocab, before (define) or without defining it.
type attacher struct {
	tax    *taxonomy.Module
	vocab  string
	define bool
}

func (attacher) Info() module.Info {
	return module.Info{Name: "attacher", Version: "0.1.0", Requires: map[string]string{"taxonomy": ">=0.1.0"}}
}

func (a attacher) Register(module.Registrar) error {
	schema := `{"type": "object", "properties": {"tags": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: a.vocab}) + `}}`
	if err := a.tax.Attach("attacher.item", []byte(schema)); err != nil {
		return err
	}
	if !a.define {
		return nil
	}
	// Defined after the Attach that names it: the check waits for the start.
	return a.tax.DefineVocabulary(taxonomy.Vocabulary{Name: a.vocab, Label: "Tags", Perms: termPerms})
}

// start builds an app with content, seo, taxonomy and the module of use; it returns the error of the start.
func start(t *testing.T, use func(*taxonomy.Module) module.Module) error {
	t.Helper()
	b := blocks.New()
	c := content.New(b)
	tax := taxonomy.New(c)
	perms := permsModule{}
	cfg := config.Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminHost: "admin.localhost"}
	a, err := app.New(context.Background(), cfg, b, c, seo.New(c), tax, perms, use(tax),
		themekit.Dir(filepath.Join("testdata", "themes", "plain")))
	if err == nil {
		a.Close()
	}
	return err
}

// permsModule declares the term permissions the vocabularies of attacher name.
type permsModule struct{}

func (permsModule) Info() module.Info { return module.Info{Name: "perms", Version: "0.1.0"} }
func (permsModule) Register(r module.Registrar) error {
	for _, id := range []string{termPerms.Create, termPerms.Edit, termPerms.Publish, termPerms.Delete} {
		r.Permission(module.Permission{ID: id, Label: id, Group: "Test"})
	}
	return nil
}

func TestAttachUnknownVocabulary(t *testing.T) {
	err := start(t, func(tax *taxonomy.Module) module.Module { return attacher{tax: tax, vocab: "attacher_missing"} })
	if err == nil || !strings.Contains(err.Error(), "attacher_missing") {
		t.Errorf("start with a field of an undefined vocabulary = %v, want an error naming it", err)
	}
	if err := start(t, func(tax *taxonomy.Module) module.Module {
		return attacher{tax: tax, vocab: "attacher_tags", define: true}
	}); err != nil {
		t.Errorf("start with the vocabulary defined after the Attach = %v", err)
	}

	// After the start every vocabulary is known: Attach checks at once.
	e := newEnv(t)
	schema := `{"type": "object", "properties": {"x": ` + taxonomy.Field(taxonomy.FieldOpts{Vocabulary: "test_nope"}) + `}}`
	if err := e.tax.Attach("test.other", []byte(schema)); err == nil || !strings.Contains(err.Error(), "test_nope") {
		t.Errorf("Attach after the start with an undefined vocabulary = %v, want an error naming it", err)
	}
}

func nestedMode(context.Context, int64) taxonomy.PathMode { return taxonomy.Nested }
