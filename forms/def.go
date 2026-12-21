package forms

import (
	"fmt"
	"maps"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"openholm.com/core/module"
)

// Field types.
const (
	TypeText     = "text"
	TypeEmail    = "email"
	TypePhone    = "phone"
	TypeTextarea = "textarea"
	TypeSelect   = "select"
	TypeRadio    = "radio"
	TypeCheckbox = "checkbox"
	TypeNumber   = "number"
	TypeDate     = "date"
)

var fieldTypes = []string{TypeText, TypeEmail, TypePhone, TypeTextarea, TypeSelect, TypeRadio, TypeCheckbox, TypeNumber, TypeDate}

// Limits of a form definition.
const (
	maxFields        = 30
	maxOptions       = 30
	maxNotify        = 5
	maxNameLen       = 80
	maxShortLen      = 500   // text and phone: largest max length
	maxLongLen       = 10000 // textarea: largest max length
	defaultShortLen  = 200
	defaultLongLen   = 3000
	maxLabelLen      = 200
	maxHelpLen       = 500
	maxButtonLen     = 60
	maxSuccessLen    = 1000
	dateLayout       = "2006-01-02"
	maxEmailLen      = 254
	maxTelegramIDLen = 64
)

var (
	keyRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	optionIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	// A chat id is a number (negative for groups) or a channel's @name.
	telegramRe = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,31})$`)
)

// FieldError is a refused value at a JSON pointer into the request body.
type FieldError = module.FieldError

// Option is one choice of a select, radio or checkbox field: a stable id and a label per locale.
type Option struct {
	ID     string            `json:"id"`
	Labels map[string]string `json:"labels"`
}

// FieldText is the words of a field in one locale.
type FieldText struct {
	Label       string `json:"label"`
	Help        string `json:"help,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

// Field is one input of a form. The structure is shared by every locale; only Texts and the option labels are per
// locale.
type Field struct {
	Key      string `json:"key" doc:"^[a-z][a-z0-9_]{0,39}$, unique in the form; fixed once a message holds it"`
	Type     string `json:"type" doc:"text, email, phone, textarea, select, radio, checkbox, number or date"`
	Required bool   `json:"required"`
	// MaxLength is for text, phone (default 200, at most 500) and textarea (default 3000, at most 10000).
	MaxLength *int `json:"maxLength,omitempty"`
	// Min, Max and Step are for number; MinDate and MaxDate (YYYY-MM-DD) for date.
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Step    *float64 `json:"step,omitempty"`
	MinDate string   `json:"minDate,omitempty"`
	MaxDate string   `json:"maxDate,omitempty"`
	// Options are for select, radio and checkbox (1-30) and for no other type.
	Options []Option             `json:"options,omitempty"`
	Texts   map[string]FieldText `json:"texts,omitempty"`
	// PrevKey is the key the editor loaded this field with (empty for a field added now). It is read on save only,
	// to refuse a new key for a field whose key a message holds; it is never stored.
	PrevKey string `json:"prevKey,omitempty" doc:"The key the field had when loaded; empty for a new field"`
}

// FormText is the button and success words of a form in one locale.
type FormText struct {
	Button  string `json:"button,omitempty"`
	Success string `json:"success,omitempty"`
}

// Form is a form definition. UpdatedAt is its version: a save carries the one it read.
type Form struct {
	ID, SiteID     int64
	Name           string
	Fields         []Field
	Texts          map[string]FormText
	NotifyEmails   []string
	TelegramChatID string
	CreatedAt      string
	UpdatedAt      string
}

// MaxLen is the longest value the field accepts: its MaxLength or the type's default; 0 for types without a
// length limit.
func (f Field) MaxLen() int {
	switch f.Type {
	case TypeText, TypePhone:
		if f.MaxLength != nil {
			return *f.MaxLength
		}
		return defaultShortLen
	case TypeTextarea:
		if f.MaxLength != nil {
			return *f.MaxLength
		}
		return defaultLongLen
	}
	return 0
}

func hasOptions(typ string) bool {
	return typ == TypeSelect || typ == TypeRadio || typ == TypeCheckbox
}

// ValidateForm checks a form definition and returns what is wrong, by JSON pointer into the form
// (/name, /fields/2/key, /notifyEmails/0). defaultLocale is the site's default language, the one whose texts
// are required; locales are all the site's languages (the default included): a text or label for another language is
// refused at its own pointer. locked holds the field keys that appear in a message: a field that had such a key (PrevKey)
// cannot be given another. A removed field and a changed label are fine.
func ValidateForm(f Form, defaultLocale string, locales []string, locked map[string]bool) []FieldError {
	var errs []FieldError
	bad := func(ptr, msg string, args ...any) {
		errs = append(errs, FieldError{Pointer: ptr, Message: fmt.Sprintf(msg, args...)})
	}

	if n := utf8.RuneCountInString(strings.TrimSpace(f.Name)); n < 1 || n > maxNameLen {
		bad("/name", "Name the form, up to %d characters", maxNameLen)
	} else if hasControl(f.Name) {
		bad("/name", msgControl)
	}
	if len(f.Fields) > maxFields {
		bad("/fields", "A form has at most %d fields", maxFields)
	}
	seen := map[string]bool{}
	for i, fl := range f.Fields {
		p := "/fields/" + strconv.Itoa(i)
		switch {
		case !keyRe.MatchString(fl.Key):
			bad(p+"/key", "Use a lowercase key of letters, digits and _, starting with a letter, up to 40 characters")
		case seen[fl.Key]:
			bad(p+"/key", "Another field has this key")
		}
		seen[fl.Key] = true
		if fl.PrevKey != "" && fl.PrevKey != fl.Key && locked[fl.PrevKey] {
			bad(p+"/key", "The key %q is fixed: a message already holds it", fl.PrevKey)
		}
		errs = append(errs, validateField(fl, p, defaultLocale, locales)...)
	}

	if len(f.NotifyEmails) > maxNotify {
		bad("/notifyEmails", "At most %d addresses", maxNotify)
	}
	mails := map[string]bool{}
	for i, a := range f.NotifyEmails {
		p := "/notifyEmails/" + strconv.Itoa(i)
		switch {
		case !validEmail(a):
			bad(p, "Enter a valid e-mail address")
		case mails[strings.ToLower(a)]:
			bad(p, "This address is listed twice")
		}
		mails[strings.ToLower(a)] = true
	}
	if id := f.TelegramChatID; id != "" && (len(id) > maxTelegramIDLen || !telegramRe.MatchString(id)) {
		bad("/telegramChatId", "Enter a chat id (a number) or a channel name starting with @")
	}
	for _, loc := range slices.Sorted(maps.Keys(f.Texts)) {
		t := f.Texts[loc]
		p := "/texts/" + loc
		if !slices.Contains(locales, loc) {
			bad(p, "The site has no language %q", loc)
			continue
		}
		if utf8.RuneCountInString(t.Button) > maxButtonLen {
			bad(p+"/button", "Up to %d characters", maxButtonLen)
		}
		if utf8.RuneCountInString(t.Success) > maxSuccessLen {
			bad(p+"/success", "Up to %d characters", maxSuccessLen)
		}
	}
	return errs
}

// validateField checks one field at pointer p: its type, limits, options and texts.
func validateField(fl Field, p, defaultLocale string, locales []string) []FieldError {
	var errs []FieldError
	bad := func(ptr, msg string, args ...any) {
		errs = append(errs, FieldError{Pointer: p + ptr, Message: fmt.Sprintf(msg, args...)})
	}
	if !slices.Contains(fieldTypes, fl.Type) {
		bad("/type", "Choose one of: %s", strings.Join(fieldTypes, ", "))
		return errs
	}

	if fl.MaxLength != nil {
		limit := maxShortLen
		switch fl.Type {
		case TypeTextarea:
			limit = maxLongLen
			fallthrough
		case TypeText, TypePhone:
			if *fl.MaxLength < 1 || *fl.MaxLength > limit {
				bad("/maxLength", "Between 1 and %d", limit)
			}
		default:
			bad("/maxLength", "A %s field has no length limit", fl.Type)
		}
	}
	if fl.Type != TypeNumber {
		for _, n := range []struct {
			name string
			set  bool
		}{{"min", fl.Min != nil}, {"max", fl.Max != nil}, {"step", fl.Step != nil}} {
			if n.set {
				bad("/"+n.name, "Only a number field has %s", n.name)
			}
		}
	} else {
		if fl.Min != nil && fl.Max != nil && *fl.Min > *fl.Max {
			bad("/max", "The largest value is below the smallest")
		}
		if fl.Step != nil && *fl.Step <= 0 {
			bad("/step", "The step must be above 0")
		}
	}
	if fl.Type != TypeDate {
		if fl.MinDate != "" {
			bad("/minDate", "Only a date field has a date limit")
		}
		if fl.MaxDate != "" {
			bad("/maxDate", "Only a date field has a date limit")
		}
	} else {
		lo, okLo := parseDate(fl.MinDate)
		hi, okHi := parseDate(fl.MaxDate)
		if !okLo {
			bad("/minDate", "Use a date like 2026-12-31")
		}
		if !okHi {
			bad("/maxDate", "Use a date like 2026-12-31")
		}
		if okLo && okHi && fl.MinDate != "" && fl.MaxDate != "" && lo.After(hi) {
			bad("/maxDate", "The latest date is before the earliest")
		}
	}

	switch n := len(fl.Options); {
	case !hasOptions(fl.Type) && n > 0:
		bad("/options", "A %s field has no options", fl.Type)
	case hasOptions(fl.Type) && (n < 1 || n > maxOptions):
		bad("/options", "Give 1 to %d options", maxOptions)
	}
	ids := map[string]bool{}
	for i, o := range fl.Options {
		op := "/options/" + strconv.Itoa(i)
		switch {
		case !optionIDRe.MatchString(o.ID):
			bad(op+"/id", "Use lowercase letters, digits, - and _, up to 40 characters")
		case ids[o.ID]:
			bad(op+"/id", "Another option has this id")
		}
		ids[o.ID] = true
		if strings.TrimSpace(o.Labels[defaultLocale]) == "" {
			bad(op+"/labels/"+defaultLocale, "Give the option a label in the site's main language")
		}
		for _, loc := range slices.Sorted(maps.Keys(o.Labels)) {
			l := o.Labels[loc]
			if !slices.Contains(locales, loc) {
				bad(op+"/labels/"+loc, "The site has no language %q", loc)
				continue
			}
			if utf8.RuneCountInString(l) > maxLabelLen {
				bad(op+"/labels/"+loc, "Up to %d characters", maxLabelLen)
			} else if hasControl(l) {
				bad(op+"/labels/"+loc, msgControl)
			}
		}
	}

	if strings.TrimSpace(fl.Texts[defaultLocale].Label) == "" {
		bad("/texts/"+defaultLocale+"/label", "Give the field a label in the site's main language")
	}
	for _, loc := range slices.Sorted(maps.Keys(fl.Texts)) {
		t := fl.Texts[loc]
		tp := "/texts/" + loc
		if !slices.Contains(locales, loc) {
			bad(tp, "The site has no language %q", loc)
			continue
		}
		if utf8.RuneCountInString(t.Label) > maxLabelLen {
			bad(tp+"/label", "Up to %d characters", maxLabelLen)
		} else if hasControl(t.Label) {
			bad(tp+"/label", msgControl)
		}
		if utf8.RuneCountInString(t.Help) > maxHelpLen {
			bad(tp+"/help", "Up to %d characters", maxHelpLen)
		}
		if utf8.RuneCountInString(t.Placeholder) > maxLabelLen {
			bad(tp+"/placeholder", "Up to %d characters", maxLabelLen)
		}
	}
	return errs
}

// msgControl refuses a name or label with a line break or another control character: it shows on one line in the
// admin, the notifications and the page.
const msgControl = "Keep it on one line, without control characters"

// hasControl reports whether s holds a control character or a line or paragraph separator.
func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	})
}

// parseDate reads a YYYY-MM-DD date; an empty one is fine (ok) with the zero time.
func parseDate(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, true
	}
	t, err := time.Parse(dateLayout, s)
	return t, err == nil
}

// validEmail accepts a bare address ("a@b.c"): no display name, no comment.
func validEmail(s string) bool {
	if s == "" || len(s) > maxEmailLen || strings.TrimSpace(s) != s {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(a.Address[strings.LastIndex(a.Address, "@"):], ".")
}
