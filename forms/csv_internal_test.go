package forms

import (
	"strings"
	"testing"
)

func TestGuardCell(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1":               "'=1+1",
		"@SUM(A1)":           "'@SUM(A1)",
		"\tx":                "'\tx",
		"\rx":                "'\rx",
		"+cmd|' /C calc'!A0": "'+cmd|' /C calc'!A0",
		"-2+3":               "'-2+3",
		"-HYPERLINK(\"x\")":  "'-HYPERLINK(\"x\")",
		"+380 50 123 45 67":  "+380 50 123 45 67",
		// Dashes or a slash after the first digit read as a sum: Excel would show the result instead of the number.
		"+38 (050) 123-45-67": "'+38 (050) 123-45-67",
		"+1-555-123-4567":     "'+1-555-123-4567",
		"-5-3":                "'-5-3",
		"+1/2":                "'+1/2",
		"+38 (050) 123 45 67": "+38 (050) 123 45 67",
		"-0.5":                "-0.5",
		"-5":                  "-5",
		"0.5":                 "0.5",
		"Hello":               "Hello",
		"":                    "",
		"Ім’я = value":        "Ім’я = value",
		// After a separator or a line break: a spreadsheet splitting on the other separator starts a cell there.
		"x;=1+1":                     "x;'=1+1",
		"a, @SUM(A1)":                "a, '@SUM(A1)",
		"x\n=HYPERLINK(\"u\")":       "x\n'=HYPERLINK(\"u\")",
		"Hi,\r\n- item":              "Hi,\r\n'- item",
		"a;\"=1":                     "a;\"'=1",
		"Call me, +380 50 123 45 67": "Call me, +380 50 123 45 67",
		"a; -5; b":                   "a; '-5; b",
		// A line break inside a formula is only white space: what follows the number counts too.
		"+1\n*HYPERLINK(\"u\")":   "'+1\n*HYPERLINK(\"u\")",
		"-1\n*cmd|' /C calc'!A0":  "'-1\n*cmd|' /C calc'!A0",
		"x;+1\n*HYPERLINK(\"u\")": "x;'+1\n*HYPERLINK(\"u\")",
		"=1;=2":                   "'=1;'=2",
	} {
		if got := guardCell(in); got != want {
			t.Errorf("guardCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFileSlug(t *testing.T) {
	for _, c := range []struct {
		name string
		id   int64
		want string
	}{
		{"Contact form", 1, "contact-form"},
		{"Заявка / Опт", 2, "заявка-опт"},
		{"  Order #2  ", 3, "order-2"},
		{"!!!", 7, "form-7"},
		{"", 8, "form-8"},
	} {
		if got := fileSlug(c.name, c.id); got != c.want {
			t.Errorf("fileSlug(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	if got := fileSlug(strings.Repeat("я", 60), 1); len([]rune(got)) != 40 {
		t.Errorf("long slug has %d runes, want 40", len([]rune(got)))
	}
}

func TestCSVColumns(t *testing.T) {
	a := Form{ID: 1, Fields: []Field{
		{Key: "name", Texts: map[string]FieldText{"en": {Label: "Name"}, "uk": {Label: "Ім’я"}}},
		{Key: "email", Texts: map[string]FieldText{"en": {Label: "E-mail"}}},
		{Key: "message", Texts: map[string]FieldText{"uk": {Label: "Повідомлення"}}},
	}}
	b := Form{ID: 2, Fields: []Field{
		{Key: "name", Texts: map[string]FieldText{"en": {Label: "Full name"}}},
		{Key: "phone", Texts: map[string]FieldText{"en": {Label: "Phone"}}},
	}}
	rows := [][]Value{
		// Newest first: the newest label of a key no form holds wins.
		{{Key: "name", Label: "Name", Value: "Ann"}, {Key: "company", Label: "Company", Value: "Acme"}},
		{{Key: "company", Label: "Firm", Value: "Old"}, {Key: "fax", Label: "", Value: "1"}},
	}
	got := csvColumns([]Form{a, b}, rows, "en")
	want := []column{
		{"name", "Name"}, {"email", "E-mail"}, {"message", "Повідомлення"}, {"phone", "Phone"},
		{"company", "Company"}, {"fax", "fax"},
	}
	if len(got) != len(want) {
		t.Fatalf("columns = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("column %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
