package forms

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"openholm.com/core/site"
	"openholm.com/core/theme"
)

// The CSV export of a folder: every message of the folder (and form), newest first, one column per field key.

const csvBOM = "\xEF\xBB\xBF"

type csvIn struct {
	Site   int64  `path:"site"`
	Folder string `query:"folder" enum:"inbox,archive,spam" default:"inbox" doc:"The folder to export"`
	Form   int64  `query:"form" doc:"Only messages of this form"`
	Sep    string `query:"sep" enum:"comma,semicolon" default:"comma" doc:"The separator: semicolon suits Excel with European regional settings"`
}

// column is one field column of the export: the field key and its header.
type column struct{ key, label string }

// csvMessage is one exported message.
type csvMessage struct {
	formID                   int64
	createdAt                time.Time
	locale, pagePath, reason string
	note                     string
	data                     []Value
}

// csvColumns are the field columns of an export: the fields of forms in their order, then the keys only older
// messages hold, in the order rows (newest first) meet them. A key shared by forms is one column, with the first
// form's label. A form's label is the one of locale, else of its first locale with one; a key no form holds takes the
// newest message's label; the key itself stands in for an empty label.
func csvColumns(forms []Form, rows [][]Value, locale string) []column {
	var cols []column
	seen := map[string]bool{}
	for _, f := range forms {
		for _, fl := range f.Fields {
			if seen[fl.Key] {
				continue
			}
			seen[fl.Key] = true
			label := strings.TrimSpace(fl.Texts[locale].Label)
			for _, loc := range slices.Sorted(maps.Keys(fl.Texts)) {
				if label != "" {
					break
				}
				label = strings.TrimSpace(fl.Texts[loc].Label)
			}
			cols = append(cols, column{fl.Key, cmp.Or(label, fl.Key)})
		}
	}
	for _, data := range rows {
		for _, v := range data {
			if seen[v.Key] {
				continue
			}
			seen[v.Key] = true
			cols = append(cols, column{v.Key, cmp.Or(strings.TrimSpace(v.Label), v.Key)})
		}
	}
	return cols
}

// plainNumber is a number or a phone number written with spaces: a sign before it makes neither a function call nor
// a sum (a dash or a slash after a digit would: "+1-555-123" reads as a subtraction), so it needs no guard.
var plainNumber = regexp.MustCompile(`^[+-]?[0-9][0-9 ().]*$`)

// cellBreaks are where a spreadsheet may start a cell inside a value: either separator and the line breaks. Excel
// honours a quote only at the start of a cell, so a file read with the other separator is split there.
const cellBreaks = ",;\t\n\r"

// guardCell keeps a spreadsheet from reading a cell as a formula (CSV injection). A leading apostrophe goes before
// =, @, a tab or a carriage return at the start, and before + or - unless the rest of the value is a plain number or
// phone number. The same goes inside the value after a separator or a line break (past spaces and quotes), where a
// spreadsheet that split the file on the other separator would start a cell.
func guardCell(s string) string {
	var b strings.Builder
	start, first := true, true // a cell may start here; and here is the start of the value
	for i := 0; i < len(s); i++ {
		c := s[i]
		if start && c != ' ' && c != '"' {
			if needsGuard(s[i:], first) {
				b.WriteByte('\'')
			}
			start, first = false, false
		}
		b.WriteByte(c)
		if strings.IndexByte(cellBreaks, c) >= 0 {
			start, first = true, false
		}
	}
	return b.String()
}

// needsGuard reports whether a cell starting with piece would be read as a formula; first is the start of the value,
// where a tab or a carriage return also counts.
func needsGuard(piece string, first bool) bool {
	switch piece[0] {
	case '=', '@':
		return true
	case '\t', '\r':
		return first
	case '+', '-':
		// The rest of the value, not the piece up to the next break: a line break inside a formula is white space.
		return !plainNumber.MatchString(piece)
	}
	return false
}

// fileSlug is a form name for a file name: lower-case letters and digits, other runs as one dash, at most 40
// characters; form-<id> when nothing is left.
func fileSlug(name string, id int64) string {
	var b []rune
	dash := false
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && len(b) > 0 {
				b = append(b, '-')
			}
			dash = false
			b = append(b, r)
		} else {
			dash = true
		}
	}
	if len(b) > 40 {
		b = []rune(strings.TrimRight(string(b[:40]), "-"))
	}
	if len(b) == 0 {
		return fmt.Sprintf("form-%d", id)
	}
	return string(b)
}

// csvExport is a whole export, read before anything is sent, so a failure is still an error answer.
type csvExport struct {
	name    string
	records [][]string
}

// exportCSV reads the messages of the folder (of form formID when not 0) of site st and lays them out as records.
// It marks nothing read.
func (m *Module) exportCSV(ctx context.Context, st site.Site, folder string, formID int64) (csvExport, error) {
	all, err := m.store.List(ctx, st.ID)
	if err != nil {
		return csvExport{}, err
	}
	q := `SELECT form_id, created_at, locale, page_path, spam_reason, note, data FROM forms_submissions
		WHERE site_id = ? AND ` + inFolder(folder)
	args := []any{st.ID}
	if formID != 0 {
		q += ` AND form_id = ?`
		args = append(args, formID)
	}
	q += ` ORDER BY created_at DESC, id DESC`
	res, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return csvExport{}, fmt.Errorf("forms: export: %w", err)
	}
	defer res.Close()
	var msgs []csvMessage
	used := map[int64]bool{}
	for res.Next() {
		var c csvMessage
		var at, raw string
		if err := res.Scan(&c.formID, &at, &c.locale, &c.pagePath, &c.reason, &c.note, &raw); err != nil {
			return csvExport{}, fmt.Errorf("forms: export: %w", err)
		}
		if c.createdAt, err = time.Parse(stampLayout, at); err != nil {
			return csvExport{}, fmt.Errorf("forms: export: message time %q: %w", at, err)
		}
		if c.data, err = decodeData(raw); err != nil {
			return csvExport{}, fmt.Errorf("forms: export: %w", err)
		}
		used[c.formID] = true
		msgs = append(msgs, c)
	}
	if err := res.Err(); err != nil {
		return csvExport{}, fmt.Errorf("forms: export: %w", err)
	}

	var scope []Form
	names := map[int64]string{}
	for _, f := range all {
		names[f.ID] = f.Name
		if f.ID == formID || formID == 0 && used[f.ID] {
			scope = append(scope, f)
		}
	}
	data := make([][]Value, len(msgs))
	for i, c := range msgs {
		data[i] = c.data
	}
	cols := csvColumns(scope, data, st.DefaultLocale)

	tz, _ := m.r.Setting(ctx, st.ID, "general.timeZone").(string)
	zone := theme.Location(tz)
	head := []string{"Date (" + zone.String() + ")", "Form", "Page", "Language"}
	if folder == FolderSpam {
		head = append(head, "Spam reason")
	}
	for _, c := range cols {
		head = append(head, c.label)
	}
	head = append(head, "Note")
	records := [][]string{head}
	origin := site.Origin(cmp.Or(st.PrimaryHost, st.Host), "")
	for _, c := range msgs {
		r := []string{theme.FormatDate(c.createdAt, timeLayout, zone), names[c.formID], origin + c.pagePath, c.locale}
		if folder == FolderSpam {
			r = append(r, c.reason)
		}
		vals := map[string]string{}
		for _, v := range c.data {
			vals[v.Key] = v.Value
		}
		for _, col := range cols {
			r = append(r, vals[col.key])
		}
		records = append(records, append(r, c.note))
	}

	what := "all-forms"
	if formID != 0 {
		what = fileSlug(names[formID], formID)
	}
	day := m.now().In(zone).Format("2006-01-02")
	return csvExport{name: fmt.Sprintf("%s-%s-%s-%s.csv", cmp.Or(st.PrimaryHost, st.Host), folder, what, day), records: records}, nil
}

// writeCSV writes records with the BOM Excel needs to read UTF-8 and CRLF line ends. Every cell is guarded and quoted,
// whatever the separator: a spreadsheet that splits on the other one (Excel with European settings splits on ";")
// still cannot cut a value into a cell of its own that starts a formula.
func writeCSV(w io.Writer, records [][]string, comma rune) error {
	bw := bufio.NewWriter(w)
	bw.WriteString(csvBOM)
	for _, r := range records {
		for i, cell := range r {
			if i > 0 {
				bw.WriteRune(comma)
			}
			bw.WriteByte('"')
			bw.WriteString(strings.ReplaceAll(guardCell(cell), `"`, `""`))
			bw.WriteByte('"')
		}
		bw.WriteString("\r\n")
	}
	return bw.Flush()
}
