package globals

import (
	"context"
	"encoding/json"
	"fmt"

	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

// guarded is the content collection of the global blocks with two refusals of its own.
type guarded struct {
	module.Collection
	m *Module
}

// Create refuses a global block that holds a reference to a global block.
func (g guarded) Create(ctx context.Context, in module.SaveInput) (module.Entry, error) {
	if err := nested(in.Blocks); err != nil {
		return module.Entry{}, err
	}
	return g.Collection.Create(ctx, in)
}

// Update refuses a global block that holds a reference to a global block.
func (g guarded) Update(ctx context.Context, id string, in module.SaveInput) (module.Entry, error) {
	if err := nested(in.Blocks); err != nil {
		return module.Entry{}, err
	}
	return g.Collection.Update(ctx, id, in)
}

// Delete refuses to trash the default language's row (or the last row) of a global block that entries outside the
// trash show; another language may go: its pages show the default language's blocks.
func (g guarded) Delete(ctx context.Context, siteID int64, id, version string, by int64) (string, error) {
	other, err := g.otherLanguage(ctx, siteID, id)
	if err != nil {
		return "", err
	}
	if !other {
		if err := g.inUse(ctx, siteID, id); err != nil {
			return "", err
		}
	}
	return g.Collection.Delete(ctx, siteID, id, version, by)
}

// otherLanguage reports whether entry id is a row of its global block outside the site's default language while other
// rows remain; false for an entry that is not there (left to the collection's own answer).
func (g guarded) otherLanguage(ctx context.Context, siteID int64, id string) (bool, error) {
	e, err := g.Collection.Get(ctx, siteID, id)
	if err != nil {
		return false, nil
	}
	s, err := g.m.sites.ByID(ctx, siteID)
	if err != nil {
		return false, fmt.Errorf("globals: site: %w", err)
	}
	if e.Locale == s.DefaultLocale {
		return false, nil
	}
	rows, err := g.m.docRows(ctx, siteID, e.DocID)
	if err != nil {
		return false, fmt.Errorf("globals: languages: %w", err)
	}
	return len(rows) > 1, nil
}

// DeleteDocument refuses to trash a global block that entries outside the trash show.
func (g guarded) DeleteDocument(ctx context.Context, siteID int64, id, version string, by int64) (string, []module.Entry, error) {
	if err := g.inUse(ctx, siteID, id); err != nil {
		return "", nil, err
	}
	return g.Collection.DeleteDocument(ctx, siteID, id, version, by)
}

// inUse is a module.InUseError when entries outside the trash show the document of entry id. An entry that is not
// there is left to the collection's own answer.
func (g guarded) inUse(ctx context.Context, siteID int64, id string) error {
	e, err := g.Collection.Get(ctx, siteID, id)
	if err != nil {
		return nil
	}
	us, err := g.m.Uses(ctx, siteID, e.DocID)
	if err != nil {
		return fmt.Errorf("globals: uses: %w", err)
	}
	if len(us) > 0 {
		return module.InUseError{Uses: us}
	}
	return nil
}

// nested refuses blocks that hold a reference to a global block; malformed blocks are left to the collection.
func nested(raw json.RawMessage) error {
	var bs []struct {
		Type string `json:"type"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &bs) != nil {
		return nil
	}
	var errs []module.FieldError
	for i, b := range bs {
		if b.Type == blocks.GlobalType {
			errs = append(errs, module.FieldError{Pointer: fmt.Sprintf("/blocks/%d/type", i), Message: "a global block cannot hold another global block"})
		}
	}
	if len(errs) > 0 {
		return module.ValidationError{Errors: errs}
	}
	return nil
}
