package transfer

import (
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"openholm.com/modules/blocks"
)

// style is what the inline elements around a text node say about it: its marks and where it links.
type style struct {
	strong, em, code bool
	link             linkTarget
}

// linkTarget is where a link points: one of an address, a document of the site or a file of the site.
type linkTarget struct {
	href     string
	docRef   *blocks.DocRef
	mediaRef *blocks.FileRef
}

func (st style) marks() []string {
	var m []string
	if st.strong {
		m = append(m, "strong")
	}
	if st.em {
		m = append(m, "em")
	}
	if st.code {
		m = append(m, "code")
	}
	return m
}

// run collects the spans of one paragraph, heading, item or cell. It collapses whitespace the way a browser shows
// it: a run of white space is one space, and there is none at the start of the run or after a line break.
type run struct {
	spans []blocks.Span
	last  rune // the last rune added; 0 while the run is empty
}

// isHTMLSpace is HTML's white space, which does not include the no-break space.
func isHTMLSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f'
}

func (r *run) text(s string, st style) {
	var b strings.Builder
	for _, c := range s {
		if isHTMLSpace(c) {
			if r.last == 0 || r.last == ' ' || r.last == '\n' {
				continue
			}
			c = ' '
		}
		b.WriteRune(c)
		r.last = c
	}
	if b.Len() > 0 {
		r.add(b.String(), st)
	}
}

func (r *run) add(text string, st style) {
	sp := blocks.Span{Text: text, Marks: st.marks(), Href: st.link.href}
	sp.DocRef, sp.MediaRef = st.link.docRef, st.link.mediaRef
	r.spans = append(r.spans, sp)
}

// lineBreak ends a line inside the run, as a br does. At the start of a run it does nothing, and the space before it
// goes.
func (r *run) lineBreak() {
	if r.last == 0 {
		return
	}
	r.trimEnd(" ")
	if len(r.spans) == 0 {
		return
	}
	r.spans[len(r.spans)-1].Text += "\n"
	r.last = '\n'
}

// blockBreak separates two blocks folded into one run by a line break, never by an empty line.
func (r *run) blockBreak() {
	if r.last != '\n' {
		r.lineBreak()
	}
}

// softBreak separates two blocks that were folded into one run: a space.
func (r *run) softBreak() { r.text(" ", style{}) }

// trimEnd removes the given characters from the end of the run, dropping the spans that become empty.
func (r *run) trimEnd(cutset string) {
	for len(r.spans) > 0 {
		i := len(r.spans) - 1
		r.spans[i].Text = strings.TrimRight(r.spans[i].Text, cutset)
		if r.spans[i].Text != "" {
			return
		}
		r.spans = r.spans[:i]
	}
}

// finish returns the spans with neither a trailing space nor a trailing line break, and adjacent spans of one style
// merged. It is nil when no text is left, or only white space: the no-break spaces of "<p>&nbsp;</p>", which editors
// write for an empty line, make no block. A no-break space inside text stays.
func (r *run) finish() []blocks.Span {
	r.trimEnd(" \n")
	spans := mergeSpans(r.spans)
	if strings.TrimFunc(spansText(spans), unicode.IsSpace) == "" {
		return nil
	}
	return spans
}

func mergeSpans(in []blocks.Span) []blocks.Span {
	var out []blocks.Span
	for _, s := range in {
		if s.Text == "" {
			continue
		}
		if n := len(out); n > 0 && sameStyle(out[n-1], s) {
			out[n-1].Text += s.Text
			continue
		}
		out = append(out, s)
	}
	return out
}

func sameStyle(a, b blocks.Span) bool {
	if a.Href != b.Href || strings.Join(a.Marks, ",") != strings.Join(b.Marks, ",") {
		return false
	}
	if (a.DocRef == nil) != (b.DocRef == nil) || (a.DocRef != nil && *a.DocRef != *b.DocRef) {
		return false
	}
	return (a.MediaRef == nil) == (b.MediaRef == nil) && (a.MediaRef == nil || *a.MediaRef == *b.MediaRef)
}

// spansText is the plain text of spans.
func spansText(spans []blocks.Span) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.Text)
	}
	return b.String()
}

// inlineSpans reads the content of n as inline text only: block elements are folded into it, separated by sep, and
// pictures are left out. The text is what is left of an element that spans cannot hold, such as a cell or a heading.
func (c *converter) inlineSpans(n *html.Node, sep string) []blocks.Span {
	r := &run{}
	c.inlineChildren(r, n, style{}, sep)
	return r.finish()
}

func (c *converter) inlineChildren(r *run, n *html.Node, st style, sep string) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.inline(r, ch, st, sep)
	}
}

// inline adds one node to r in a context that holds text only. sep is "\n" or " ": how block elements are told apart.
func (c *converter) inline(r *run, n *html.Node, st style, sep string) {
	switch n.Type {
	case html.TextNode:
		r.text(n.Data, st)
		return
	case html.ElementNode:
	default:
		return
	}
	if skipped[n.DataAtom] {
		return
	}
	switch n.DataAtom {
	case atom.Img:
		// Spans cannot hold a picture: it follows the block this text ends up in.
		c.deferred = append(c.deferred, n)
		return
	case atom.Br:
		r.lineBreak()
		return
	case atom.Iframe, atom.Video, atom.Embed, atom.Object:
		// An embed is a link to its source wherever it stands.
		if t, text, ok := c.embedLink(n); ok {
			r.text(text, style{link: t})
		}
		return
	}
	if blockElements[n.DataAtom] {
		c.sepBreak(r, sep)
		c.inlineChildren(r, n, st, sep)
		c.sepBreak(r, sep)
		return
	}
	c.inlineChildren(r, n, c.elementStyle(n, st), sep)
}

func (c *converter) sepBreak(r *run, sep string) {
	if sep == "\n" {
		r.blockBreak()
		return
	}
	r.softBreak()
}

// elementStyle is the style of n's content: the marks and the link n adds to st.
func (c *converter) elementStyle(n *html.Node, st style) style {
	switch n.DataAtom {
	case atom.Strong, atom.B:
		st.strong = true
	case atom.Em, atom.I:
		st.em = true
	case atom.Code:
		st.code = true
	case atom.A:
		if href, ok := attr(n, "href"); ok {
			if t, ok := c.resolveLink(href); ok {
				st.link = t
			} else {
				// A link that cannot be kept is its text; an outer link does not reach inside it.
				st.link = linkTarget{}
			}
		}
	}
	return st
}

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// resolve returns raw as an absolute URL against the old page. Without a base a relative address stays relative.
func (c *converter) resolve(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, false
	}
	if c.o.Base != nil {
		u = c.o.Base.ResolveReference(u)
	}
	return u, true
}

// resolveLink decides where the address of an a element goes. It returns false when the link cannot be kept and its
// text stands alone: no address, a place in the same page, an unsafe or unknown scheme.
func (c *converter) resolveLink(raw string) (linkTarget, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return linkTarget{}, false
	}
	u, ok := c.resolve(raw)
	if !ok {
		return linkTarget{}, false
	}
	if t, ok := c.bundleLink(u); ok {
		return t, true
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return linkTarget{href: u.String()}, true
	case "http":
		u.Scheme = "https"
		c.problem(CodeHTTPUpgraded, "link "+raw+" was http and now is "+u.String())
		return linkTarget{href: u.String()}, true
	case "mailto":
		// The scheme in lower case: the blocks schema takes only "mailto:", and "MAILTO:" is as good a link.
		return linkTarget{href: "mailto:" + raw[len("mailto:"):]}, true
	case "":
		// Only without a base: a path of the site is kept, anything else cannot be told from nothing.
		if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.ContainsAny(raw, "\\\t\r\n") {
			return linkTarget{href: raw}, true
		}
	}
	return linkTarget{}, false
}

// bundleLink asks the caller whether u is an entry or a file of the bundle, with the fragment and without it.
func (c *converter) bundleLink(u *url.URL) (linkTarget, bool) {
	if c.o.Link == nil || u.Scheme == "" {
		return linkTarget{}, false
	}
	try := []string{u.String()}
	if u.Fragment != "" {
		v := *u
		v.Fragment, v.RawFragment = "", ""
		try = append(try, v.String())
	}
	for _, abs := range try {
		l, ok := c.o.Link(abs)
		if !ok {
			continue
		}
		switch l.Kind {
		case "doc":
			return linkTarget{docRef: &blocks.DocRef{Type: l.Type, Doc: l.Doc}}, true
		case "media":
			return linkTarget{mediaRef: &blocks.FileRef{ID: l.PID}}, true
		}
	}
	return linkTarget{}, false
}
