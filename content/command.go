package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"openholm.com/core/events"
	"openholm.com/core/module"
	"openholm.com/modules/blocks"
)

// putFile is the JSON document read by "content put".
type putFile struct {
	Type   string          `json:"type"`
	Locale string          `json:"locale"`
	Slug   string          `json:"slug"`
	Status string          `json:"status"`
	Fields json.RawMessage `json:"fields"`
	Blocks json.RawMessage `json:"blocks"`
}

// putCommand returns the "content put --host H --file F|-" handler.
func (m *Module) putCommand(r module.Registrar) func(context.Context, []string) error {
	return func(ctx context.Context, args []string) error {
		flags := flag.NewFlagSet("content put", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		host := flags.String("host", "", "site host")
		file := flags.String("file", "", "JSON file, or - for stdin")
		force := flags.Bool("force", false, "overwrite an existing entry")
		if err := flags.Parse(args); err != nil {
			return fmt.Errorf("content put: %w", err)
		}
		if *host == "" || *file == "" || flags.NArg() > 0 {
			return errors.New("content put: usage: --host H --file F|- [--force]")
		}

		src, name := m.stdin, "stdin"
		if *file != "-" {
			raw, err := os.ReadFile(*file)
			if err != nil {
				return fmt.Errorf("content put: %w", err)
			}
			src, name = bytes.NewReader(raw), *file
		}
		raw, err := io.ReadAll(src)
		if err != nil {
			return fmt.Errorf("content put: %s: %w", name, err)
		}
		var f putFile
		if err := json.Unmarshal(raw, &f); err != nil {
			return fmt.Errorf("content put: %s: %w", name, err)
		}
		var items []blocks.Block
		if len(f.Blocks) > 0 {
			// null, an object or a string is refused, not stored as no blocks.
			if err := json.Unmarshal(f.Blocks, &items); err != nil || items == nil {
				return fmt.Errorf("content put: %s: blocks must be an array of blocks", name)
			}
		}
		s, err := r.Sites().ByHost(ctx, *host)
		if err != nil {
			return fmt.Errorf("content put: host %q: %w", *host, err)
		}
		if f.Locale == "" {
			f.Locale = s.DefaultLocale
		}
		e, err := m.Put(ctx, PutInput{
			SiteID: s.ID, Type: f.Type, Locale: f.Locale, Slug: f.Slug,
			Status: f.Status, Fields: f.Fields, Blocks: items, CreateOnly: !*force,
		})
		if errors.Is(err, ErrExists) {
			return fmt.Errorf("content put: %s %s/%s: %w", f.Type, f.Locale, f.Slug, err)
		}
		if err != nil {
			return err
		}
		// The command runs in its own process; the change log tells the servers (a flush row after the
		// command), these events serve what this process holds (the same bus calls the admin API makes).
		ev := events.Event{Name: events.ContentSaved, SiteID: e.SiteID, Type: e.Type, Doc: e.DocID, Entry: e.ID, Locale: e.Locale}
		r.Publish(ctx, ev)
		if f.Status == StatusPublished {
			ev.Name = events.ContentPublished
			r.Publish(ctx, ev)
		}
		fmt.Fprintf(m.stdout, "%s %s/%s saved\n", e.Type, e.Locale, e.Slug)
		return nil
	}
}
