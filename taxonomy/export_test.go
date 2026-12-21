package taxonomy

import "io"

// SetStdout sends what the commands of m print to w.
func SetStdout(m *Module, w io.Writer) { m.stdout = w }

// TermsFieldNames lists the terms fields of a fields schema as "name=vocabulary".
func TermsFieldNames(schema string) []string {
	var out []string
	for _, f := range termsFields([]byte(schema)) {
		out = append(out, f.name+"="+f.vocabulary)
	}
	return out
}

// Loads counts the vocabulary loads of m's reads (open) so far.
func Loads(m *Module) int64 { return m.loads.Load() }
