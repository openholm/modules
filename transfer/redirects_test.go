package transfer_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/transfer"
)

func TestRedirectFromSource(t *testing.T) {
	for _, c := range []struct {
		source, want string
		ok           bool
	}{
		{"https://old.test/2019/05/%D1%8F%D0%BA/", "/2019/05/як", true},
		{"https://old.test/", "/", true},
		{"https://old.test", "/", true},
		{"https://old.test/about#team", "/about", true},
		{"/2019/about/", "/2019/about", true},
		{"https://old.test/?p=123", "", false},
		{"https://old.test/about?x=1", "", false},
		{"https://old.test/a/../b", "", false},
		{"https://old.test/a%3Fb", "", false}, // a decoded "?" would be read as a query by the redirects
		{"", "", false},
		{"not an address", "", false},
	} {
		got, ok := transfer.RedirectFrom(c.source)
		if got != c.want || ok != c.ok {
			t.Errorf("redirectFrom(%q) = %q, %v; want %q, %v", c.source, got, ok, c.want, c.ok)
		}
	}
}

// publish publishes the entry key was imported as and announces it the way the admin API does.
func (e env) publish(t *testing.T, typ, key string) {
	t.Helper()
	x := e.entry(t, typ, key)
	if _, err := e.c.Collection(typ).Publish(context.Background(), e.site.ID, x.ID, x.Version, "", 0); err != nil {
		t.Fatalf("publish %s: %v", key, err)
	}
	e.announce(events.ContentPublished, typ, x)
}

func (e env) announce(name, typ string, x module.Entry) {
	e.rec.r.Publish(context.Background(), events.Event{Name: name, SiteID: x.SiteID, Type: typ, Doc: x.DocID, Entry: x.ID, Locale: x.Locale})
}

type redirectRow struct {
	ID       int64
	From, To string
}

// redirects lists the site's redirects by their from path.
func (e env) redirects(t *testing.T) map[string]redirectRow {
	t.Helper()
	rows, err := e.db.QueryContext(context.Background(), `SELECT id, from_path, "to" FROM seo_redirects WHERE site_id = ?`, e.site.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]redirectRow{}
	for rows.Next() {
		var r redirectRow
		if err := rows.Scan(&r.ID, &r.From, &r.To); err != nil {
			t.Fatal(err)
		}
		out[r.From] = r
	}
	return out
}

// itemRedirect reads redirect_from and redirect_id of key; "" and 0 for NULL.
func (e env) itemRedirect(t *testing.T, key string) (from string, id int64) {
	t.Helper()
	var f *string
	var i *int64
	err := e.db.QueryRowContext(context.Background(),
		`SELECT redirect_from, redirect_id FROM transfer_items WHERE site_id = ? AND key = ?`, e.site.ID, key).Scan(&f, &i)
	if err != nil {
		t.Fatal(err)
	}
	if f != nil {
		from = *f
	}
	if i != nil {
		id = *i
	}
	return from, id
}

func TestRedirectAtPublish(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	const key, old = "wp:post:120", "/2019/05/yak-my-pereikhaly"
	// A redirect of the owner's, on another path: the module must never touch it.
	manual, err := e.seo.AddRedirect(ctx, e.site, "/manual", "/posts/elsewhere", 0)
	if err != nil {
		t.Fatal(err)
	}

	rep := e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	for _, it := range rep.Items {
		if hasCode(it.Problems, transfer.CodeRedirectRefused) || hasCode(it.Problems, transfer.CodeRedirectQuery) {
			t.Errorf("redirect problem at import: %+v", it)
		}
	}
	// The import makes none: the entry is a draft, and the old address would lead to a 404.
	if got := e.redirects(t); len(got) != 1 {
		t.Fatalf("redirects after the import = %+v, want the manual one only", got)
	}
	if from, id := e.itemRedirect(t, key); from != old || id != 0 {
		t.Fatalf("redirect_from, redirect_id = %q, %d; want %q, 0", from, id, old)
	}

	// Publishing makes it, to the live address.
	e.publish(t, postType, key)
	got := e.redirects(t)
	r, ok := got[old]
	if !ok || r.To != "/posts/yak-my-pereikhaly" {
		t.Fatalf("redirects after the publish = %+v, want %s -> /posts/yak-my-pereikhaly", got, old)
	}
	if _, id := e.itemRedirect(t, key); id != r.ID {
		t.Errorf("redirect_id = %d, want %d", id, r.ID)
	}

	// Publishing again changes nothing; a new address moves the same redirect.
	e.publish(t, postType, key)
	if again := e.redirects(t)[old]; again != r {
		t.Errorf("after a second publish: %+v, want %+v", again, r)
	}
	if n := e.rec.redirectWrites(); n != 2 { // the manual redirect and the one made at the first publish
		t.Errorf("redirect writes before the slug change = %d, want 2: a publish that changes nothing must write nothing", n)
	}
	x := e.entry(t, postType, key)
	if _, err := e.c.Collection(postType).Update(ctx, x.ID, module.SaveInput{SiteID: e.site.ID, Locale: x.Locale, Slug: "new-address",
		Fields: x.Fields, Blocks: x.Blocks, Version: x.Version}); err != nil {
		t.Fatal(err)
	}
	e.publish(t, postType, key)
	moved := e.redirects(t)[old]
	if moved.ID != r.ID || moved.To != "/posts/new-address" {
		t.Errorf("after the slug change: %+v, want id %d to /posts/new-address", moved, r.ID)
	}

	// A redirect the owner removed by hand comes back at the next publish, as a new one.
	if err := e.seo.DeleteRedirect(ctx, e.site.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	e.publish(t, postType, key)
	back := e.redirects(t)[old]
	if back.ID == 0 || back.To != "/posts/new-address" {
		t.Fatalf("after the redirect was removed: %+v", e.redirects(t))
	}
	if _, id := e.itemRedirect(t, key); id != back.ID {
		t.Errorf("redirect_id = %d, want %d", id, back.ID)
	}

	// Trashing the entry removes the redirect it made, and only that one.
	x = e.entry(t, postType, key)
	if _, _, err := e.c.Collection(postType).DeleteDocument(ctx, e.site.ID, x.ID, x.Version, 0); err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentTrashed, postType, x)
	left := e.redirects(t)
	if _, ok := left[old]; ok || len(left) != 1 || left["/manual"].ID != manual {
		t.Errorf("after the trash: %+v, want the manual redirect only", left)
	}
	if _, id := e.itemRedirect(t, key); id != 0 {
		t.Errorf("redirect_id = %d after the trash, want none", id)
	}
}

func TestRedirectOfATranslation(t *testing.T) {
	e := newEnv(t, true)
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	e.publish(t, postType, "wp:post:120")
	e.publish(t, postType, "wp:post:121")
	// The English entry lives under the language prefix.
	r, ok := e.redirects(t)["/en/2019/05/how-we-moved"]
	if !ok || r.To != "/en/posts/how-we-moved" {
		t.Errorf("redirects = %+v", e.redirects(t))
	}
}

func TestRedirectSamePathSkipped(t *testing.T) {
	e := newEnv(t, true)
	// The page's old address is its new one: /pro-nas.
	rep := e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	if got := item(t, rep, "wp:page:7"); len(got.Problems) != 0 {
		t.Errorf("page problems = %+v, want none", got.Problems)
	}
	e.publish(t, pageType, "wp:page:7")
	if got := e.redirects(t); len(got) != 0 {
		t.Errorf("redirects = %+v, want none", got)
	}
	// The source stays known: a later new address of the page would need it.
	if from, id := e.itemRedirect(t, "wp:page:7"); from != "/pro-nas" || id != 0 {
		t.Errorf("redirect_from, redirect_id = %q, %d", from, id)
	}
}

func TestRedirectProblems(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	// The old address of the first post already redirects somewhere.
	if _, err := e.seo.AddRedirect(ctx, e.site, "/2019/05/yak-my-pereikhaly", "/posts/somewhere", 0); err != nil {
		t.Fatal(err)
	}
	b := fixture(t, func(lines []string) []string {
		return replaceIn(lines, "wp:post:130", `"source":"https://old.example.com/2019/06/novyi-sait/"`, `"source":"https://old.example.com/?p=130"`)
	})

	dry := e.importBundle(t, b, transfer.ImportOptions{DryRun: true})
	if !hasCode(item(t, dry, "wp:post:120").Problems, transfer.CodeRedirectRefused) {
		t.Errorf("dry run, refused: %+v", item(t, dry, "wp:post:120"))
	}
	if !hasCode(item(t, dry, "wp:post:130").Problems, transfer.CodeRedirectQuery) {
		t.Errorf("dry run, query: %+v", item(t, dry, "wp:post:130"))
	}

	rep := e.importBundle(t, b, transfer.ImportOptions{})
	refused, query := item(t, rep, "wp:post:120"), item(t, rep, "wp:post:130")
	if refused.Result != "created" || !hasCode(refused.Problems, transfer.CodeRedirectRefused) {
		t.Errorf("refused item = %+v", refused)
	}
	if query.Result != "created" || !hasCode(query.Problems, transfer.CodeRedirectQuery) {
		t.Errorf("query item = %+v", query)
	}
	if from, _ := e.itemRedirect(t, "wp:post:130"); from != "" {
		t.Errorf("redirect_from of a source with a query = %q, want none", from)
	}
	// At the publish the refusal repeats: logged, no redirect, no id, and the owner's redirect stays as it was.
	e.publish(t, postType, "wp:post:120")
	if _, id := e.itemRedirect(t, "wp:post:120"); id != 0 {
		t.Errorf("redirect_id = %d, want none", id)
	}
	if r := e.redirects(t)["/2019/05/yak-my-pereikhaly"]; r.To != "/posts/somewhere" {
		t.Errorf("the owner's redirect = %+v", r)
	}
}

func TestRedirectOnAPrefixedSite(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	s, err := e.app.Sites().Create(ctx, site.CreateInput{Name: "P", Host: "p.localhost", DefaultLocale: "uk", Theme: "plain", URLMode: site.URLPrefixed})
	if err != nil {
		t.Fatal(err)
	}
	e.site = s
	// The address the entry will have, with its prefix, already redirects: only a check against it can refuse.
	if _, err := e.seo.AddRedirect(ctx, s, "/uk/posts/yak-my-pereikhaly", "/elsewhere", 0); err != nil {
		t.Fatal(err)
	}
	rep := e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	if !hasCode(item(t, rep, "wp:post:120").Problems, transfer.CodeRedirectRefused) {
		t.Errorf("post = %+v, want redirect_refused for the prefixed address", item(t, rep, "wp:post:120"))
	}
	e.publish(t, postType, "wp:post:130")
	if r := e.redirects(t)["/2019/06/novyi-sait"]; r.To != "/uk/posts/novyi-sait" {
		t.Errorf("redirects = %+v, want the prefixed target", e.redirects(t))
	}
}

func TestRedirectDroppedWhenSourceGoes(t *testing.T) {
	e := newEnv(t, true)
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	e.publish(t, postType, "wp:post:120")
	if len(e.redirects(t)) != 1 {
		t.Fatalf("redirects = %+v", e.redirects(t))
	}
	// A re-run without the source: the redirect the module made is not kept as a stale one.
	b := fixture(t, func(lines []string) []string {
		return replaceIn(lines, "wp:post:120", `"source":"https://old.example.com/2019/05/yak-my-pereikhaly/",`, "")
	})
	e.importBundle(t, b, transfer.ImportOptions{})
	e.publish(t, postType, "wp:post:120")
	if got := e.redirects(t); len(got) != 0 {
		t.Errorf("redirects = %+v, want none", got)
	}
	if _, id := e.itemRedirect(t, "wp:post:120"); id != 0 {
		t.Errorf("redirect_id = %d, want none", id)
	}
}

func TestRedirectDroppedAtUnpublish(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	const key = "wp:post:120"
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	e.publish(t, postType, key)
	x := e.entry(t, postType, key)
	if _, err := e.c.Collection(postType).Unpublish(ctx, e.site.ID, x.ID, x.Version, 0); err != nil {
		t.Fatal(err)
	}
	e.announce(events.ContentUnpublished, postType, x)
	if got := e.redirects(t); len(got) != 0 {
		t.Errorf("redirects after the unpublish = %+v, want none: the old address would lead to a 404", got)
	}
	if _, id := e.itemRedirect(t, key); id != 0 {
		t.Errorf("redirect_id = %d, want none", id)
	}
	e.publish(t, postType, key)
	if got := e.redirects(t); len(got) != 1 {
		t.Errorf("redirects after the next publish = %+v, want it back", got)
	}
}

func TestRedirectKeptWhenAnItemIsRekeyed(t *testing.T) {
	e := newEnv(t, true)
	if err := transfer.SaveItem(e.tr, e.site.ID, "old-key", "entry-1", "/old"); err != nil {
		t.Fatal(err)
	}
	transfer.SetRedirectID(e.tr, e.site.ID, "old-key", 7)
	if err := transfer.SaveItem(e.tr, e.site.ID, "new-key", "entry-1", ""); err != nil {
		t.Fatal(err)
	}
	if from, id := e.itemRedirect(t, "new-key"); from != "/old" || id != 7 {
		t.Errorf("redirect_from, redirect_id = %q, %d; want /old, 7", from, id)
	}
	if n := e.count(t, `SELECT count(*) FROM transfer_items WHERE key = 'old-key'`); n != 0 {
		t.Errorf("the old key has %d rows", n)
	}
}

func TestRedirectOldPathHeldByAnotherKey(t *testing.T) {
	e := newEnv(t, true)
	e.importBundle(t, fixture(t, nil), transfer.ImportOptions{})
	// A later bundle without wp:post:120: a new item claims the old address that row holds since the first import.
	b := fixture(t, func(lines []string) []string {
		lines = slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.Contains(l, `"key":"wp:post:120"`) })
		lines = replaceIn(lines, "wp:post:130", `"key":"wp:post:130"`, `"key":"wp:post:999"`)
		return replaceIn(lines, "wp:post:999", `https://old.example.com/2019/06/novyi-sait/`, `https://old.example.com/2019/05/yak-my-pereikhaly/`)
	})
	rep := e.importBundle(t, b, transfer.ImportOptions{})
	if got := item(t, rep, "wp:post:999"); got.Result != "created" || !hasCode(got.Problems, transfer.CodeRedirectRefused) {
		t.Errorf("item = %+v, want created with redirect_refused", got)
	}
	if from, _ := e.itemRedirect(t, "wp:post:999"); from != "" {
		t.Errorf("redirect_from = %q, want none for a refused duplicate", from)
	}
}

// redirectError reads transfer_items.redirect_error of key; "" for NULL.
func (e env) redirectError(t *testing.T, key string) string {
	t.Helper()
	var msg *string
	if err := e.db.QueryRowContext(context.Background(),
		`SELECT redirect_error FROM transfer_items WHERE site_id = ? AND key = ?`, e.site.ID, key).Scan(&msg); err != nil {
		t.Fatal(err)
	}
	if msg == nil {
		return ""
	}
	return *msg
}

func TestRedirectRefusedAtPublishIsReported(t *testing.T) {
	e := newEnv(t, true)
	ctx := context.Background()
	const key, old = "wp:post:120", "/2019/05/yak-my-pereikhaly"
	b := fixture(t, nil)
	e.importBundle(t, b, transfer.ImportOptions{})

	// After the import the owner redirects the old address somewhere: the publish cannot make the redirect.
	manual, err := e.seo.AddRedirect(ctx, e.site, old, "/posts/somewhere", 0)
	if err != nil {
		t.Fatal(err)
	}
	e.publish(t, postType, key)
	if msg := e.redirectError(t, key); msg == "" {
		t.Fatal("the refusal at the publish was not recorded")
	}

	// The owner's redirect goes; the next dry run and import tell that the publish made no redirect.
	if err := e.seo.DeleteRedirect(ctx, e.site.ID, manual); err != nil {
		t.Fatal(err)
	}
	for _, dry := range []bool{true, false} {
		got := item(t, e.importBundle(t, b, transfer.ImportOptions{DryRun: dry}), key)
		found := false
		for _, p := range got.Problems {
			if p.Code == transfer.CodeRedirectRefused && strings.Contains(p.Message, "publish") {
				found = true
			}
		}
		if !found {
			t.Errorf("dry %v: %+v, want redirect_refused from the publish", dry, got)
		}
	}

	// The next publish makes the redirect and forgets the refusal.
	e.publish(t, postType, key)
	if _, ok := e.redirects(t)[old]; !ok {
		t.Fatalf("no redirect after the second publish: %+v", e.redirects(t))
	}
	if msg := e.redirectError(t, key); msg != "" {
		t.Errorf("redirect_error = %q after the redirect was made", msg)
	}
	if got := item(t, e.importBundle(t, b, transfer.ImportOptions{DryRun: true}), key); hasCode(got.Problems, transfer.CodeRedirectRefused) {
		t.Errorf("dry run after the redirect was made: %+v", got)
	}
}
