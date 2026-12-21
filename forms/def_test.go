package forms

import (
	"slices"
	"strings"
	"testing"
)

// siteLocales are the languages of the test site.
var siteLocales = []string{"en", "uk"}

func ptr[T any](v T) *T { return &v }

// field is a valid text field with an English label.
func field(key string) Field {
	return Field{Key: key, Type: TypeText, Texts: map[string]FieldText{"en": {Label: "L " + key}}}
}

func valid() Form {
	return Form{
		Name: "Contact", Fields: []Field{field("name")}, NotifyEmails: []string{"me@example.com"},
		Texts: map[string]FormText{"en": {Button: "Send", Success: "Thanks"}},
	}
}

// pointers returns the pointers of ValidateForm's errors, sorted.
func pointers(errs []FieldError) []string {
	var out []string
	for _, e := range errs {
		out = append(out, e.Pointer)
	}
	slices.Sort(out)
	return out
}

func TestValidateFormRules(t *testing.T) {
	many := func(n int) []Field {
		var fs []Field
		for i := 0; i < n; i++ {
			fs = append(fs, field("f"+strings.Repeat("a", i/26+1)+string(rune('a'+i%26))))
		}
		return fs
	}
	opts := func(n int) []Option {
		var os []Option
		for i := 0; i < n; i++ {
			os = append(os, Option{ID: "o" + strings.Repeat("x", i/26) + string(rune('a'+i%26)), Labels: map[string]string{"en": "O"}})
		}
		return os
	}
	with := func(mut func(*Form)) Form {
		f := valid()
		mut(&f)
		return f
	}
	typed := func(typ string, mut func(*Field)) Form {
		return with(func(f *Form) {
			fl := field("x")
			fl.Type = typ
			mut(&fl)
			f.Fields = []Field{fl}
		})
	}
	cases := []struct {
		name string
		form Form
		want []string // pointers, sorted; nil means valid
	}{
		{"valid", valid(), nil},
		{"blank form", with(func(f *Form) { f.Fields = nil }), nil},
		{"empty name", with(func(f *Form) { f.Name = "  " }), []string{"/name"}},
		{"name 80", with(func(f *Form) { f.Name = strings.Repeat("я", 80) }), nil},
		{"name 81", with(func(f *Form) { f.Name = strings.Repeat("я", 81) }), []string{"/name"}},
		{"name with a line break", with(func(f *Form) { f.Name = "Contact\nus" }), []string{"/name"}},
		{"name with a tab", with(func(f *Form) { f.Name = "Contact\tus" }), []string{"/name"}},
		{"name with a line separator", with(func(f *Form) { f.Name = "Contact" + string(rune(0x2028)) + "us" }), []string{"/name"}},
		{"label with a control character", with(func(f *Form) { f.Fields[0].Texts["en"] = FieldText{Label: "Na\x00me"} }),
			[]string{"/fields/0/texts/en/label"}},
		{"option label with a line break", typed(TypeSelect, func(fl *Field) {
			fl.Options = []Option{{ID: "a", Labels: map[string]string{"en": "A\rB"}}}
		}), []string{"/fields/0/options/0/labels/en"}},
		{"key starts with digit", with(func(f *Form) { f.Fields[0].Key = "1a" }), []string{"/fields/0/key"}},
		{"key upper case", with(func(f *Form) { f.Fields[0].Key = "Name" }), []string{"/fields/0/key"}},
		{"key 40", with(func(f *Form) { f.Fields[0].Key = "a" + strings.Repeat("b", 39) }), nil},
		{"key 41", with(func(f *Form) { f.Fields[0].Key = "a" + strings.Repeat("b", 40) }), []string{"/fields/0/key"}},
		{"duplicate key", with(func(f *Form) { f.Fields = []Field{field("a"), field("a")} }), []string{"/fields/1/key"}},
		{"30 fields", with(func(f *Form) { f.Fields = many(30) }), nil},
		{"31 fields", with(func(f *Form) { f.Fields = many(31) }), []string{"/fields"}},
		{"unknown type", typed("file", func(*Field) {}), []string{"/fields/0/type"}},
		{"select without options", typed(TypeSelect, func(*Field) {}), []string{"/fields/0/options"}},
		{"select 30 options", typed(TypeSelect, func(fl *Field) { fl.Options = opts(30) }), nil},
		{"select 31 options", typed(TypeSelect, func(fl *Field) { fl.Options = opts(31) }), []string{"/fields/0/options"}},
		{"radio one option", typed(TypeRadio, func(fl *Field) { fl.Options = opts(1) }), nil},
		{"checkbox no options", typed(TypeCheckbox, func(*Field) {}), []string{"/fields/0/options"}},
		{"text with options", typed(TypeText, func(fl *Field) { fl.Options = opts(1) }), []string{"/fields/0/options"}},
		{"option label missing", typed(TypeSelect, func(fl *Field) {
			fl.Options = []Option{{ID: "a", Labels: map[string]string{"uk": "О"}}}
		}), []string{"/fields/0/options/0/labels/en"}},
		{"option id twice", typed(TypeSelect, func(fl *Field) {
			fl.Options = []Option{{ID: "a", Labels: map[string]string{"en": "A"}}, {ID: "a", Labels: map[string]string{"en": "B"}}}
		}), []string{"/fields/0/options/1/id"}},
		{"text max 500", typed(TypeText, func(fl *Field) { fl.MaxLength = ptr(500) }), nil},
		{"text max 501", typed(TypeText, func(fl *Field) { fl.MaxLength = ptr(501) }), []string{"/fields/0/maxLength"}},
		{"phone max 501", typed(TypePhone, func(fl *Field) { fl.MaxLength = ptr(501) }), []string{"/fields/0/maxLength"}},
		{"text max 0", typed(TypeText, func(fl *Field) { fl.MaxLength = ptr(0) }), []string{"/fields/0/maxLength"}},
		{"textarea max 10000", typed(TypeTextarea, func(fl *Field) { fl.MaxLength = ptr(10000) }), nil},
		{"textarea max 10001", typed(TypeTextarea, func(fl *Field) { fl.MaxLength = ptr(10001) }), []string{"/fields/0/maxLength"}},
		{"email max length", typed(TypeEmail, func(fl *Field) { fl.MaxLength = ptr(50) }), []string{"/fields/0/maxLength"}},
		{"number min above max", typed(TypeNumber, func(fl *Field) { fl.Min, fl.Max = ptr(5.0), ptr(1.0) }), []string{"/fields/0/max"}},
		{"number step 0", typed(TypeNumber, func(fl *Field) { fl.Step = ptr(0.0) }), []string{"/fields/0/step"}},
		{"number ok", typed(TypeNumber, func(fl *Field) { fl.Min, fl.Max, fl.Step = ptr(0.0), ptr(10.0), ptr(0.5) }), nil},
		{"text with min", typed(TypeText, func(fl *Field) { fl.Min = ptr(1.0) }), []string{"/fields/0/min"}},
		{"date ok", typed(TypeDate, func(fl *Field) { fl.MinDate, fl.MaxDate = "2026-01-01", "2026-12-31" }), nil},
		{"date bad", typed(TypeDate, func(fl *Field) { fl.MinDate = "01.01.2026" }), []string{"/fields/0/minDate"}},
		{"date reversed", typed(TypeDate, func(fl *Field) { fl.MinDate, fl.MaxDate = "2026-12-31", "2026-01-01" }), []string{"/fields/0/maxDate"}},
		{"text with date", typed(TypeText, func(fl *Field) { fl.MaxDate = "2026-01-01" }), []string{"/fields/0/maxDate"}},
		{"default label missing", with(func(f *Form) { f.Fields[0].Texts = map[string]FieldText{"uk": {Label: "Ім’я"}} }),
			[]string{"/fields/0/texts/en/label"}},
		{"help too long", with(func(f *Form) { f.Fields[0].Texts["en"] = FieldText{Label: "L", Help: strings.Repeat("a", 501)} }),
			[]string{"/fields/0/texts/en/help"}},
		{"no notify", with(func(f *Form) { f.NotifyEmails = nil }), nil},
		{"5 notify", with(func(f *Form) {
			f.NotifyEmails = []string{"a@x.io", "b@x.io", "c@x.io", "d@x.io", "e@x.io"}
		}), nil},
		{"6 notify", with(func(f *Form) {
			f.NotifyEmails = []string{"a@x.io", "b@x.io", "c@x.io", "d@x.io", "e@x.io", "f@x.io"}
		}), []string{"/notifyEmails"}},
		{"bad notify", with(func(f *Form) { f.NotifyEmails = []string{"me@example.com", "nope"} }), []string{"/notifyEmails/1"}},
		{"notify with name", with(func(f *Form) { f.NotifyEmails = []string{"Me <me@example.com>"} }), []string{"/notifyEmails/0"}},
		{"notify twice", with(func(f *Form) { f.NotifyEmails = []string{"me@example.com", "ME@example.com"} }), []string{"/notifyEmails/1"}},
		{"chat id", with(func(f *Form) { f.TelegramChatID = "-1001234567890" }), nil},
		{"channel", with(func(f *Form) { f.TelegramChatID = "@my_channel" }), nil},
		{"bad chat id", with(func(f *Form) { f.TelegramChatID = "my chat" }), []string{"/telegramChatId"}},
		{"form text for a foreign language", with(func(f *Form) { f.Texts["de"] = FormText{Button: "Senden"} }), []string{"/texts/de"}},
		{"form text for the site's second language", with(func(f *Form) { f.Texts["uk"] = FormText{Button: "Надіслати"} }), nil},
		{"field text for a foreign language", with(func(f *Form) { f.Fields[0].Texts["de"] = FieldText{Label: "Name"} }),
			[]string{"/fields/0/texts/de"}},
		{"option label for a foreign language", typed(TypeSelect, func(fl *Field) {
			fl.Options = []Option{{ID: "a", Labels: map[string]string{"en": "A", "de": "A"}}}
		}), []string{"/fields/0/options/0/labels/de"}},
		{"button too long", with(func(f *Form) { f.Texts["en"] = FormText{Button: strings.Repeat("a", 61)} }), []string{"/texts/en/button"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := pointers(ValidateForm(c.form, "en", siteLocales, nil))
			if !slices.Equal(got, c.want) {
				t.Errorf("errors at %v, want %v", got, c.want)
			}
		})
	}
}

func TestFieldMaxLen(t *testing.T) {
	for _, c := range []struct {
		f    Field
		want int
	}{
		{Field{Type: TypeText}, 200}, {Field{Type: TypePhone}, 200}, {Field{Type: TypeTextarea}, 3000},
		{Field{Type: TypeText, MaxLength: ptr(80)}, 80}, {Field{Type: TypeTextarea, MaxLength: ptr(5000)}, 5000}, {Field{Type: TypeEmail}, 0},
	} {
		if got := c.f.MaxLen(); got != c.want {
			t.Errorf("%s %v: MaxLen = %d, want %d", c.f.Type, c.f.MaxLength, got, c.want)
		}
	}
}

func TestKeyLockedAfterMessage(t *testing.T) {
	locked := map[string]bool{"budget": true}
	f := valid()
	f.Fields = []Field{field("name"), field("cost")}
	f.Fields[1].PrevKey = "budget"
	if got := pointers(ValidateForm(f, "en", siteLocales, locked)); !slices.Equal(got, []string{"/fields/1/key"}) {
		t.Errorf("renamed locked key: errors at %v, want /fields/1/key", got)
	}
	// Same rename while no message holds the key.
	if errs := ValidateForm(f, "en", siteLocales, nil); len(errs) != 0 {
		t.Errorf("rename without messages: %v", errs)
	}
	// The label may change, the key stays; a removed locked field is fine; a field added now may take any key.
	g := valid()
	g.Fields = []Field{field("budget"), field("extra")}
	g.Fields[0].PrevKey = "budget"
	g.Fields[0].Texts["en"] = FieldText{Label: "How much"}
	if errs := ValidateForm(g, "en", siteLocales, locked); len(errs) != 0 {
		t.Errorf("label change: %v", errs)
	}
	g.Fields = []Field{field("extra")}
	if errs := ValidateForm(g, "en", siteLocales, locked); len(errs) != 0 {
		t.Errorf("removed locked field: %v", errs)
	}
}
