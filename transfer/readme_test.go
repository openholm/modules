package transfer

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// jsonBlock is a ```json block of the README.
var jsonBlock = regexp.MustCompile("(?s)```json\n(.*?)```")

// TestReadmeExamples reads the entry examples of the README as one bundle: each must be a valid line, and every
// type of the README's promise (author, post, translation, page) must be there.
func TestReadmeExamples(t *testing.T) {
	src, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var lines [][]byte
	for _, m := range jsonBlock.FindAllSubmatch(src, -1) {
		if !bytes.HasPrefix(m[1], []byte(`{"key"`)) {
			continue
		}
		var buf bytes.Buffer
		if err := json.Compact(&buf, m[1]); err != nil {
			t.Fatalf("example is not JSON: %v\n%s", err, m[1])
		}
		lines = append(lines, buf.Bytes())
	}
	b, problems, err := ReadBundle(fstest.MapFS{
		"bundle.json":   {Data: []byte(`{"format": "openholm-bundle", "version": 1, "site": "https://old.example.com"}`)},
		"entries.jsonl": {Data: bytes.Join(lines, []byte("\n"))},
	})
	if err != nil || len(problems) > 0 {
		t.Fatalf("ReadBundle: %v %+v", err, problems)
	}
	var author, post, translation, page bool
	for _, it := range b.Items {
		switch {
		case it.Type == "blog.author":
			author = true
		case it.Type == "blog.post" && it.TranslationOf == "" && it.HTML != nil:
			post = true
		case it.Type == "blog.post" && it.TranslationOf != "" && it.Markdown != nil:
			translation = true
		case it.Type == "pages.page" && len(it.Blocks) > 0:
			page = true
		}
	}
	if !author || !post || !translation || !page {
		t.Errorf("examples: author %v, post %v, translation %v, page %v", author, post, translation, page)
	}
}

// codeConsts reads the Code* constants of problems.go: name -> value.
func codeConsts(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "problems.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && strings.HasPrefix(n.Name, "Code") {
					v, _ := strconv.Unquote(lit.Value)
					out[n.Name] = v
				}
			}
		}
	}
	return out
}

// TestProblemCodes keeps the codes, the README's table of them and the code that reports them in step: every code is
// in the table, every row of the table is a code, and every code is reported somewhere.
func TestProblemCodes(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, ok := bytes.Cut(readme, []byte("### Problem codes"))
	if !ok {
		t.Fatal("the README has no section of problem codes")
	}
	table, _, _ = bytes.Cut(table, []byte("\n## "))
	rows := map[string]bool{}
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\|").FindAllSubmatch(table, -1) {
		rows[string(m[1])] = true
	}
	var src strings.Builder
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "problems.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	codes := codeConsts(t)
	values := map[string]bool{}
	for name, v := range codes {
		values[v] = true
		if !rows[v] {
			t.Errorf("%s (%q) is not in the README's table of codes", name, v)
		}
		if !regexp.MustCompile(`\b` + name + `\b`).MatchString(src.String()) {
			t.Errorf("%s (%q) is reported nowhere", name, v)
		}
	}
	for row := range rows {
		if !values[row] {
			t.Errorf("the README lists %q, which is no code", row)
		}
	}
}

// TestCommandsToolNamesEveryMember: an agent writes a bundle from the description of transfer_commands, so it names
// every member of an entry.
func TestCommandsToolNamesEveryMember(t *testing.T) {
	ty := reflect.TypeOf(rawItem{})
	for i := range ty.NumField() {
		name := strings.Split(ty.Field(i).Tag.Get("json"), ",")[0]
		if !regexp.MustCompile(`\b` + name + `\b`).MatchString(commandsToolDescription) {
			t.Errorf("the description of transfer_commands does not name %q", name)
		}
	}
}
