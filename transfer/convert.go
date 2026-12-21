package transfer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"openholm.com/modules/blocks"
)

// Link is what a bundle knows about an address: an entry (a document of the site) or a file.
type Link struct {
	Kind      string // "doc" | "media"
	Type, Doc string // for doc
	PID       string // for media
}

// ConvertOptions tell Convert about the old page and the bundle.
type ConvertOptions struct {
	Base *url.URL // the old page's URL, for relative links and images
	// Link answers whether an absolute URL is a bundle entry or file; nil = none is.
	Link func(abs string) (Link, bool)
	// Image takes an image of the old page (an absolute URL) into the site's media and returns its pid. Nil drops
	// every image, and each is reported.
	Image func(src, alt string) (pid string, err error)
	// Validate checks one produced block against the blocks schema of the site's theme; nil = no check. A block it
	// refuses becomes a paragraph of its text.
	Validate func(blocks.Block) error
}

// Block limits that Convert keeps itself so that a harmless excess does not cost the whole block.
const (
	maxListItems = 200
	maxAltRunes  = 300
	maxCaption   = 300
	maxLanguage  = 40
)

// converter is the state of one Convert call.
type converter struct {
	o     ConvertOptions
	out   []blocks.Block
	probs []Problem
	// caption is the figcaption of the figure being read, for the image inside it.
	caption string
	// deferred are the pictures met inside text that spans cannot hold (a heading, an item, a cell); the block they
	// stood in is emitted first and they follow it as image blocks.
	deferred []*html.Node
}

// Convert turns an HTML body into blocks that pass the blocks schema, with a Problem per simplification. The problems
// carry a code and a message only; the caller adds the entry's key and line.
func Convert(htmlBody string, o ConvertOptions) ([]blocks.Block, []Problem) {
	c := &converter{o: o}
	ctx := &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"}
	nodes, err := html.ParseFragment(strings.NewReader(htmlBody), ctx)
	if err != nil {
		// The parser has limits of its own (a body nested over 512 elements). The text is kept as plain paragraphs.
		c.problem(CodeInvalidBlock, "the HTML could not be parsed ("+err.Error()+"); kept as plain paragraphs of its text")
		c.plainText(htmlBody)
		return c.out, c.probs
	}
	r := &run{}
	for _, n := range nodes {
		c.block(r, n, style{})
	}
	c.flush(r)
	return c.out, c.probs
}

// MarkdownToHTML renders CommonMark with GFM tables and autolinks. Raw HTML in the markdown is kept: Convert reads
// only text, links and a few elements from it, so nothing of it reaches a page as markup.
func MarkdownToHTML(md string) (string, error) {
	g := goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.Linkify),
		goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
	)
	var buf bytes.Buffer
	if err := g.Convert([]byte(md), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (c *converter) problem(code, msg string) {
	c.probs = append(c.probs, Problem{Code: code, Message: msg})
}

// blockElements are the elements that start and end a block of text. Any other element is inline.
var blockElements = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Aside: true, atom.Main: true,
	atom.Header: true, atom.Footer: true, atom.Nav: true, atom.Address: true, atom.Details: true, atom.Summary: true,
	atom.Dl: true, atom.Dt: true, atom.Dd: true, atom.Fieldset: true, atom.Legend: true, atom.Form: true,
	atom.Center: true, atom.Figure: true, atom.Figcaption: true, atom.Hgroup: true, atom.Menu: true,
	atom.Ul: true, atom.Ol: true, atom.Li: true, atom.Blockquote: true, atom.Pre: true, atom.Hr: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Table: true, atom.Caption: true, atom.Thead: true, atom.Tbody: true, atom.Tfoot: true, atom.Tr: true,
	atom.Td: true, atom.Th: true, atom.Body: true, atom.Html: true,
}

// skipped never shows: scripts and the like are dropped without a word.
var skipped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Head: true,
	atom.Title: true, atom.Meta: true, atom.Link: true,
}

// block reads one node in a place that can hold blocks. Inline content gathers in r, and a block flushes r first, so a
// picture or a list in the middle of a paragraph splits it.
func (c *converter) block(r *run, n *html.Node, st style) {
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
	case atom.Br:
		r.lineBreak()
	case atom.Img:
		c.flush(r)
		c.image(n)
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		c.flush(r)
		c.heading(n)
		c.drainImages()
	case atom.Ul, atom.Ol:
		c.flush(r)
		c.list(n)
		c.drainImages()
	case atom.Blockquote:
		c.flush(r)
		c.quote(n)
		c.drainImages()
	case atom.Pre:
		c.flush(r)
		c.code(n)
	case atom.Hr:
		c.flush(r)
		c.emit("divider", struct{}{}, "")
	case atom.Table:
		c.flush(r)
		c.table(n)
		c.drainImages()
	case atom.Figure:
		c.flush(r)
		c.figure(n)
	case atom.Iframe, atom.Video, atom.Embed, atom.Object:
		c.flush(r)
		c.embed(n)
	default:
		if blockElements[n.DataAtom] {
			c.flush(r)
			c.blockChildren(r, n, st)
			c.flush(r)
			return
		}
		c.blockChildren(r, n, c.elementStyle(n, st))
	}
}

// drainImages emits the pictures that were met in text, after the block that held it.
func (c *converter) drainImages() {
	imgs := c.deferred
	c.deferred = nil
	for _, n := range imgs {
		c.image(n)
	}
}

// rawContent are the elements whose content is never text of the page and which end with a closing tag. Void elements
// (meta, link) and head, which may have no end tag, are not here: skipping to an end tag that never comes would lose
// the rest of the body.
var rawContent = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Title: true,
}

// plainText is the way out when the HTML parser gives up: the tokenizer has no limit on depth, so the text of the
// body is read from it, one paragraph per block element.
func (c *converter) plainText(htmlBody string) {
	r := &run{}
	z := html.NewTokenizer(strings.NewReader(htmlBody))
	skip := atom.Atom(0) // the script, style or title element being passed over
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			c.flush(r)
			return
		case html.TextToken:
			if skip == 0 {
				r.text(string(z.Text()), style{})
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := z.TagName()
			a := atom.Lookup(name)
			switch {
			case skip != 0:
				if tt == html.EndTagToken && a == skip {
					skip = 0
				}
			case tt == html.StartTagToken && rawContent[a]:
				skip = a
			case a == atom.Br:
				r.lineBreak()
			case blockElements[a]:
				c.flush(r)
			}
		}
	}
}

func (c *converter) blockChildren(r *run, n *html.Node, st style) {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		c.block(r, ch, st)
	}
}

// flush turns what r gathered into a paragraph and empties r.
func (c *converter) flush(r *run) {
	spans := r.finish()
	*r = run{}
	c.paragraph(spans)
}

func (c *converter) paragraph(spans []blocks.Span) {
	if len(spans) == 0 {
		return
	}
	c.emit("paragraph", spansData{Spans: spans}, spansText(spans))
}

type spansData struct {
	Spans []blocks.Span `json:"spans"`
}

// emit stores a block. A block the schema refuses is reported and replaced by a paragraph of fallback, the text it
// had, so the words of the article survive.
func (c *converter) emit(typ string, data any, fallback string) {
	b, err := c.build(typ, data)
	if err == nil {
		if err = c.valid(b); err == nil {
			c.out = append(c.out, b)
			return
		}
	}
	c.problem(CodeInvalidBlock, fmt.Sprintf("%s block is not valid (%v); kept as a paragraph of its text", typ, err))
	if strings.TrimSpace(fallback) == "" {
		return
	}
	p, err := c.build("paragraph", spansData{Spans: []blocks.Span{{Text: fallback}}})
	if err == nil && c.valid(p) == nil {
		c.out = append(c.out, p)
	}
}

func (c *converter) valid(b blocks.Block) error {
	if c.o.Validate == nil {
		return nil
	}
	return c.o.Validate(b)
}

// build makes a block with a new id. HTML is not escaped in the data: it is JSON for a store, not for a page.
func (c *converter) build(typ string, data any) (blocks.Block, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(data); err != nil {
		return blocks.Block{}, err
	}
	return blocks.Block{ID: blocks.NewID(), Type: typ, Data: json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n"))}, nil
}

func (c *converter) heading(n *html.Node) {
	spans := c.inlineSpans(n, " ")
	if len(spans) == 0 {
		return
	}
	level := 4
	switch n.DataAtom {
	case atom.H1, atom.H2:
		level = 2
	case atom.H3:
		level = 3
	}
	if n.DataAtom == atom.H1 || n.DataAtom == atom.H5 || n.DataAtom == atom.H6 {
		c.problem(CodeHeadingChanged, fmt.Sprintf("%s became a level %d heading: %q", n.Data, level, short(spansText(spans))))
	}
	c.emit("heading", struct {
		Level int           `json:"level"`
		Spans []blocks.Span `json:"spans"`
	}{level, spans}, spansText(spans))
}

type listData struct {
	Style string     `json:"style"`
	Start int        `json:"start,omitempty"`
	Items []listItem `json:"items"`
}

type listItem struct {
	Spans []blocks.Span `json:"spans"`
}

func (c *converter) list(n *html.Node) {
	var items []listItem
	flattened := false
	c.listItems(n, &items, &flattened)
	if flattened {
		c.problem(CodeListFlattened, "a nested list was flattened into its parent list")
	}
	if len(items) == 0 {
		return
	}
	kind, first := "bullet", 1
	if n.DataAtom == atom.Ol {
		kind = "number"
		if s, ok := attr(n, "start"); ok {
			if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v >= 1 {
				first = v
			}
		}
	}
	// The schema holds 200 items; a longer list goes on in the next block, numbered on from where this one stopped.
	for i := 0; i < len(items); i += maxListItems {
		chunk := items[i:min(i+maxListItems, len(items))]
		d := listData{Style: kind, Items: chunk}
		if kind == "number" && first+i != 1 {
			d.Start = first + i
		}
		var texts []string
		for _, it := range chunk {
			texts = append(texts, spansText(it.Spans))
		}
		c.emit("list", d, strings.Join(texts, "\n"))
	}
}

// listItems appends the items of list to items. A list inside an item ends that item and goes on with its own items,
// so the one level the block has holds them all. Text and elements that stand in the list outside an li (invalid
// HTML, but old sites have it) make items of their own, a block element each.
func (c *converter) listItems(list *html.Node, items *[]listItem, flattened *bool) {
	var r *run
	end := func() {
		if r != nil {
			if spans := r.finish(); len(spans) > 0 {
				*items = append(*items, listItem{Spans: spans})
			}
		}
		r = &run{}
	}
	end()
	for ch := list.FirstChild; ch != nil; ch = ch.NextSibling {
		isElem := ch.Type == html.ElementNode
		switch {
		case isElem && (ch.DataAtom == atom.Ul || ch.DataAtom == atom.Ol):
			// A list straight inside a list is not valid HTML, and old sites do it all the time.
			end()
			*flattened = true
			c.listItems(ch, items, flattened)
		case isElem && ch.DataAtom == atom.Li:
			end()
			for in := ch.FirstChild; in != nil; in = in.NextSibling {
				if in.Type == html.ElementNode && (in.DataAtom == atom.Ul || in.DataAtom == atom.Ol) {
					end()
					*flattened = true
					c.listItems(in, items, flattened)
					continue
				}
				c.inline(r, in, style{}, " ")
			}
			end()
		case isElem && blockElements[ch.DataAtom]:
			end()
			c.inline(r, ch, style{}, " ")
			end()
		default:
			c.inline(r, ch, style{}, " ")
		}
	}
	end()
}

func (c *converter) quote(n *html.Node) {
	attribution := ""
	if a := attributionNode(n); a != nil {
		attribution = strings.TrimSpace(strings.TrimLeft(spansText(c.inlineSpans(a, " ")), "—–―- "))
		a.Parent.RemoveChild(a)
	}
	spans := c.inlineSpans(n, "\n")
	if len(spans) == 0 {
		return
	}
	d := struct {
		Spans       []blocks.Span `json:"spans"`
		Attribution string        `json:"attribution,omitempty"`
	}{spans, attribution}
	c.emit("quote", d, spansText(spans))
}

// attributionNode finds the footer or cite that names the source of a quote: a footer of the blockquote, or a cite or
// footer that ends it or ends its last block. A cite in the middle of the text is a title in a sentence and stays.
func attributionNode(n *html.Node) *html.Node {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && ch.DataAtom == atom.Footer {
			return ch
		}
	}
	last := lastMeaningful(n)
	if last == nil || last.Type != html.ElementNode {
		return nil
	}
	if last.DataAtom == atom.Cite {
		return last
	}
	if blockElements[last.DataAtom] {
		if l := lastMeaningful(last); l != nil && l.Type == html.ElementNode && (l.DataAtom == atom.Cite || l.DataAtom == atom.Footer) {
			return l
		}
	}
	return nil
}

// lastMeaningful is the last child of n that is not white space or a comment.
func lastMeaningful(n *html.Node) *html.Node {
	for ch := n.LastChild; ch != nil; ch = ch.PrevSibling {
		switch {
		case ch.Type == html.CommentNode:
		case ch.Type == html.TextNode && strings.TrimFunc(ch.Data, isHTMLSpace) == "":
		default:
			return ch
		}
	}
	return nil
}

var languageRe = regexp.MustCompile(`(?:^|\s)(?:language|lang)-([^\s]+)`)

func (c *converter) code(n *html.Node) {
	text := strings.ReplaceAll(preText(n), "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	lang := ""
	classes := []string{}
	if cls, ok := attr(n, "class"); ok {
		classes = append(classes, cls)
	}
	if code := findElement(n, atom.Code); code != nil {
		if cls, ok := attr(code, "class"); ok {
			classes = append(classes, cls)
		}
	}
	for _, cls := range classes {
		if m := languageRe.FindStringSubmatch(cls); m != nil && utf8.RuneCountInString(m[1]) <= maxLanguage {
			lang = m[1]
			break
		}
	}
	c.emit("code", struct {
		Text     string `json:"text"`
		Language string `json:"language,omitempty"`
	}{text, lang}, text)
}

// preText is the text of a pre element as written: markup inside is dropped, and white space stays.
func preText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			b.WriteString(n.Data)
		case n.Type == html.ElementNode && n.DataAtom == atom.Br:
			b.WriteByte('\n')
		case n.Type == html.ElementNode && skipped[n.DataAtom]:
		default:
			for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
				walk(ch)
			}
		}
	}
	walk(n)
	return b.String()
}

// findElement returns the first element below n (not n itself) with one of the tags, in document order.
func findElement(n *html.Node, tags ...atom.Atom) *html.Node {
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode {
			for _, t := range tags {
				if ch.DataAtom == t {
					return ch
				}
			}
		}
		if f := findElement(ch, tags...); f != nil {
			return f
		}
	}
	return nil
}

// figure reads a figure: its picture takes the figcaption as its caption. A figure with no picture is a plain block.
func (c *converter) figure(n *html.Node) {
	r := &run{}
	if findElement(n, atom.Img) == nil {
		c.blockChildren(r, n, style{})
		c.flush(r)
		return
	}
	if fc := findElement(n, atom.Figcaption); fc != nil {
		text := spansText(c.inlineSpans(fc, " "))
		fc.Parent.RemoveChild(fc)
		c.drainImages() // a picture inside the caption is a picture of its own, without a caption
		c.caption = text
	}
	c.blockChildren(r, n, style{})
	c.flush(r)
	c.drainImages()
	if c.caption != "" {
		// No picture took it (it sat inside something the figure could not hand it to): the words stay.
		c.paragraph([]blocks.Span{{Text: c.caption}})
	}
	c.caption = ""
}

type imageData struct {
	Image   imageRef `json:"image"`
	Caption string   `json:"caption,omitempty"`
}

type imageRef struct {
	ID  string `json:"id"`
	Alt string `json:"alt,omitempty"`
}

func (c *converter) image(n *html.Node) {
	caption := c.caption
	c.caption = ""
	if !c.imageBlock(n, caption) && caption != "" {
		// The picture is gone, its words are not.
		c.paragraph([]blocks.Span{{Text: caption}})
	}
}

// imageBlock imports the picture of n and emits its block; it reports whether the picture was taken.
func (c *converter) imageBlock(n *html.Node, caption string) bool {
	src, _ := attr(n, "src")
	if strings.TrimSpace(src) == "" {
		src, _ = attr(n, "data-src") // lazy loaders keep the address here
	}
	src = strings.TrimSpace(src)
	if src == "" {
		c.problem(CodeMediaFailed, "an image has no src and was dropped")
		return false
	}
	abs := src
	if u, ok := c.resolve(src); ok {
		abs = u.String()
	}
	alt, _ := attr(n, "alt")
	alt = strings.Join(strings.Fields(alt), " ")
	if utf8.RuneCountInString(alt) > maxAltRunes {
		alt = string([]rune(alt)[:maxAltRunes])
	}
	if c.o.Image == nil {
		c.problem(CodeMediaFailed, fmt.Sprintf("image %s was dropped: no media import here", short(abs)))
		return false
	}
	pid, err := c.o.Image(abs, alt)
	if err != nil {
		c.problem(CodeMediaFailed, fmt.Sprintf("image %s was dropped: %v", short(abs), err))
		return false
	}
	d := imageData{Image: imageRef{ID: pid, Alt: alt}}
	// A caption over the limit goes next to the picture as a paragraph, so the picture is not lost for its words.
	var rest string
	if utf8.RuneCountInString(caption) > maxCaption {
		rest, caption = caption, ""
	}
	d.Caption = caption
	fallback := alt
	if fallback == "" {
		fallback = caption
	}
	c.emit("image", d, fallback)
	if rest != "" {
		c.paragraph([]blocks.Span{{Text: rest}})
	}
	return true
}

func (c *converter) table(n *html.Node) {
	var rows []*html.Node
	var caption *html.Node
	var walk func(*html.Node)
	walk = func(p *html.Node) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			if ch.Type != html.ElementNode {
				continue
			}
			switch ch.DataAtom {
			case atom.Tr:
				rows = append(rows, ch)
			case atom.Caption:
				if caption == nil {
					caption = ch
				}
			case atom.Table:
				// A table inside a cell is text of that cell.
			default:
				walk(ch)
			}
		}
	}
	walk(n)
	c.problem(CodeTableFlattened, "a table was flattened into one paragraph per row")
	if caption != nil {
		c.paragraph(c.inlineSpans(caption, " "))
	}
	for _, tr := range rows {
		var row []blocks.Span
		for cell := tr.FirstChild; cell != nil; cell = cell.NextSibling {
			if cell.Type != html.ElementNode || (cell.DataAtom != atom.Td && cell.DataAtom != atom.Th) {
				continue
			}
			spans := c.inlineSpans(cell, " ")
			if len(spans) == 0 {
				continue
			}
			if len(row) > 0 {
				row = append(row, blocks.Span{Text: " · "})
			}
			row = append(row, spans...)
		}
		c.paragraph(mergeSpans(row))
	}
}

// embed turns an iframe, video, embed or object into a paragraph with a link to its source.
func (c *converter) embed(n *html.Node) {
	t, text, ok := c.embedLink(n)
	if !ok {
		return
	}
	r := &run{}
	r.text(text, style{link: t})
	c.paragraph(r.finish())
}

// embedLink finds the source of an embed and decides where its link goes. It reports the embed either way: a source
// that is not https is upgraded, and one that is missing leaves nothing to link.
func (c *converter) embedLink(n *html.Node) (linkTarget, string, bool) {
	var src string
	switch n.DataAtom {
	case atom.Object:
		src, _ = attr(n, "data")
	case atom.Video:
		if src, _ = attr(n, "src"); strings.TrimSpace(src) == "" {
			if s := findElement(n, atom.Source); s != nil {
				src, _ = attr(s, "src")
			}
		}
	default:
		src, _ = attr(n, "src")
	}
	src = strings.TrimSpace(src)
	if c.o.Base == nil && strings.HasPrefix(src, "//") {
		src = "https:" + src
	}
	u, ok := c.resolve(src)
	if !ok || src == "" {
		c.problem(CodeEmbedLink, fmt.Sprintf("%s was dropped: it has no usable source", n.Data))
		return linkTarget{}, "", false
	}
	if t, ok := c.bundleLink(u); ok && t.mediaRef != nil {
		c.problem(CodeEmbedLink, fmt.Sprintf("%s became a link to the file %s", n.Data, path.Base(u.Path)))
		return t, path.Base(u.Path), true
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "https"
		c.problem(CodeHTTPUpgraded, fmt.Sprintf("%s source %s was http and now is %s", n.Data, short(src), u.String()))
	case "https":
	default:
		c.problem(CodeEmbedLink, fmt.Sprintf("%s was dropped: %s is not an https source", n.Data, short(src)))
		return linkTarget{}, "", false
	}
	c.problem(CodeEmbedLink, fmt.Sprintf("%s became a link to %s", n.Data, u.String()))
	return linkTarget{href: u.String()}, u.String(), true
}

// short cuts a long text (a data URI, say) for a message.
func short(s string) string {
	if utf8.RuneCountInString(s) <= 80 {
		return s
	}
	return string([]rune(s)[:80]) + "…"
}
