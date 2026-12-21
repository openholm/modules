package blog

import (
	"fmt"
	"strings"

	"openholm.com/modules/content"
)

// defaultBase is the blog's address within a language unless WithBasePath sets another.
const defaultBase = "/blog"

// Option sets up the module in New.
type Option func(*Module)

// WithBasePath serves the blog at p instead of "/blog", on every site of the build and in every language (the
// language prefix comes first: "/en/news"). p starts with "/", has no trailing "/" and is made of slugs ("/news",
// "/journal/posts"); another value makes Register fail.
func WithBasePath(p string) Option {
	return func(m *Module) { m.base = p }
}

// checkBase refuses a base path that is not "/" followed by slugs joined by "/".
func checkBase(p string) error {
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return fmt.Errorf("blog: base path %q must start with / and not end with /", p)
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if !content.ValidSlug(seg) {
			return fmt.Errorf("blog: base path %q: segment %q is not lower-case letters, digits and single hyphens", p, seg)
		}
	}
	return nil
}
