package seo

import (
	"cmp"
	"log/slog"
	"net/http"
	"strings"

	"openholm.com/core/rendercache"
)

// llms answers /llms.txt (llmstxt.org): a Markdown index of the site for AI assistants. It holds the site name,
// the tagline and the intro of the default language, then one section per type with SEO listing the entries the
// sitemap lists in the default language, each with its other languages. It is a 404 while the site is hidden
// from search engines or the setting seo.llms is off. The render cache keeps it tagged with every type it lists,
// so a publication of any of them drops it, as does any change of settings.
func (m *Module) llms(w http.ResponseWriter, r *http.Request) {
	s, ok := m.siteOf(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	visible, _ := m.r.Setting(ctx, s.ID, "seo.visible").(bool)
	on, _ := m.r.Setting(ctx, s.ID, "seo.llms").(bool)
	if !visible || !on {
		m.r.Renderer().NotFound(w, r)
		return
	}
	var b strings.Builder
	b.WriteString("# " + oneLine(s.Name) + "\n")
	if tagline, _ := m.r.Setting(ctx, s.ID, "general.tagline."+s.DefaultLocale).(string); oneLine(tagline) != "" {
		b.WriteString("\n> " + oneLine(tagline) + "\n")
	}
	if intro, _ := m.r.Setting(ctx, s.ID, "seo.llmsIntro").(string); strings.TrimSpace(intro) != "" {
		b.WriteString("\n" + strings.TrimSpace(intro) + "\n")
	}
	for _, t := range m.content.SEOTypes() {
		// Tagged with each type it lists: a SitemapPath hook may tag the render (blog authors read the posts),
		// and a tagged answer is dropped only by its tags.
		rendercache.Tag(ctx, "type:"+t.Name)
		live, err := m.content.Live(ctx, s.ID, t.Name)
		if err != nil {
			slog.ErrorContext(ctx, "seo: llms.txt", "type", t.Name, "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		order, byDoc := listedEntries(ctx, m.content, s, t, live)
		var lines []string
		for _, p := range order {
			if p.e.Locale != s.DefaultLocale {
				continue
			}
			title, desc := m.content.Describe(p.e)
			title = cmp.Or(oneLine(fieldsOf(p.e.Fields, false).Title), oneLine(title), p.e.Slug)
			line := "- [" + escapeLinkText(title) + "](" + p.url + ")"
			if d := oneLine(desc); d != "" {
				line += ": " + d
			}
			var others []string
			for _, o := range byDoc[p.e.DocID] {
				if o.e.Locale != p.e.Locale {
					others = append(others, o.e.Locale+": "+o.url)
				}
			}
			if len(others) > 0 {
				line += " · " + strings.Join(others, ", ")
			}
			lines = append(lines, line)
		}
		if len(lines) > 0 {
			b.WriteString("\n## " + oneLine(cmp.Or(t.Label, t.Name)) + "\n\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Write([]byte(b.String()))
}

// oneLine is s with every run of white space, line breaks included, as one space, trimmed.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// linkText escapes what would end or break the text of a Markdown link.
var linkText = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

// escapeLinkText is s escaped for the text of a Markdown link.
func escapeLinkText(s string) string { return linkText.Replace(s) }
