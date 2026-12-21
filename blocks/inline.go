package blocks

import (
	"encoding/json"
	"html"
	"html/template"
	"strings"

	"openholm.com/core/theme"
)

// Span is a run of inline text with optional marks and link.
type Span struct {
	Text  string   `json:"text"`
	Marks []string `json:"marks,omitempty"` // "strong" | "em" | "code"
	Href  string   `json:"href,omitempty"`  // "/…", "https://…", "mailto:…" only
	// External is set by Views on https links: whether the host is not one of the site's hosts. Never for a file of the
	// site, also on the media host.
	External *bool `json:"external,omitempty"`
	// DocRef links to another document of the site. Views resolves it into Href (and Locale); a
	// docref span with no Href has no live target and renders as plain text.
	DocRef *DocRef `json:"docref,omitempty"`
	Locale string  `json:"locale,omitempty"` // set by Views: the language DocRef was resolved in
	// MediaRef links to a file of the site. Views resolves it into Href and Media; a mediaref span with no Href (the
	// file is in the trash or gone) renders as plain text.
	MediaRef *FileRef      `json:"mediaref,omitempty"`
	Media    *MediaRefView `json:"media,omitempty"` // set by Views: the linked file
}

// FileRef points at a file of the site by its pid, so the link follows the file (a replace keeps the pid).
type FileRef struct {
	ID string `json:"id"`
}

// LinkHook is the data of the "render/link" hook.
type LinkHook struct {
	Href     string
	Text     template.HTML // the link's inner HTML, already escaped
	External bool          // an https link to a host that is not one of the site's hosts; never a file of the site
	DocRef   *DocRefView   // set for links to site documents; nil for other links
	Media    *MediaRefView // set for links to files of the site; nil for other links
}

// CodeHook is the data of the "render/code" hook.
type CodeHook struct{ Text string }

// DocRefView is a resolved link to another document of the site.
type DocRefView struct{ Type, Doc, URL, Locale string }

// MediaRefView is a resolved link to a file of the site: its pid, address (module.MediaInfo.URL: /_media/<pid>/<name>, or
// absolute on the public media host), display name and kind (image, gif, svg, pdf or video).
type MediaRefView struct {
	PID  string `json:"pid"`
	URL  string `json:"url"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// inlineFunc returns the template func inline for one theme: it renders spans through the theme's
// render/link and render/code hooks and, on error, falls back to escaped plain text.
func inlineFunc(h theme.Handle) func(v any) template.HTML {
	return func(v any) template.HTML {
		spans, err := toSpans(v)
		if err != nil {
			return template.HTML(plainText(v))
		}
		var sb strings.Builder
		for _, s := range spans {
			out, err := renderSpan(h, s)
			if err != nil {
				return template.HTML(plainText(v))
			}
			sb.WriteString(out)
		}
		return template.HTML(sb.String())
	}
}

func toSpans(v any) ([]Span, error) {
	switch t := v.(type) {
	case nil:
		return nil, nil
	case []Span:
		return t, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var spans []Span
	if err := json.Unmarshal(raw, &spans); err != nil {
		return nil, err
	}
	return spans, nil
}

// renderSpan renders one span: code innermost, then em, strong and the link outermost.
// An unsafe href gives no link and never reaches the hook; neither does a docref or a mediaref
// that Views did not resolve.
func renderSpan(h theme.Handle, s Span) (string, error) {
	var has [3]bool // strong, em, code; unknown marks are ignored
	for _, m := range s.Marks {
		switch m {
		case "strong":
			has[0] = true
		case "em":
			has[1] = true
		case "code":
			has[2] = true
		}
	}
	out := html.EscapeString(s.Text)
	if has[2] {
		c, err := h.Execute("render/code", CodeHook{Text: s.Text})
		if err != nil {
			h.Warn("render/code", "render hook failed, inline text rendered as plain text: "+err.Error())
			return "", err
		}
		out = string(c)
	}
	if has[1] {
		out = "<em>" + out + "</em>"
	}
	if has[0] {
		out = "<strong>" + out + "</strong>"
	}
	// Media is trusted to be a file of the site: only Views sets it (fileLink), and it drops a stored one. Spans given to
	// inline without Views must not carry one.
	file := s.MediaRef != nil && s.Media != nil && s.Href == s.Media.URL && safeFileHref(s.Href)
	if file || safeHref(s.Href) {
		// Spans that did not go through Views carry no mark: any https link counts as external. A file of the site never
		// does, wherever it is loaded from.
		external := !file && strings.HasPrefix(s.Href, "https://") && (s.External == nil || *s.External)
		hook := LinkHook{Href: s.Href, Text: template.HTML(out), External: external}
		if s.DocRef != nil {
			hook.DocRef = &DocRefView{Type: s.DocRef.Type, Doc: s.DocRef.Doc, URL: s.Href, Locale: s.Locale}
		}
		if s.MediaRef != nil && s.Media != nil {
			hook.Media = s.Media
		}
		l, err := h.Execute("render/link", hook)
		if err != nil {
			h.Warn("render/link", "render hook failed, inline text rendered as plain text: "+err.Error())
			return "", err
		}
		out = string(l)
	}
	return out, nil
}

// safeHref allow-lists "/path", "https://…" and "mailto:…"; "//host" is rejected.
func safeHref(h string) bool {
	if h == "" || strings.HasPrefix(h, "//") {
		return false
	}
	for _, r := range h {
		if r <= ' ' || r == 0x7f || r == '\\' {
			return false
		}
	}
	return strings.HasPrefix(h, "/") ||
		strings.HasPrefix(h, "https://") ||
		strings.HasPrefix(h, "mailto:")
}

// safeFileHref is safeHref for the address of a file of the site, which may also be on an http media host (a local bucket).
func safeFileHref(h string) bool {
	if rest, ok := strings.CutPrefix(h, "http://"); ok {
		h = "https://" + rest
	}
	return safeHref(h)
}

// plainText is the escaped text of v, used when rendering spans fails.
// It does not depend on toSpans: strings are escaped as-is, lists are walked
// item by item and any string "text" field is kept.
func plainText(v any) string {
	switch t := v.(type) {
	case string:
		return template.HTMLEscapeString(t)
	case []Span:
		var sb strings.Builder
		for _, s := range t {
			sb.WriteString(s.Text)
		}
		return template.HTMLEscapeString(sb.String())
	case []any:
		var sb strings.Builder
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				if txt, ok := m["text"].(string); ok {
					sb.WriteString(txt)
				}
			}
		}
		return template.HTMLEscapeString(sb.String())
	}
	return ""
}
