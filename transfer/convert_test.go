package transfer

import (
	"errors"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"openholm.com/modules/blocks"
)

const testPID = "0123456789ab"

// testOptions is the baseline of the table: the old site is https, images upload as testPID, and every produced block
// goes through the real blocks schema, so a case that passes also stores.
func testOptions() ConvertOptions {
	base, _ := url.Parse("https://old.test/blog/post")
	bm := blocks.New()
	return ConvertOptions{
		Base: base,
		Image: func(src, alt string) (string, error) {
			if strings.Contains(src, "broken") {
				return "", errors.New("download failed")
			}
			return testPID, nil
		},
		Validate: func(b blocks.Block) error { return bm.Validate("default", []blocks.Block{b}) },
	}
}

// render shows a block as "type data" with the data as stored, so the table reads like the stored JSON.
func render(bs []blocks.Block) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Type+" "+string(b.Data))
	}
	return out
}

func TestConvert(t *testing.T) {
	longCode := strings.Repeat("x", 20001)
	var manyItems strings.Builder
	manyItems.WriteString("<ol start=\"5\">")
	for i := 0; i < 201; i++ {
		manyItems.WriteString("<li>i</li>")
	}
	manyItems.WriteString("</ol>")

	tests := []struct {
		name  string
		html  string
		opts  func(*ConvertOptions)
		want  []string
		codes []string
	}{
		{name: "paragraph", html: `<p>Hello world</p>`,
			want: []string{`paragraph {"spans":[{"text":"Hello world"}]}`}},
		{name: "loose text", html: `just text`,
			want: []string{`paragraph {"spans":[{"text":"just text"}]}`}},
		{name: "whole document", html: `<!DOCTYPE html><html><head><title>t</title></head><body><p>a</p></body></html>`,
			want: []string{`paragraph {"spans":[{"text":"a"}]}`}},
		{name: "image in a table cell follows the table", html: `<table><tr><td><img src="/x.png"> cell</td></tr></table>`,
			want:  []string{`paragraph {"spans":[{"text":"cell"}]}`, `image {"image":{"id":"` + testPID + `"}}`},
			codes: []string{CodeTableFlattened}},
		{name: "image in a list item follows the list", html: `<ul><li><img src="/x.png">item</li></ul>`,
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"item"}]}]}`, `image {"image":{"id":"` + testPID + `"}}`}},
		{name: "image in a heading follows the heading", html: `<h2><img src="/x.png">Title</h2>`,
			want: []string{`heading {"level":2,"spans":[{"text":"Title"}]}`, `image {"image":{"id":"` + testPID + `"}}`}},
		{name: "image in a quote follows the quote", html: `<blockquote><img src="/x.png">Q</blockquote>`,
			want: []string{`quote {"spans":[{"text":"Q"}]}`, `image {"image":{"id":"` + testPID + `"}}`}},
		{name: "failed image in a cell is reported", html: `<table><tr><td><img src="/broken.png">x</td></tr></table>`,
			want:  []string{`paragraph {"spans":[{"text":"x"}]}`},
			codes: []string{CodeTableFlattened, CodeMediaFailed}},
		{name: "figure with the picture in a table keeps its caption",
			html: `<figure><table><tr><td><img src="/x.png"></td></tr></table><figcaption>Cap</figcaption></figure>`,
			want: []string{`image {"image":{"id":"` + testPID + `"},"caption":"Cap"}`}, codes: []string{CodeTableFlattened}},
		{name: "figure with a failed picture keeps its caption",
			html:  `<figure><img src="/broken.png"><figcaption>Cap</figcaption></figure>`,
			want:  []string{`paragraph {"spans":[{"text":"Cap"}]}`},
			codes: []string{CodeMediaFailed}},
		{name: "stray content in a list becomes items", html: `<ul>loose text<li>a</li><div>in div</div><p>in p</p></ul>`,
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"loose text"}]},{"spans":[{"text":"a"}]},{"spans":[{"text":"in div"}]},{"spans":[{"text":"in p"}]}]}`}},
		{name: "cite in the middle stays text", html: `<blockquote><p>As <cite>Book</cite> says, hi</p></blockquote>`,
			want: []string{`quote {"spans":[{"text":"As Book says, hi"}]}`}},
		{name: "cite in the middle of the quote itself stays text", html: `<blockquote>As <cite>Book</cite> says</blockquote>`,
			want: []string{`quote {"spans":[{"text":"As Book says"}]}`}},
		{name: "trailing cite of the last paragraph is the attribution", html: `<blockquote><p>a</p><p>hi <cite>Author</cite></p></blockquote>`,
			want: []string{`quote {"spans":[{"text":"a\nhi"}],"attribution":"Author"}`}},
		{name: "deep body after a closed head", html: `<head><meta charset=x><link rel=a href=b><title>t</title></head>` + strings.Repeat("<div>", 600) + `<p>a</p>`,
			want:  []string{`paragraph {"spans":[{"text":"a"}]}`},
			codes: []string{CodeInvalidBlock}},
		{name: "deep body after a bare meta", html: `<meta charset=x>` + strings.Repeat("<div>", 600) + `<p>a</p>`,
			want:  []string{`paragraph {"spans":[{"text":"a"}]}`},
			codes: []string{CodeInvalidBlock}},
		{name: "deep body after a head with no end tag", html: `<head><meta charset=x>` + strings.Repeat("<div>", 600) + `<p>a</p>`,
			want:  []string{`paragraph {"spans":[{"text":"a"}]}`},
			codes: []string{CodeInvalidBlock}},
		{name: "a body too deep to parse is kept as text", html: strings.Repeat("<div>", 600) + `<p>a</p><p>b <b>c</b></p><script>x</script>` + strings.Repeat("</div>", 600),
			want:  []string{`paragraph {"spans":[{"text":"a"}]}`, `paragraph {"spans":[{"text":"b c"}]}`},
			codes: []string{CodeInvalidBlock}},
		{name: "empty paragraphs dropped", html: `<p></p><p>  </p><p><br></p><p>a</p>`,
			want: []string{`paragraph {"spans":[{"text":"a"}]}`}},
		{name: "whitespace collapses", html: "<p>  a \n\t b   <em> c </em>  d </p>",
			want: []string{`paragraph {"spans":[{"text":"a b "},{"text":"c ","marks":["em"]},{"text":"d"}]}`}},
		{name: "br is a newline", html: `<p>a<br>b <br> c</p>`,
			want: []string{`paragraph {"spans":[{"text":"a\nb\nc"}]}`}},
		{name: "headings", html: `<h2>a</h2><h3>b</h3><h4>c</h4>`,
			want: []string{
				`heading {"level":2,"spans":[{"text":"a"}]}`,
				`heading {"level":3,"spans":[{"text":"b"}]}`,
				`heading {"level":4,"spans":[{"text":"c"}]}`}},
		{name: "h1 h5 h6 clamp", html: `<h1>a</h1><h5>b</h5><h6>c</h6>`,
			want: []string{
				`heading {"level":2,"spans":[{"text":"a"}]}`,
				`heading {"level":4,"spans":[{"text":"b"}]}`,
				`heading {"level":4,"spans":[{"text":"c"}]}`},
			codes: []string{CodeHeadingChanged, CodeHeadingChanged, CodeHeadingChanged}},
		{name: "empty heading dropped", html: `<h2> </h2>`},
		{name: "bullet list", html: `<ul><li>a</li><li><b>b</b> c</li></ul>`,
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"a"}]},{"spans":[{"text":"b","marks":["strong"]},{"text":" c"}]}]}`}},
		{name: "numbered list", html: `<ol><li>a</li></ol>`,
			want: []string{`list {"style":"number","items":[{"spans":[{"text":"a"}]}]}`}},
		{name: "ol start", html: `<ol start="3"><li>a</li></ol>`,
			want: []string{`list {"style":"number","start":3,"items":[{"spans":[{"text":"a"}]}]}`}},
		{name: "ol start 1 is the default", html: `<ol start="1"><li>a</li></ol>`,
			want: []string{`list {"style":"number","items":[{"spans":[{"text":"a"}]}]}`}},
		{name: "ul ignores start", html: `<ul start="3"><li>a</li></ul>`,
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"a"}]}]}`}},
		{name: "nested list flattens", html: `<ul><li>a<ul><li>b</li><li>c<ol><li>d</li></ol></li></ul></li><li>e</li></ul>`,
			want:  []string{`list {"style":"bullet","items":[{"spans":[{"text":"a"}]},{"spans":[{"text":"b"}]},{"spans":[{"text":"c"}]},{"spans":[{"text":"d"}]},{"spans":[{"text":"e"}]}]}`},
			codes: []string{CodeListFlattened}},
		{name: "paragraph inside item stays inline", html: `<ul><li><p>a</p><p>b</p></li></ul>`,
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"a b"}]}]}`}},
		{name: "empty items dropped", html: `<ul><li></li><li>a</li></ul><ul><li> </li></ul>`,
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"a"}]}]}`}},
		{name: "long list splits", html: manyItems.String(),
			want: []string{
				`list {"style":"number","start":5,"items":[` + strings.TrimSuffix(strings.Repeat(`{"spans":[{"text":"i"}]},`, 200), ",") + `]}`,
				`list {"style":"number","start":205,"items":[{"spans":[{"text":"i"}]}]}`}},
		{name: "quote", html: `<blockquote><p>wise</p></blockquote>`,
			want: []string{`quote {"spans":[{"text":"wise"}]}`}},
		{name: "quote with footer", html: `<blockquote><p>wise</p><footer>— Someone</footer></blockquote>`,
			want: []string{`quote {"spans":[{"text":"wise"}],"attribution":"Someone"}`}},
		{name: "quote with cite", html: `<blockquote>wise <cite>Someone Else</cite></blockquote>`,
			want: []string{`quote {"spans":[{"text":"wise"}],"attribution":"Someone Else"}`}},
		{name: "quote paragraphs", html: `<blockquote><p>a</p><p>b</p></blockquote>`,
			want: []string{`quote {"spans":[{"text":"a\nb"}]}`}},
		{name: "pre code language", html: "<pre><code class=\"language-go\">fmt.Println(1)\n</code></pre>",
			want: []string{`code {"text":"fmt.Println(1)","language":"go"}`}},
		{name: "pre plain keeps layout", html: "<pre>a\n  b\n</pre>",
			want: []string{`code {"text":"a\n  b"}`}},
		{name: "pre drops markup", html: "<pre><code>a <b>b</b></code></pre>",
			want: []string{`code {"text":"a b"}`}},
		{name: "hr", html: `<hr>`, want: []string{`divider {}`}},
		{name: "image", html: `<img src="/a.png" alt="A cat">`,
			want: []string{`image {"image":{"id":"` + testPID + `","alt":"A cat"}}`}},
		{name: "image without alt", html: `<img src="a.png">`,
			want: []string{`image {"image":{"id":"` + testPID + `"}}`}},
		{name: "figure caption", html: `<figure><img src="a.png" alt="A"><figcaption>Cap <i>tion</i></figcaption></figure>`,
			want: []string{`image {"image":{"id":"` + testPID + `","alt":"A"},"caption":"Cap tion"}`}},
		{name: "long caption follows as paragraph",
			html: `<figure><img src="a.png"><figcaption>` + strings.Repeat("c", 301) + `</figcaption></figure>`,
			want: []string{
				`image {"image":{"id":"` + testPID + `"}}`,
				`paragraph {"spans":[{"text":"` + strings.Repeat("c", 301) + `"}]}`}},
		{name: "img splits paragraph", html: `<p>text <img src="/a.png"> more</p>`,
			want: []string{
				`paragraph {"spans":[{"text":"text"}]}`,
				`image {"image":{"id":"` + testPID + `"}}`,
				`paragraph {"spans":[{"text":"more"}]}`}},
		{name: "linked image keeps the picture", html: `<p><a href="/x"><img src="/a.png"></a></p>`,
			want: []string{`image {"image":{"id":"` + testPID + `"}}`}},
		{name: "image resolves against base", html: `<img src="pic.png">`,
			opts: func(o *ConvertOptions) {
				o.Image = func(src, alt string) (string, error) {
					if src != "https://old.test/blog/pic.png" {
						return "", errors.New("got " + src)
					}
					return testPID, nil
				}
			},
			want: []string{`image {"image":{"id":"` + testPID + `"}}`}},
		{name: "image failure drops it", html: `<p>a</p><img src="/broken.png"><p>b</p>`,
			want: []string{
				`paragraph {"spans":[{"text":"a"}]}`,
				`paragraph {"spans":[{"text":"b"}]}`},
			codes: []string{CodeMediaFailed}},
		{name: "nil Image callback drops the image", html: `<img src="/a.png">`,
			opts:  func(o *ConvertOptions) { o.Image = nil },
			codes: []string{CodeMediaFailed}},
		{name: "table", html: `<table><thead><tr><th>h1</th><th>h2</th></tr></thead><tbody><tr><td>a</td><td><b>b</b></td></tr></tbody></table>`,
			want: []string{
				`paragraph {"spans":[{"text":"h1 · h2"}]}`,
				`paragraph {"spans":[{"text":"a · "},{"text":"b","marks":["strong"]}]}`},
			codes: []string{CodeTableFlattened}},
		{name: "table skips empty cells and rows", html: `<table><tr><td>a</td><td></td><td>c</td></tr><tr><td></td></tr></table>`,
			want:  []string{`paragraph {"spans":[{"text":"a · c"}]}`},
			codes: []string{CodeTableFlattened}},
		{name: "youtube iframe", html: `<iframe src="https://www.youtube.com/embed/abc" width="560"></iframe>`,
			want: []string{
				`paragraph {"spans":[{"text":"https://www.youtube.com/embed/abc","href":"https://www.youtube.com/embed/abc"}]}`},
			codes: []string{CodeEmbedLink}},
		{name: "protocol relative iframe", html: `<iframe src="//player.vimeo.com/video/1"></iframe>`,
			want: []string{
				`paragraph {"spans":[{"text":"https://player.vimeo.com/video/1","href":"https://player.vimeo.com/video/1"}]}`},
			codes: []string{CodeEmbedLink}},
		{name: "video source", html: `<video controls><source src="https://cdn.test/v.mp4" type="video/mp4"></video>`,
			want: []string{
				`paragraph {"spans":[{"text":"https://cdn.test/v.mp4","href":"https://cdn.test/v.mp4"}]}`},
			codes: []string{CodeEmbedLink}},
		{name: "iframe with no source", html: `<p>a</p><iframe></iframe>`,
			want:  []string{`paragraph {"spans":[{"text":"a"}]}`},
			codes: []string{CodeEmbedLink}},
		{name: "script and style dropped silently", html: `<script>alert(1)</script><style>p{}</style><p>a</p><noscript>x</noscript>`,
			want: []string{`paragraph {"spans":[{"text":"a"}]}`}},
		{name: "unknown elements are text", html: `<div><span>a</span> <section>b</section></div>`,
			want: []string{
				`paragraph {"spans":[{"text":"a"}]}`,
				`paragraph {"spans":[{"text":"b"}]}`}},
		{name: "marks", html: `<p><b>a</b><strong>b</strong> <i>c</i><em><code>d</code></em><b><i>e</i></b></p>`,
			want: []string{`paragraph {"spans":[{"text":"ab","marks":["strong"]},{"text":" "},{"text":"c","marks":["em"]},{"text":"d","marks":["em","code"]},{"text":"e","marks":["strong","em"]}]}`}},
		{name: "http link upgraded", html: `<p><b>a</b> <a href="http://x.test/">x</a></p>`,
			want:  []string{`paragraph {"spans":[{"text":"a","marks":["strong"]},{"text":" "},{"text":"x","href":"https://x.test/"}]}`},
			codes: []string{CodeHTTPUpgraded}},
		{name: "https mailto and root links", html: `<p><a href="https://x.test/a">a</a> <a href="mailto:me@x.test">m</a> <a href="/about">r</a></p>`,
			opts: func(o *ConvertOptions) { o.Base = nil },
			want: []string{`paragraph {"spans":[{"text":"a","href":"https://x.test/a"},{"text":" "},{"text":"m","href":"mailto:me@x.test"},{"text":" "},{"text":"r","href":"/about"}]}`}},
		{name: "relative link becomes an absolute old-site link", html: `<p><a href="../about">a</a></p>`,
			want: []string{`paragraph {"spans":[{"text":"a","href":"https://old.test/about"}]}`}},
		{name: "other schemes are plain text", html: `<p><a href="javascript:alert(1)">a</a> <a href="tel:123">b</a> <a href="#top">c</a> <a>d</a></p>`,
			want: []string{`paragraph {"spans":[{"text":"a b c d"}]}`}},
		{name: "doc link", html: `<p>see <a href="/blog/other">that</a></p>`,
			opts: func(o *ConvertOptions) {
				o.Link = func(abs string) (Link, bool) {
					if abs == "https://old.test/blog/other" {
						return Link{Kind: "doc", Type: "post", Doc: "doc1"}, true
					}
					return Link{}, false
				}
			},
			want: []string{`paragraph {"spans":[{"text":"see "},{"text":"that","docref":{"type":"post","doc":"doc1"}}]}`}},
		{name: "media link", html: `<p><a href="/files/a.pdf">pdf</a></p>`,
			opts: func(o *ConvertOptions) {
				o.Link = func(abs string) (Link, bool) {
					if abs == "https://old.test/files/a.pdf" {
						return Link{Kind: "media", PID: testPID}, true
					}
					return Link{}, false
				}
			},
			want: []string{`paragraph {"spans":[{"text":"pdf","mediaref":{"id":"` + testPID + `"}}]}`}},
		{name: "link lookup ignores the fragment", html: `<p><a href="/blog/other#part">that</a></p>`,
			opts: func(o *ConvertOptions) {
				o.Link = func(abs string) (Link, bool) {
					if abs == "https://old.test/blog/other" {
						return Link{Kind: "doc", Type: "post", Doc: "doc1"}, true
					}
					return Link{}, false
				}
			},
			want: []string{`paragraph {"spans":[{"text":"that","docref":{"type":"post","doc":"doc1"}}]}`}},
		{name: "link keeps marks", html: `<p><a href="https://x.test/"><b>a</b> b</a></p>`,
			want: []string{`paragraph {"spans":[{"text":"a","marks":["strong"],"href":"https://x.test/"},{"text":" b","href":"https://x.test/"}]}`}},
		{name: "invalid block becomes a paragraph", html: `<pre>` + longCode + `</pre>`,
			want:  []string{`paragraph {"spans":[{"text":"` + longCode + `"}]}`},
			codes: []string{CodeInvalidBlock}},
		{name: "invalid docref falls back to plain text", html: `<p>a <a href="/x">b</a></p>`,
			opts: func(o *ConvertOptions) {
				o.Link = func(abs string) (Link, bool) {
					return Link{Kind: "doc", Type: "post", Doc: strings.Repeat("d", 101)}, true
				}
			},
			want:  []string{`paragraph {"spans":[{"text":"a b"}]}`},
			codes: []string{CodeInvalidBlock}},
		{name: "nil Validate skips the check", html: `<pre>` + longCode + `</pre>`,
			opts: func(o *ConvertOptions) { o.Validate = nil },
			want: []string{`code {"text":"` + longCode + `"}`}},
		{name: "no-break space only blocks are dropped",
			html: "<p>&nbsp;</p><p> &nbsp; <br>&nbsp;</p><h2>&nbsp;</h2><ul><li>&nbsp;</li><li>a</li></ul><blockquote>&nbsp;</blockquote><p><b>\u00a0</b></p>",
			want: []string{`list {"style":"bullet","items":[{"spans":[{"text":"a"}]}]}`}},
		{name: "no-break spaces inside text stay", html: "<p>10&nbsp;km</p>",
			want: []string{"paragraph {\"spans\":[{\"text\":\"10\u00a0km\"}]}"}},
		{name: "upper-case mailto is kept", html: `<p>write <a href="MAILTO:me@x.test">me</a></p>`,
			want: []string{`paragraph {"spans":[{"text":"write "},{"text":"me","href":"mailto:me@x.test"}]}`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := testOptions()
			if tc.opts != nil {
				tc.opts(&o)
			}
			got, probs := Convert(tc.html, o)
			if !reflect.DeepEqual(render(got), tc.want) {
				t.Errorf("blocks:\n got %q\nwant %q", render(got), tc.want)
			}
			if !reflect.DeepEqual(codes(probs), tc.codes) {
				t.Errorf("codes: got %v, want %v (%+v)", codes(probs), tc.codes, probs)
			}
			for _, p := range probs {
				if p.Message == "" || p.Key != "" || p.Line != 0 {
					t.Errorf("problem %+v: want a message and no key or line", p)
				}
			}
		})
	}
}

var blockIDRe = regexp.MustCompile(`^[a-z0-9]{6,32}$`)

func TestConvertIDs(t *testing.T) {
	bs, _ := Convert(`<p>a</p><h2>b</h2><hr><ul><li>c</li></ul>`, testOptions())
	if len(bs) != 4 {
		t.Fatalf("got %d blocks", len(bs))
	}
	seen := map[string]bool{}
	for _, b := range bs {
		if !blockIDRe.MatchString(b.ID) || seen[b.ID] {
			t.Errorf("block %s: id %q is invalid or repeated", b.Type, b.ID)
		}
		seen[b.ID] = true
	}
}

func TestConvertEmpty(t *testing.T) {
	for _, in := range []string{"", "   ", "<!-- c -->", "<p></p>"} {
		bs, probs := Convert(in, testOptions())
		if len(bs) != 0 || len(probs) != 0 {
			t.Errorf("%q: got %v %v", in, bs, probs)
		}
	}
}

func TestMarkdownToHTML(t *testing.T) {
	md := "# Title\n\n- one\n- two\n\n```go\nfmt.Println(1)\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nsee https://x.test/ now\n"
	got, err := MarkdownToHTML(md)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<h1>Title</h1>",
		"<ul>\n<li>one</li>\n<li>two</li>\n</ul>",
		`<pre><code class="language-go">fmt.Println(1)`,
		"<table>",
		"<td>1</td>",
		`<a href="https://x.test/">https://x.test/</a>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// TestMarkdownConvert runs the whole path an old article takes: markdown, HTML, blocks.
func TestMarkdownConvert(t *testing.T) {
	html, err := MarkdownToHTML("# Title\n\n- one\n- two\n\n```go\nx := 1\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n")
	if err != nil {
		t.Fatal(err)
	}
	got, probs := Convert(html, testOptions())
	want := []string{
		`heading {"level":2,"spans":[{"text":"Title"}]}`,
		`list {"style":"bullet","items":[{"spans":[{"text":"one"}]},{"spans":[{"text":"two"}]}]}`,
		`code {"text":"x := 1","language":"go"}`,
		`paragraph {"spans":[{"text":"a · b"}]}`,
		`paragraph {"spans":[{"text":"1 · 2"}]}`,
	}
	if !reflect.DeepEqual(render(got), want) {
		t.Errorf("blocks:\n got %q\nwant %q", render(got), want)
	}
	if !reflect.DeepEqual(codes(probs), []string{CodeHeadingChanged, CodeTableFlattened}) {
		t.Errorf("codes: %v", codes(probs))
	}
}
