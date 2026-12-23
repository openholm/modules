package globals

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/uptrace/bun"

	"openholm.com/core/db"
	"openholm.com/core/site"
)

// reindexCommand runs "globals reindex [--host H]": the uses of every site, or of the site of H, are rebuilt from the
// entries as they are.
func (m *Module) reindexCommand(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("globals reindex", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	host := flags.String("host", "", "site host (default: every site)")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("globals reindex: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("globals reindex: unexpected arguments %q", flags.Args())
	}
	var sites []site.Site
	if *host != "" {
		s, err := m.sites.ByHost(ctx, site.NormalizeHost(*host))
		if err != nil {
			return fmt.Errorf("globals reindex: host %q: %w", *host, err)
		}
		sites = []site.Site{s}
	} else {
		var err error
		if sites, err = m.sites.List(ctx); err != nil {
			return fmt.Errorf("globals reindex: %w", err)
		}
	}
	for _, s := range sites {
		n, err := m.reindexSite(ctx, s.ID)
		if err != nil {
			return fmt.Errorf("globals reindex: site %s: %w", s.Host, err)
		}
		fmt.Fprintf(m.stdout, "%s: %d entries indexed\n", s.Host, n)
	}
	return nil
}

// reindexSite rebuilds the uses of every entry row of site siteID (the trashed ones too: they keep theirs).
func (m *Module) reindexSite(ctx context.Context, siteID int64) (int, error) {
	m.index.Lock()
	defer m.index.Unlock()
	var n int
	err := db.Hold(ctx, m.db, indexLock(siteID), func() error {
		return m.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
			rows, err := tx.QueryContext(ctx,
				`SELECT id, doc_id, type, locale, blocks, COALESCE(published_blocks, '') FROM content_entries
				 WHERE site_id = ? AND type <> ? ORDER BY id`, siteID, TypeName)
			if err != nil {
				return err
			}
			var all []usesRow
			for rows.Next() {
				var r usesRow
				if err := rows.Scan(&r.id, &r.doc, &r.typ, &r.locale, &r.draft, &r.live); err != nil {
					rows.Close()
					return err
				}
				all = append(all, r)
			}
			if err := rows.Close(); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM globals_uses WHERE site_id = ?`, siteID); err != nil {
				return err
			}
			for _, r := range all {
				if err := writeUses(ctx, tx, siteID, r); err != nil {
					return err
				}
			}
			n = len(all)
			return nil
		})
	})
	return n, err
}
