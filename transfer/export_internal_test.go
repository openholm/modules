package transfer

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"openholm.com/core/module"
)

func TestFormFields(t *testing.T) {
	schema := `{"type":"object","properties":{"form":{"type":"integer","x-openholm-widget":"form"},"title":{"type":"string"}}}`
	if got := formFields([]byte(schema)); !slices.Equal(got, []string{"form"}) {
		t.Errorf("formFields = %v, want [form]", got)
	}
	if got := formFields(nil); got != nil {
		t.Errorf("formFields(nil) = %v", got)
	}
}

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{
		"cover.png":      "cover.png",
		"a/b\\c.png":     "a-b-c.png",
		"..":             "file",
		"  ":             "file",
		"x\x00y.jpg":     "x-y.jpg",
		"фото офісу.jpg": "фото офісу.jpg",
	} {
		if got := fileName(in); got != want {
			t.Errorf("fileName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPointer(t *testing.T) {
	v := map[string]any{"blocks": []any{map[string]any{"data": map[string]any{"a/b": "x"}}}}
	path := splitPointer("/blocks/0/data/" + escapeToken("a/b"))
	if got := at(v, path); got != "x" {
		t.Errorf("at %v = %v", path, got)
	}
	if got := at(v, splitPointer("/blocks/3/data")); got != nil {
		t.Errorf("at a missing index = %v", got)
	}
}

// cancelMedia is a MediaWriter whose Open cancels the run, as Ctrl-C during the read of a file does.
type cancelMedia struct {
	module.MediaWriter
	cancel context.CancelFunc
}

func (c cancelMedia) Open(ctx context.Context, _ int64, _ string) (io.ReadCloser, string, error) {
	c.cancel()
	return nil, "", ctx.Err()
}

func TestExportFileCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ex := &exporter{m: &Module{media: cancelMedia{cancel: cancel}}, ctx: ctx, files: map[string]fileResult{},
		zw: zip.NewWriter(io.Discard)}
	src, why, err := ex.file("0123456789ab")
	if !errors.Is(err, context.Canceled) || src != "" || why != "" {
		t.Errorf("file = %q %q %v, want the cancellation as the error", src, why, err)
	}
	if _, cached := ex.files["0123456789ab"]; cached {
		t.Error("a cancelled read was cached as a problem of the file")
	}
}
