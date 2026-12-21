package content

import (
	"context"
	"testing"

	"openholm.com/core/module"
)

func (e env) redirect(slug string) (string, bool) {
	return e.c.Redirect(context.Background(), e.site.ID, "test.doc", "en", slug)
}

// rename publishes en under a new address.
func (e env) rename(t *testing.T, en module.Entry, slug string) module.Entry {
	t.Helper()
	return e.publish(t, e.edit(t, en, 7, slug, "Hello"), 7, "")
}

func TestRedirectOldAddress(t *testing.T) {
	e := newEnv(t)
	en := e.rename(t, e.publish(t, e.create(t, "about"), 7, ""), "me")
	if got, ok := e.redirect("about"); !ok || got != "me" {
		t.Errorf("Redirect(about) = %q, %v; want me", got, ok)
	}
	if got, ok := e.redirect("me"); ok {
		t.Errorf("Redirect(me) = %q, a live address is not redirected", got)
	}
	if _, ok := e.redirect("nope"); ok {
		t.Error("Redirect(nope) found something")
	}
	// Another locale or site does not see the row.
	if _, ok := e.c.Redirect(context.Background(), e.site.ID, "test.doc", "de", "about"); ok {
		t.Error("redirect leaked into another locale")
	}
	if _, ok := e.c.Redirect(context.Background(), e.site.ID+1, "test.doc", "en", "about"); ok {
		t.Error("redirect leaked into another site")
	}
	_ = en
}

func TestRedirectChainCollapses(t *testing.T) {
	e := newEnv(t)
	en := e.publish(t, e.create(t, "a"), 7, "")
	en = e.rename(t, en, "b")
	e.rename(t, en, "c")
	for _, old := range []string{"a", "b"} {
		if got, ok := e.redirect(old); !ok || got != "c" {
			t.Errorf("Redirect(%s) = %q, %v; want c", old, got, ok)
		}
	}
}

func TestRedirectRenameBack(t *testing.T) {
	e := newEnv(t)
	en := e.publish(t, e.create(t, "a"), 7, "")
	en = e.rename(t, en, "b")
	en = e.rename(t, en, "a")
	if got, ok := e.redirect("a"); ok {
		t.Errorf("Redirect(a) = %q after renaming back; the live page wins", got)
	}
	if got, ok := e.redirect("b"); !ok || got != "a" {
		t.Errorf("Redirect(b) = %q, %v; want a", got, ok)
	}
	_ = en
}

func TestRedirectDroppedWhenAnotherPageTakesTheAddress(t *testing.T) {
	e := newEnv(t)
	en := e.rename(t, e.publish(t, e.create(t, "a"), 7, ""), "b")
	e.publish(t, e.create(t, "a"), 7, "")
	if got, ok := e.redirect("a"); ok {
		t.Errorf("Redirect(a) = %q; another live page owns it", got)
	}
	_ = en
}

// Unpublish keeps the slug history (Redirect needs a live entry anyway): republishing brings the old
// addresses back.
func TestRedirectGoneWithUnpublishBackWithRepublish(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	en := e.rename(t, e.publish(t, e.create(t, "a"), 7, ""), "b")
	down, err := e.coll().Unpublish(ctx, e.site.ID, en.ID, en.Version, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := e.redirect("a"); ok {
		t.Errorf("Redirect(a) = %q after unpublish", got)
	}
	up := e.publish(t, down, 7, "")
	if got, ok := e.redirect("a"); !ok || got != "b" {
		t.Errorf("Redirect(a) = %q, %v after republishing; want b", got, ok)
	}
	if _, err := e.coll().Unpublish(ctx, e.site.ID, up.ID, up.Version, 7); err != nil {
		t.Fatal(err)
	}
	if got, ok := e.redirect("a"); ok {
		t.Errorf("Redirect(a) = %q after the second unpublish", got)
	}
}
