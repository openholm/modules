package portfolio

import (
	"cmp"
	"strings"

	"openholm.com/modules/seo"
)

// Project kinds: a "work" is a creative work, "software" a program. A project without a kind is a work.
const (
	kindWork     = "work"
	kindSoftware = "software"
)

// joined is the non-empty items of list joined by ", "; "" for none.
func joined(list []string) string {
	var out []string
	for _, s := range list {
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

// projectNode is the project's node of the JSON-LD graph of its case page h: a CreativeWork, or a SoftwareApplication
// for kind "software". The publisher (h.PublisherID) is its author and creator, the page's WebPage its
// mainEntityOfPage. A value that is empty is left out of the node, as are the properties it would fill. The status is
// not expressed: schema.org has no fit for it.
func projectNode(h seo.Head, f fieldMap, title string) map[string]any {
	n := map[string]any{
		"@type": "CreativeWork", "@id": h.Canonical + "#project", "name": title, "url": h.Canonical,
		"author": map[string]any{"@id": h.PublisherID()}, "creator": map[string]any{"@id": h.PublisherID()},
		"mainEntityOfPage": map[string]any{"@id": h.PageID()},
	}
	set := func(k string, v any) {
		switch x := v.(type) {
		case string:
			if x == "" {
				return
			}
		case map[string]any:
			if len(x) == 0 {
				return
			}
		}
		n[k] = v
	}
	set("description", cmp.Or(f.str("summary"), h.Description))
	set("inLanguage", h.Locale)
	if img := h.Image.Object(); img != nil {
		n["image"] = img
	}
	set("keywords", joined(f.strs("stack")))
	if f.str("kind") != kindSoftware {
		return n
	}
	n["@type"] = "SoftwareApplication"
	set("operatingSystem", joined(f.strs("platforms")))
	set("downloadUrl", f.str("download_url"))
	if src := f.str("source_url"); src != "" {
		n["isBasedOn"] = map[string]any{"@type": "SoftwareSourceCode", "codeRepository": src}
	}
	return n
}
