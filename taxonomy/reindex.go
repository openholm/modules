package taxonomy

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
	"openholm.com/core/module"
	"openholm.com/core/site"
)

// reindexCommand runs "taxonomy reindex [--host H]": the links of every site, or of the site of H, are rebuilt from
// the entries as they are.
func (m *Module) reindexCommand(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("taxonomy reindex", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	host := flags.String("host", "", "site host (default: every site)")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("taxonomy reindex: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("taxonomy reindex: unexpected arguments %q", flags.Args())
	}
	var sites []site.Site
	if *host != "" {
		s, err := m.sites.ByHost(ctx, site.NormalizeHost(*host))
		if err != nil {
			return fmt.Errorf("taxonomy reindex: host %q: %w", *host, err)
		}
		sites = []site.Site{s}
	} else {
		var err error
		if sites, err = m.sites.List(ctx); err != nil {
			return fmt.Errorf("taxonomy reindex: %w", err)
		}
	}
	for _, s := range sites {
		n, err := m.reindexSite(ctx, s)
		if err != nil {
			return fmt.Errorf("taxonomy reindex: site %d: %w", s.ID, err)
		}
		fmt.Fprintf(m.stdout, "site %d: %d entries indexed\n", s.ID, n)
	}
	return nil
}

// reindexSite reads every entry of every attached type in each language of s, then replaces the site's links in one
// transaction. The entries in the trash keep the links they have: no read finds them, but they may come back (their
// purge clears them). A row outside the default language reads the shared fields of its document's default-language
// row (content's Get does), so a shared terms field links it as the events do. It returns the number of entries read.
func (m *Module) reindexSite(ctx context.Context, s site.Site) (int, error) {
	m.index.Lock()
	defer m.index.Unlock()
	var n int
	err := db.Hold(ctx, m.db, indexLock(s.ID), func() error {
		var err error
		n, err = m.reindexSiteHeld(ctx, s)
		return err
	})
	return n, err
}

// reindexSiteHeld is reindexSite with the index locks held.
func (m *Module) reindexSiteHeld(ctx context.Context, s site.Site) (int, error) {
	type item struct {
		typ    string
		fields []termsField
		en     module.Entry
	}
	var items []item
	for _, typ := range m.attachedTypes("") {
		fields, _ := m.fieldsOf(typ)
		c := m.content.Collection(typ)
		for _, l := range s.Locales {
			rows, err := c.List(ctx, s.ID, l.Code)
			if err != nil {
				return 0, fmt.Errorf("%s %s: %w", typ, l.Code, err)
			}
			for _, r := range rows {
				if r.ID == "" {
					continue // the document is not in this language
				}
				en, err := c.Get(ctx, s.ID, r.ID)
				if errors.Is(err, module.ErrEntryNotFound) {
					continue // deleted meanwhile
				}
				if err != nil {
					return 0, fmt.Errorf("%s %s: %w", typ, r.ID, err)
				}
				items = append(items, item{typ, fields, en})
			}
		}
	}
	err := m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM taxonomy_links WHERE site_id = ?
			   AND entry_id NOT IN (SELECT id FROM content_entries WHERE site_id = ? AND trashed_at IS NOT NULL)`,
			s.ID, s.ID); err != nil {
			return err
		}
		for _, it := range items {
			if err := writeLinks(ctx, tx, it.typ, it.fields, it.en); err != nil {
				return err
			}
		}
		return nil
	})
	return len(items), err
}
