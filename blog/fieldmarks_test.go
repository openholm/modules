package blog

import (
	"encoding/json"
	"slices"
	"testing"

	"openholm.com/core/themetest"
)

func TestPreviewMarks(t *testing.T) {
	e := newEnv(t, "plain")
	check := func(typ, id, path, stored string, want ...string) {
		t.Helper()
		marks := themetest.CheckMarks(t, e.get(path).Body.String(), e.previewOf(t, typ, id), json.RawMessage(stored))
		if !slices.Equal(marks, want) {
			t.Errorf("%s: marks %q, want %q", typ, marks, want)
		}
	}
	post := e.live(t, postType, "pryvit", fields{"title": "Привіт", "summary": "Коротко"})
	check(postType, post.ID, "/blog/pryvit", `{"title":"","summary":""}`, "/title", "/summary")
	ivan := e.live(t, authorType, "ivan", fields{"title": "Іван", "role": "Автор", "bio": "Пише"})
	check(authorType, ivan.ID, "/blog/author/ivan", `{"title":"","role":"","bio":""}`, "/title", "/role", "/bio")
	tag := e.live(t, tags, "go", fields{"title": "Го", "description": "Мова"})
	check(tags, tag.ID, "/blog/tag/go", `{"title":"","description":""}`, "/title", "/description")
}
