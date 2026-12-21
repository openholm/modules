package transfer

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"openholm.com/core/site"
)

// importCommand is "import --site S --file BUNDLE.zip|DIR [--dry-run] [--force]". It prints the report and fails
// (exit 1) when an entry failed.
func (m *Module) importCommand(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	ref := flags.String("site", "", "site id or name")
	file := flags.String("file", "", "bundle: a zip file or a folder")
	dry := flags.Bool("dry-run", false, "check and report only")
	force := flags.Bool("force", false, "overwrite drafts edited since the import")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("import: %w", err)
	}
	if *ref == "" || *file == "" || flags.NArg() > 0 {
		return errors.New("import: usage: --site S --file BUNDLE.zip|DIR [--dry-run] [--force]")
	}
	s, err := m.findSite(ctx, *ref)
	if err != nil {
		return fmt.Errorf("import: --site %s: %w", *ref, err)
	}
	b, problems, closer, err := Open(*file)
	if err != nil {
		return fmt.Errorf("import: %w", err)
	}
	defer closer.Close()
	rep, err := m.Import(ctx, b, ImportOptions{SiteID: s.ID, DryRun: *dry, Force: *force})
	rep.Problems = append(problems, rep.Problems...)
	rep.Write(m.stdout, *dry)
	if *dry {
		fmt.Fprintln(m.stdout, "dry run: nothing was written")
	}
	if err != nil {
		return fmt.Errorf("import: %w", err)
	}
	if rep.Failed > 0 {
		return fmt.Errorf("import: %d entries failed", rep.Failed)
	}
	return nil
}

// exportCommand is "export --site S --out FILE.zip". It writes the bundle next to FILE and moves it into place when
// it is whole, so a failed export leaves no half file; then it prints the report.
func (m *Module) exportCommand(ctx context.Context, args []string) (err error) {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	ref := flags.String("site", "", "site id or name")
	out := flags.String("out", "", "the bundle zip to write")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("export: %w", err)
	}
	if *ref == "" || *out == "" || flags.NArg() > 0 {
		return errors.New("export: usage: --site S --out FILE.zip")
	}
	s, err := m.findSite(ctx, *ref)
	if err != nil {
		return fmt.Errorf("export: --site %s: %w", *ref, err)
	}
	f, err := os.CreateTemp(filepath.Dir(*out), filepath.Base(*out)+".*.part")
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	rep, err := m.Export(ctx, s.ID, f)
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("export: %w", err)
	}
	if err = os.Rename(f.Name(), *out); err != nil {
		return fmt.Errorf("export: %w", err)
	}
	fmt.Fprintf(m.stdout, "exported %d entries to %s\n", rep.Exported, *out)
	rep.writeDetails(m.stdout)
	return nil
}

// findSite resolves a site by id, else by its name when exactly one site has it (as the core commands do).
func (m *Module) findSite(ctx context.Context, ref string) (site.Site, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		return m.r.Sites().ByID(ctx, id)
	}
	all, err := m.r.Sites().List(ctx)
	if err != nil {
		return site.Site{}, err
	}
	var found []site.Site
	for _, s := range all {
		if s.Name == ref {
			found = append(found, s)
		}
	}
	switch len(found) {
	case 0:
		return site.Site{}, fmt.Errorf("%q: %w", ref, site.ErrNotFound)
	case 1:
		return found[0], nil
	}
	return site.Site{}, fmt.Errorf("several sites are named %q; use the id", ref)
}
