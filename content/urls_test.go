package content

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/uptrace/bun"

	"openholm.com/core/site"
)

// liveLookups counts the queries that read a live entry's address.
type liveLookups struct{ n atomic.Int32 }

func (*liveLookups) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context { return ctx }
func (l *liveLookups) AfterQuery(_ context.Context, ev *bun.QueryEvent) {
	if strings.Contains(ev.Query, "published_slug IS NOT NULL") {
		l.n.Add(1)
	}
}

func (e env) urlOf(typ, doc, locale string) (string, bool) {
	return e.c.URLOf(context.Background(), e.site.ID, typ, doc, locale)
}

func TestURLOf(t *testing.T) {
	e := newEnv(t)
	en := e.publish(t, e.create(t, "about"), 7, "")
	if got, ok := e.urlOf("test.doc", en.DocID, "en"); !ok || got != "/about" {
		t.Errorf("URLOf = %q, %v; want /about", got, ok)
	}
	// A live rename moves the address; an unpublished edit does not.
	en = e.rename(t, en, "me")
	if got, _ := e.urlOf("test.doc", en.DocID, "en"); got != "/me" {
		t.Errorf("after rename URLOf = %q, want /me", got)
	}
	e.edit(t, en, 7, "draft-only", "Hello")
	if got, _ := e.urlOf("test.doc", en.DocID, "en"); got != "/me" {
		t.Errorf("with a draft rename URLOf = %q, want /me", got)
	}
	// The home page lives at the root.
	home := e.publish(t, e.create(t, "home"), 7, "")
	if got, ok := e.urlOf("test.doc", home.DocID, "en"); !ok || got != "/" {
		t.Errorf("home URLOf = %q, %v; want /", got, ok)
	}
	// Other locale, type, site or document: no target.
	if _, ok := e.urlOf("test.doc", en.DocID, "de"); ok {
		t.Error("URLOf found another locale")
	}
	if _, ok := e.urlOf("other.doc", en.DocID, "en"); ok {
		t.Error("URLOf found another type")
	}
	if _, ok := e.c.URLOf(context.Background(), e.site.ID+1, "test.doc", en.DocID, "en"); ok {
		t.Error("URLOf leaked into another site")
	}
	if _, ok := e.urlOf("test.doc", "nope", "en"); ok {
		t.Error("URLOf found a missing document")
	}
}

func TestURLOfUnpublishedHasNoTarget(t *testing.T) {
	e := newEnv(t)
	draft := e.create(t, "soon")
	if _, ok := e.urlOf("test.doc", draft.DocID, "en"); ok {
		t.Error("a never-published document has a target")
	}
	live := e.publish(t, e.create(t, "about"), 7, "")
	if _, err := e.c.Collection("test.doc").Unpublish(context.Background(), e.site.ID, live.ID, live.Version, 7); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.urlOf("test.doc", live.DocID, "en"); ok {
		t.Error("an unpublished document has a target")
	}
}

func TestPath(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct{ typ, slug, want string }{
		{"test.doc", "home", "/"},
		{"test.doc", "about", "/about"},
		{"nope.doc", "about", ""}, // no such type: no address
	} {
		if got := e.c.Path(c.typ, c.slug); got != c.want {
			t.Errorf("Path(%q, %q) = %q, want %q", c.typ, c.slug, got, c.want)
		}
	}
}

func TestURLOfOtherLanguage(t *testing.T) {
	e := newEnv(t)
	e.addLocale(t, "uk")
	for slug, want := range map[string]string{"pro-mene": "/uk/pro-mene", "home": "/uk/"} {
		en := e.publish(t, e.translate(t, e.create(t, slug), "uk", "copy"), 7, "")
		if got, ok := e.urlOf("test.doc", en.DocID, "uk"); !ok || got != want {
			t.Errorf("URLOf(uk %s) = %q, %v; want %q", slug, got, ok, want)
		}
	}
}

func TestLocaleGuardRefusesAPageAddress(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	draft := e.create(t, "uk") // a draft address counts too: publishing it would clash
	err := e.app.AddLocale(ctx, e.site.ID, "uk")
	if err == nil || !strings.Contains(err.Error(), `"Hello"`) || !strings.Contains(err.Error(), "/uk") || !errors.Is(err, site.ErrLocaleRefused) {
		t.Fatalf("err = %v, want a refusal naming the page and its address", err)
	}
	// Renamed in the draft but still live at /uk: still refused.
	live := e.publish(t, draft, 7, "")
	e.edit(t, live, 7, "ukraine", "Hello")
	if err := e.app.AddLocale(ctx, e.site.ID, "uk"); err == nil {
		t.Error("live address /uk not refused")
	}
	// Other languages' entries do not clash.
	if err := e.app.AddLocale(ctx, e.site.ID, "de"); err != nil {
		t.Fatal(err)
	}
	e.edit(t, e.translate(t, e.create(t, "x"), "de", "copy"), 7, "fr", "Hello")
	if err := e.app.AddLocale(ctx, e.site.ID, "fr"); err != nil {
		t.Errorf("a de entry at /de/fr refused fr: %v", err)
	}
}

// A former address redirects to its page (slug history); the language would take it over.
func TestLocaleGuardRefusesAnOldAddress(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.rename(t, e.publish(t, e.create(t, "uk"), 7, ""), "ukraine")
	err := e.app.AddLocale(ctx, e.site.ID, "uk")
	if err == nil || !strings.Contains(err.Error(), `"Hello"`) || !strings.Contains(err.Error(), "/uk") || !errors.Is(err, site.ErrLocaleRefused) {
		t.Fatalf("err = %v, want a refusal naming the page and the old address", err)
	}
}

func TestPageLinkLiveTitle(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.rename(t, e.publish(t, e.create(t, "about"), 7, ""), "me") // live: /me, "Hello"
	href, title, ok := e.c.PageLink(ctx, e.site.ID, "test.doc", en.DocID, "en")
	if !ok || href != "/me" || title != "Hello" {
		t.Errorf("PageLink = %q %q %v, want /me Hello", href, title, ok)
	}
	// A draft title is not the live one.
	e.edit(t, en, 7, "me", "Draft title")
	if _, title, _ := e.c.PageLink(ctx, e.site.ID, "test.doc", en.DocID, "en"); title != "Hello" {
		t.Errorf("with a draft title = %q, want the live Hello", title)
	}
	if _, _, ok := e.c.PageLink(ctx, e.site.ID, "test.doc", en.DocID, "uk"); ok {
		t.Error("PageLink found a language the page is not in")
	}
}

func TestURLOfMemo(t *testing.T) {
	e := newEnv(t)
	live := e.publish(t, e.create(t, "about"), 7, "")
	lookups := &liveLookups{}
	e.c.db.AddQueryHook(lookups)

	// Without a memo every call asks the database, as before.
	for range 5 {
		if got, ok := e.urlOf("test.doc", live.DocID, "en"); !ok || got != "/about" {
			t.Fatalf("URLOf = %q, %v", got, ok)
		}
	}
	if n := lookups.n.Load(); n != 5 {
		t.Fatalf("5 URLOf calls without a memo ran %d lookups, want 5", n)
	}

	// With one, five docref spans to one document cost one lookup; a miss is remembered too.
	lookups.n.Store(0)
	ctx := WithURLMemo(context.Background())
	for range 5 {
		if got, ok := e.c.URLOf(ctx, e.site.ID, "test.doc", live.DocID, "en"); !ok || got != "/about" {
			t.Fatalf("memoised URLOf = %q, %v", got, ok)
		}
		if _, ok := e.c.URLOf(ctx, e.site.ID, "test.doc", "nope", "en"); ok {
			t.Fatal("memoised URLOf found a missing document")
		}
	}
	if n := lookups.n.Load(); n != 2 {
		t.Errorf("10 memoised URLOf calls to 2 documents ran %d lookups, want 2", n)
	}
	// Another locale or site is another key.
	if _, ok := e.c.URLOf(ctx, e.site.ID, "test.doc", live.DocID, "de"); ok {
		t.Error("the memo answered for another locale")
	}
	if _, ok := e.c.URLOf(ctx, e.site.ID+1, "test.doc", live.DocID, "en"); ok {
		t.Error("the memo answered for another site")
	}
	// A new context, a new request: the memo is gone, so a rename shows.
	e.rename(t, live, "me")
	if got, _ := e.c.URLOf(WithURLMemo(context.Background()), e.site.ID, "test.doc", live.DocID, "en"); got != "/me" {
		t.Errorf("URLOf in a new request = %q, want /me", got)
	}
}
