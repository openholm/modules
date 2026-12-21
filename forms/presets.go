package forms

// Presets a new form starts from. Labels come in English and Ukrainian; any other site language gets the English
// words, to be translated in the editor.
const (
	PresetContact = "contact"
	PresetOrder   = "order"
	PresetBlank   = "blank"
)

// Presets lists the preset names.
var Presets = []string{PresetContact, PresetOrder, PresetBlank}

// words is a text in the languages the presets ship with.
type words map[string]string

func (w words) in(locale string) string {
	if s, ok := w[locale]; ok {
		return s
	}
	return w["en"]
}

var (
	buttonWords  = words{"en": "Send", "uk": "Надіслати"}
	successWords = words{"en": "Thanks! I’ll reply soon.", "uk": "Дякую! Скоро відповім."}
)

type presetField struct {
	key, typ string
	required bool
	label    words
	options  []presetOption
}

type presetOption struct {
	id    string
	label words
}

var presetFields = map[string][]presetField{
	PresetContact: {
		{key: "name", typ: TypeText, required: true, label: words{"en": "Name", "uk": "Ім’я"}},
		{key: "email", typ: TypeEmail, required: true, label: words{"en": "E-mail", "uk": "E-mail"}},
		{key: "message", typ: TypeTextarea, required: true, label: words{"en": "Message", "uk": "Повідомлення"}},
	},
	PresetOrder: {
		{key: "name", typ: TypeText, required: true, label: words{"en": "Name", "uk": "Ім’я"}},
		{key: "email", typ: TypeEmail, required: true, label: words{"en": "E-mail", "uk": "E-mail"}},
		{key: "budget", typ: TypeSelect, label: words{"en": "Budget", "uk": "Бюджет"}, options: []presetOption{
			{"small", words{"en": "Up to 1,000", "uk": "До 1000"}},
			{"medium", words{"en": "1,000 – 5,000", "uk": "1000 – 5000"}},
			{"large", words{"en": "Over 5,000", "uk": "Понад 5000"}},
			{"unsure", words{"en": "Not sure yet", "uk": "Ще не знаю"}},
		}},
		{key: "deadline", typ: TypeDate, label: words{"en": "Deadline", "uk": "Терміни"}},
		{key: "project", typ: TypeTextarea, required: true, label: words{"en": "About the project", "uk": "Про проєкт"}},
	},
	PresetBlank: nil,
}

// FromPreset builds the form a preset describes with the given name, texts in each of the site's locales. It
// returns false for an unknown preset.
func FromPreset(preset, name string, locales []string) (Form, bool) {
	fields, ok := presetFields[preset]
	if !ok {
		return Form{}, false
	}
	f := Form{Name: name, Fields: []Field{}, Texts: map[string]FormText{}, NotifyEmails: []string{}}
	for _, loc := range locales {
		f.Texts[loc] = FormText{Button: buttonWords.in(loc), Success: successWords.in(loc)}
	}
	for _, p := range fields {
		fl := Field{Key: p.key, Type: p.typ, Required: p.required, Texts: map[string]FieldText{}}
		for _, loc := range locales {
			fl.Texts[loc] = FieldText{Label: p.label.in(loc)}
		}
		for _, o := range p.options {
			opt := Option{ID: o.id, Labels: map[string]string{}}
			for _, loc := range locales {
				opt.Labels[loc] = o.label.in(loc)
			}
			fl.Options = append(fl.Options, opt)
		}
		f.Fields = append(f.Fields, fl)
	}
	return f, true
}
