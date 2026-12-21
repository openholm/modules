package transfer

import (
	"fmt"
	"io"
)

// The results of an item of an import or an export.
const (
	ResultCreated     = "created"
	ResultUpdated     = "updated"
	ResultUnchanged   = "unchanged" // a key imported before whose draft already is what the bundle gives: not written
	ResultSkipped     = "skipped"
	ResultFailed      = "failed"
	ResultWouldCreate = "would_create"
	ResultWouldUpdate = "would_update"
	ResultExported    = "exported" // an export: the entry is in the bundle
)

// Report is what an import or an export did. In a dry run Created and Updated count the items that would be created or
// updated; an export counts only Exported.
type Report struct {
	Created      int          `json:"created"`
	Updated      int          `json:"updated"`
	Unchanged    int          `json:"unchanged"` // keys imported before whose drafts the bundle would not change
	Skipped      int          `json:"skipped"`
	Failed       int          `json:"failed"`
	Exported     int          `json:"exported,omitempty"` // an export: the entries written to the bundle
	TermsCreated []string     `json:"termsCreated"`       // "<vocabulary>: <name>", new terms (or would be, in a dry run)
	Items        []ItemReport `json:"items"`              // one per bundle item, in the bundle's order
	Problems     []Problem    `json:"problems"`           // bundle-level: lines that are not items
}

// ItemReport is what an import or an export did with one item.
type ItemReport struct {
	Key      string    `json:"key"`
	Result   string    `json:"result"`            // created|updated|unchanged|skipped|failed|would_create|would_update|exported
	EntryID  string    `json:"entryId,omitempty"` // the entry written; "" for an item that was not
	Problems []Problem `json:"problems,omitempty"`
}

// count adds the result of an item to the totals.
func (r *Report) count(result string) {
	switch result {
	case ResultCreated, ResultWouldCreate:
		r.Created++
	case ResultUpdated, ResultWouldUpdate:
		r.Updated++
	case ResultUnchanged:
		r.Unchanged++
	case ResultSkipped:
		r.Skipped++
	case ResultFailed:
		r.Failed++
	case ResultExported:
		r.Exported++
	}
}

// Write prints the report of an import for the CLI: the totals, then the details (writeDetails). A dry run says
// "would create" and "would update": nothing was written, so the counts are what a run would do.
func (r Report) Write(w io.Writer, dry bool) {
	created, updated := "created", "updated"
	if dry {
		created, updated = "would create", "would update"
	}
	fmt.Fprintf(w, "%s %d · %s %d · unchanged %d · skipped %d · failed %d\n", created, r.Created, updated, r.Updated, r.Unchanged, r.Skipped, r.Failed)
	r.writeDetails(w)
}

// writeDetails prints a line per item that was not simply created, left unchanged or exported and a line per problem
// ("key: result [code] message"), then the bundle-level problems and the new terms.
func (r Report) writeDetails(w io.Writer) {
	for _, it := range r.Items {
		if len(it.Problems) == 0 {
			if it.Result != ResultCreated && it.Result != ResultExported && it.Result != ResultUnchanged {
				fmt.Fprintf(w, "%s: %s\n", it.Key, it.Result)
			}
			continue
		}
		for _, p := range it.Problems {
			fmt.Fprintf(w, "%s: %s [%s] %s\n", it.Key, it.Result, p.Code, p.Message)
		}
	}
	for _, p := range r.Problems {
		where := p.Key
		if p.Line > 0 {
			where = fmt.Sprintf("line %d", p.Line)
		}
		fmt.Fprintf(w, "%s: [%s] %s\n", where, p.Code, p.Message)
	}
	for _, t := range r.TermsCreated {
		fmt.Fprintf(w, "new term %s\n", t)
	}
}
