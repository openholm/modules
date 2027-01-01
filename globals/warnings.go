package globals

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"

	"openholm.com/core/module"
	"openholm.com/core/site"
	"openholm.com/modules/blocks"
	"openholm.com/modules/content"
)

// warnings are the publish checklist's advice on the references of e's draft (content.WarningsFunc): one to no
// global block, or to one that is live in no language, shows nothing.
func (m *Module) warnings(ctx context.Context, s site.Site, typ string, e module.Entry) []module.FieldError {
	if typ == TypeName || len(e.Blocks) == 0 {
		return nil
	}
	var bs []blocks.Block
	if json.Unmarshal(e.Blocks, &bs) != nil {
		return nil
	}
	var out []module.FieldError
	for i, b := range bs {
		if b.Type != blocks.GlobalType {
			continue
		}
		var data struct {
			Doc string `json:"doc"`
		}
		if json.Unmarshal(b.Data, &data) != nil || data.Doc == "" {
			continue // the schema's problem
		}
		rows, err := m.docRows(ctx, s.ID, data.Doc)
		if err != nil {
			slog.ErrorContext(ctx, "globals: warnings", "doc", data.Doc, "err", err)
			continue
		}
		at := fmt.Sprintf("/blocks/%d/data/doc", i)
		if len(rows) == 0 {
			out = append(out, module.FieldError{Pointer: at, Message: "Global block not found", Kind: module.KindBrokenLink})
			continue
		}
		if !slices.ContainsFunc(rows, func(r docRow) bool { return r.live }) {
			out = append(out, module.FieldError{Pointer: at, Message: fmt.Sprintf("Global block «%s» is not published; it shows nothing", m.titleOf(rows, s.DefaultLocale)), Kind: module.KindBrokenLink})
		}
	}
	return out
}

// docRow is one language of a global block outside the trash.
type docRow struct {
	id, locale string
	fields     json.RawMessage
	live       bool
}

// docRows reads the languages of global block doc on site siteID outside the trash, by locale; none for no such
// global block (or a document of another type).
func (m *Module) docRows(ctx context.Context, siteID int64, doc string) ([]docRow, error) {
	rows, err := m.db.QueryContext(ctx,
		`SELECT id, locale, fields, status FROM content_entries
		 WHERE site_id = ? AND type = ? AND doc_id = ? AND trashed_at IS NULL ORDER BY locale`, siteID, TypeName, doc)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []docRow
	for rows.Next() {
		var r docRow
		var fields, status string
		if err := rows.Scan(&r.id, &r.locale, &fields, &status); err != nil {
			return nil, err
		}
		r.fields, r.live = json.RawMessage(fields), status == "published"
		out = append(out, r)
	}
	return out, rows.Err()
}

// titleOf is the draft title of the rows of a document: the default language's, else the first row's.
func (m *Module) titleOf(rows []docRow, defaultLocale string) string {
	pick := rows[0]
	for _, r := range rows {
		if r.locale == defaultLocale {
			pick = r
		}
	}
	title, _ := m.content.Describe(content.Entry{Type: TypeName, Fields: pick.fields})
	return title
}
