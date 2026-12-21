package taxonomy_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"openholm.com/modules/content"
	"openholm.com/modules/taxonomy"
)

func TestResolvePathRedirects(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tutorials := e.term(t, topics, "tutorials", "Tutorials")
	goTerm := e.term(t, topics, "go", "Go")
	generics := e.term(t, topics, "generics", "Generics")
	e.move(t, topics, goTerm.DocID, tutorials.DocID, 0)
	e.move(t, topics, generics.DocID, goTerm.DocID, 0)

	resolve := func(rest string, mode taxonomy.PathMode, wantDoc, wantCanonical string) {
		t.Helper()
		doc, canonical, err := e.tax.ResolvePath(ctx, e.site.ID, topics, "en", rest, mode)
		if err != nil || doc != wantDoc || canonical != wantCanonical {
			t.Errorf("ResolvePath(%q, %s) = %q, %q, %v; want %q, %q", rest, mode, doc, canonical, err, wantDoc, wantCanonical)
		}
	}
	resolve("tutorials/go/generics", taxonomy.Nested, generics.DocID, "/tutorials/go/generics")
	resolve("/tutorials/go/", taxonomy.Nested, goTerm.DocID, "/tutorials/go")

	// The branch moved: the old address gives the current one.
	e.move(t, topics, goTerm.DocID, "", 0)
	resolve("tutorials/go/generics", taxonomy.Nested, generics.DocID, "/go/generics")

	// The parent's slug changed: the path is computed from the current slugs.
	goTerm = e.publish(t, topics, e.update(t, topics, goTerm, "golang", "Go"))
	resolve("tutorials/go/generics", taxonomy.Nested, generics.DocID, "/golang/generics")
	// The term's own old slug resolves through content's slug history.
	resolve("go", taxonomy.Nested, goTerm.DocID, "/golang")
	resolve("go", taxonomy.Flat, goTerm.DocID, "/golang")

	// Flat addresses: only the last segment counts.
	resolve("tutorials/go/generics", taxonomy.Flat, generics.DocID, "/generics")
	resolve("generics", taxonomy.Flat, generics.DocID, "/generics")

	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, generics.DocID, "en", taxonomy.Nested); !ok || p != "/golang/generics" {
		t.Errorf("TermPath nested = %q, %v", p, ok)
	}
	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, generics.DocID, "en", taxonomy.Flat); !ok || p != "/generics" {
		t.Errorf("TermPath flat = %q, %v", p, ok)
	}

	// A draft term has no address.
	hidden := e.draft(t, topics, "hidden", "Hidden")
	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, hidden.DocID, "en", taxonomy.Flat); ok {
		t.Errorf("TermPath of a draft = %q", p)
	}

	for _, rest := range []string{"tutorials/nope", "hidden", "", "/", "Bad Slug", "go//generics"} {
		if doc, _, err := e.tax.ResolvePath(ctx, e.site.ID, topics, "en", rest, taxonomy.Nested); !errors.Is(err, taxonomy.ErrNotFound) {
			t.Errorf("ResolvePath(%q) = %q, %v; want ErrNotFound", rest, doc, err)
		}
	}
	if _, _, err := e.tax.ResolvePath(ctx, e.site.ID, topics, "uk", "generics", taxonomy.Flat); !errors.Is(err, taxonomy.ErrNotFound) {
		t.Errorf("ResolvePath in a language without the term = %v, want ErrNotFound", err)
	}
}

func TestTermPathUntranslatedAncestor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tutorials := e.term(t, topics, "tutorials", "Tutorials")
	goTerm := e.term(t, topics, "go", "Go")
	generics := e.term(t, topics, "generics", "Generics")
	e.move(t, topics, goTerm.DocID, tutorials.DocID, 0)
	e.move(t, topics, generics.DocID, goTerm.DocID, 0)
	e.translate(t, topics, goTerm, "uk", "mova-go", "Мова Go")
	e.translate(t, topics, generics, "uk", "uzahalnennia", "Узагальнення")

	// Tutorials has no uk row: its segment is the default-language slug.
	p, ok := e.tax.TermPath(ctx, e.site.ID, topics, generics.DocID, "uk", taxonomy.Nested)
	if !ok || p != "/tutorials/mova-go/uzahalnennia" {
		t.Errorf("uk TermPath = %q, %v", p, ok)
	}
	doc, canonical, err := e.tax.ResolvePath(ctx, e.site.ID, topics, "uk", "tutorials/mova-go/uzahalnennia", taxonomy.Nested)
	if err != nil || doc != generics.DocID || canonical != p {
		t.Errorf("uk ResolvePath = %q, %q, %v", doc, canonical, err)
	}
	// The untranslated term itself has no uk address.
	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, tutorials.DocID, "uk", taxonomy.Nested); ok {
		t.Errorf("uk TermPath of an untranslated term = %q", p)
	}
}

func TestTermPathSkipsUnpublishedAncestor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tutorials := e.draft(t, topics, "tutorials", "Tutorials") // never published: no live row in any language
	goTerm := e.term(t, topics, "go", "Go")
	generics := e.term(t, topics, "generics", "Generics")
	e.move(t, topics, goTerm.DocID, tutorials.DocID, 0)
	e.move(t, topics, generics.DocID, goTerm.DocID, 0)
	e.translate(t, topics, goTerm, "uk", "mova-go", "Мова Go")
	e.translate(t, topics, generics, "uk", "uzahalnennia", "Узагальнення")

	// The draft's slug never reaches a public address: the path goes without it.
	for locale, want := range map[string]string{"en": "/go/generics", "uk": "/mova-go/uzahalnennia"} {
		if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, generics.DocID, locale, taxonomy.Nested); !ok || p != want {
			t.Errorf("%s TermPath = %q, %v; want %q", locale, p, ok, want)
		}
	}
	for _, rest := range []string{"go/generics", "tutorials/go/generics"} {
		doc, canonical, err := e.tax.ResolvePath(ctx, e.site.ID, topics, "en", rest, taxonomy.Nested)
		if err != nil || doc != generics.DocID || canonical != "/go/generics" {
			t.Errorf("ResolvePath(%q) = %q, %q, %v; want generics at /go/generics", rest, doc, canonical, err)
		}
	}

	// Once published, the ancestor is part of the address again.
	e.publish(t, topics, tutorials)
	if p, ok := e.tax.TermPath(ctx, e.site.ID, topics, generics.DocID, "en", taxonomy.Nested); !ok || p != "/tutorials/go/generics" {
		t.Errorf("TermPath after publishing the ancestor = %q, %v", p, ok)
	}
}

func TestPathsTagTheRenderCache(t *testing.T) {
	e := newEnv(t)
	tutorials := e.term(t, topics, "tutorials", "Tutorials")
	goTerm := e.term(t, topics, "go", "Go")
	e.move(t, topics, goTerm.DocID, tutorials.DocID, 0)
	label := e.term(t, labels, "l", "L")
	n0 := e.liveNote(t, "n0", map[string]any{"title": "N0", "topics": []string{goTerm.DocID}, "labels": []string{label.DocID}})
	e.liveNote(t, "n1", map[string]any{"title": "N1", "topics": []string{goTerm.DocID}})

	// Each page is cached with its tags: a drop of another tag keeps it, a drop of one of its tags renders it again.
	check := func(path string, tags ...string) {
		t.Helper()
		first := e.page(t, path)
		e.dropTag("doc:unrelated")
		if got := e.page(t, path); got != first {
			t.Errorf("%s: dropped by an unrelated tag (it has none): %q, then %q", path, first, got)
		}
		for _, tag := range tags {
			before := e.page(t, path)
			e.dropTag(tag)
			if got := e.page(t, path); got == before {
				t.Errorf("%s: kept after a drop of %s: %q", path, tag, got)
			}
		}
	}
	check("/probe/termpath/"+goTerm.DocID, "taxonomy:"+topics, "doc:"+goTerm.DocID)
	check("/probe/resolve/tutorials/go", "taxonomy:"+topics, "doc:"+goTerm.DocID)
	check("/probe/related/"+n0.ID, "taxonomy:"+topics, "taxonomy:"+labels)
}

// RF4: in nested mode a term's sitemap address is the base and its nested path, in every language; a term with no
// live entry in a language (linked to it or below it) is out of that language's sitemap.
func TestSitemapPathNestedAndEmpty(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.mode.Store(taxonomy.Nested)
	goTerm := e.term(t, topics, "go", "Go")
	generics := e.term(t, topics, "generics", "Generics")
	rust := e.term(t, topics, "rust", "Rust")
	e.move(t, topics, generics.DocID, goTerm.DocID, 0)
	genericsUK := e.translate(t, topics, generics, "uk", "heneryky", "Генерики")
	e.post(t, "draft", map[string]any{"title": "Draft", "cat": []string{rust.DocID}})
	e.postOp(t, "publish", e.post(t, "p", map[string]any{"title": "P", "cat": []string{generics.DocID}}))

	sitemapPath := func(x entry) (string, bool) {
		t.Helper()
		return e.c.SitemapPath(ctx, e.site.ID, "taxonomy."+topics, content.Entry{
			ID: x.ID, DocID: x.DocID, Locale: x.Locale, Slug: x.Slug, Type: "taxonomy." + topics,
		})
	}
	if p, ok := sitemapPath(generics); !ok || p != "/blog/category/go/generics" {
		t.Errorf("nested generics = %q, %v; want /blog/category/go/generics, true", p, ok)
	}
	// go has a live post below it: its page lists it.
	if p, ok := sitemapPath(goTerm); !ok || p != "/blog/category/go" {
		t.Errorf("nested go = %q, %v; want /blog/category/go, true", p, ok)
	}
	// rust has only a draft post; generics has no live post in uk.
	if p, ok := sitemapPath(rust); ok {
		t.Errorf("rust without live posts = %q, want ok false", p)
	}
	if p, ok := sitemapPath(genericsUK); ok {
		t.Errorf("generics in uk without uk posts = %q, want ok false", p)
	}

	body := e.page(t, "/sitemap.xml")
	if !strings.Contains(body, "/blog/category/go/generics</loc>") || !strings.Contains(body, "/blog/category/go</loc>") {
		t.Errorf("sitemap lacks the nested addresses:\n%s", body)
	}
	if strings.Contains(body, "/blog/category/rust") || strings.Contains(body, "heneryky") {
		t.Errorf("sitemap lists a term without live posts:\n%s", body)
	}

	// Flat mode: the term's own address.
	e.mode.Store(taxonomy.Flat)
	if p, ok := sitemapPath(generics); !ok || p != "/blog/category/generics" {
		t.Errorf("flat generics = %q, %v; want /blog/category/generics, true", p, ok)
	}
	if p, ok := sitemapPath(rust); ok {
		t.Errorf("flat rust without live posts = %q, want ok false", p)
	}
}

// TestAdminAddresses: the admin API gives a term its address by its draft slug: in Nested mode below its ancestors'
// public slugs (the default language's where the row's language has none), with the language prefix; the flat one in
// Flat mode. The manifest names the base of a new term and whether the vocabulary has a preview.
func TestAdminAddresses(t *testing.T) {
	e := newEnv(t)
	e.mode.Store(taxonomy.Nested)
	goTerm := e.term(t, topics, "go", "Go")
	generics := e.draft(t, topics, "generics", "Generics")
	e.move(t, topics, generics.DocID, goTerm.DocID, 0)
	genericsUK := e.translate(t, topics, generics, "uk", "heneryky", "Генерики")

	address := func(x entry) string {
		t.Helper()
		return decode[struct{ Address string }](t, e.api("GET", e.entries(topics)+"/"+x.ID, nil), 200).Address
	}
	list := func(locale string) map[string]string {
		t.Helper()
		rows := decode[[]struct{ ID, Address string }](t, e.api("GET", e.entries(topics)+"?locale="+locale, nil), 200)
		out := map[string]string{}
		for _, r := range rows {
			out[r.ID] = r.Address
		}
		return out
	}
	if got := address(generics); got != "/blog/category/go/generics" {
		t.Errorf("nested draft = %q, want /blog/category/go/generics", got)
	}
	if got := address(genericsUK); got != "/uk/blog/category/go/heneryky" {
		t.Errorf("nested uk = %q, want /uk/blog/category/go/heneryky", got)
	}
	if got := list("en"); got[generics.ID] != "/blog/category/go/generics" || got[goTerm.ID] != "/blog/category/go" {
		t.Errorf("nested list = %v", got)
	}
	e.mode.Store(taxonomy.Flat)
	if got := list("uk")[genericsUK.ID]; got != "/uk/blog/category/heneryky" {
		t.Errorf("flat uk = %q, want /uk/blog/category/heneryky", got)
	}
	// A vocabulary without term pages: no address.
	label := e.draft(t, labels, "red", "Red")
	if got := decode[struct{ Address string }](t, e.api("GET", e.entries(labels)+"/"+label.ID, nil), 200).Address; got != "" {
		t.Errorf("label address = %q, want none", got)
	}

	type coll struct {
		Preview     bool   `json:"preview"`
		HasBlocks   bool   `json:"hasBlocks"`
		AddressBase string `json:"addressBase"`
	}
	m := decode[struct{ Collections map[string]coll }](t, e.api("GET", fmt.Sprintf("/sites/%d/manifest", e.site.ID), nil), 200)
	if got := m.Collections["taxonomy."+topics]; got != (coll{Preview: true, AddressBase: "/blog/category/"}) {
		t.Errorf("topics in the manifest = %+v", got)
	}
	if got := m.Collections["taxonomy."+labels]; got != (coll{}) {
		t.Errorf("labels in the manifest = %+v", got)
	}
}
