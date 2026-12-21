// Package transfer imports content into an Openholm site from a bundle (a zip file or a folder with bundle.json,
// entries.jsonl and media/) and exports it back. This file reads and validates a bundle; it needs no site and no
// database.
package transfer

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

const (
	formatName    = "openholm-bundle"
	formatVersion = 1
	// oldFormatName is the format name of bundles exported before the project was renamed. Such files can sit in
	// backups for years, so they are still read; nothing writes it.
	oldFormatName = "kwap-bundle"

	// maxEntriesSize bounds entries.jsonl uncompressed: the whole file is read line by line, so a zip bomb or a
	// runaway export cannot fill the memory.
	maxEntriesSize = 256 << 20
	// maxBundleSize bounds the declared uncompressed size of a whole zip, media included.
	maxBundleSize = 2 << 30
	// maxManifestSize bounds bundle.json, which is a few lines in every honest bundle.
	maxManifestSize = 1 << 20
)

// Bundle is a bundle read from disk.
type Bundle struct {
	Site  string // bundle.json "site", may be ""
	Items []Item // file order
	// Files is the bundle root: media/… paths open here. Media is opened one file at a time and never read here.
	Files fs.FS
}

// Item is one line of entries.jsonl.
type Item struct {
	Line                    int
	Key, Type, Locale, Slug string
	TranslationOf, Source   string
	Fields                  json.RawMessage
	Terms                   map[string][]string
	Refs                    map[string][]string // one key is a 1-element slice; the JSON accepts a string or an array
	Media                   map[string]MediaSrc
	HTML, Markdown          *string
	Blocks                  json.RawMessage
}

// MediaSrc names a media file: an https:// URL or a media/… path in the bundle.
type MediaSrc struct {
	Src string `json:"src"`
	Alt string `json:"alt"`
}

type manifest struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Site    string `json:"site"`
}

// rawItem is the JSON shape of a line, before the one-or-many fields are normalised.
type rawItem struct {
	Key           string                `json:"key"`
	Type          string                `json:"type"`
	Locale        string                `json:"locale"`
	Slug          string                `json:"slug"`
	TranslationOf string                `json:"translationOf"`
	Source        string                `json:"source"`
	Fields        json.RawMessage       `json:"fields"`
	Terms         map[string]stringList `json:"terms"`
	Refs          map[string]stringList `json:"refs"`
	Media         map[string]MediaSrc   `json:"media"`
	HTML          *string               `json:"html"`
	Markdown      *string               `json:"markdown"`
	Blocks        json.RawMessage       `json:"blocks"`
}

// stringList accepts "a" or ["a","b"].
type stringList []string

func (l *stringList) UnmarshalJSON(data []byte) error {
	if string(bytes.TrimSpace(data)) == "null" {
		*l = nil
		return nil
	}
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		if one == "" {
			*l = nil
		} else {
			*l = stringList{one}
		}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return errors.New("want a string or an array of strings")
	}
	// An empty string names nothing, so it is dropped quietly.
	kept := many[:0]
	for _, s := range many {
		if s != "" {
			kept = append(kept, s)
		}
	}
	*l = kept
	return nil
}

// OpenBundle opens a .zip file or a directory. A bundle-level refusal of the container (not a zip, an unsafe entry
// name, a declared size over 2 GiB) is the error. The returned Bundle has only Files set: ReadBundle reads the
// entries. The caller closes the io.Closer when done with the files.
func OpenBundle(path string) (Bundle, io.Closer, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Bundle{}, nil, err
	}
	if st.IsDir() {
		return Bundle{Files: os.DirFS(path)}, io.NopCloser(nil), nil
	}
	f, err := os.Open(path)
	if err != nil {
		return Bundle{}, nil, err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err == nil {
		err = checkZip(zr)
	}
	if err != nil {
		f.Close()
		return Bundle{}, nil, fmt.Errorf("transfer: %s: %w", path, err)
	}
	return Bundle{Files: zr}, f, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// checkZip refuses a zip whose entry names could leave the bundle root or whose headers announce too much data. It
// reads the central directory only; nothing is decompressed.
func checkZip(zr *zip.Reader) error {
	var total uint64
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		if strings.Contains(name, "\\") || !fs.ValidPath(name) || strings.ContainsFunc(name, isControl) {
			return fmt.Errorf("unsafe entry name %q", f.Name)
		}
		total += f.UncompressedSize64
		if total > maxBundleSize || f.UncompressedSize64 > maxBundleSize {
			return fmt.Errorf("uncompressed size is over %d GiB", maxBundleSize>>30)
		}
	}
	return nil
}

// Open does OpenBundle and ReadBundle in one call: Files, Site and Items are set, and the problems of the lines come
// back beside them. The caller closes the io.Closer when it is done with the media files.
func Open(path string) (Bundle, []Problem, io.Closer, error) {
	ob, closer, err := OpenBundle(path)
	if err != nil {
		return Bundle{}, nil, nil, err
	}
	b, problems, err := ReadBundle(ob.Files)
	if err != nil {
		closer.Close()
		return Bundle{}, nil, nil, err
	}
	return b, problems, closer, nil
}

// readLimited reads a whole file of the bundle and refuses one over max bytes.
func readLimited(fsys fs.FS, name string, max int64) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("is over %d KiB", max>>10)
	}
	return data, nil
}

// ReadBundle reads bundle.json and entries.jsonl from the bundle root. A zip must come through OpenBundle or Open:
// they refuse unsafe entry names and oversized archives, which ReadBundle does not see. A wrong format or version, a missing file
// or an entries file over 256 MiB is the error. A bad line is a Problem and reading goes on: the line is left out
// of Items. It checks only what needs no site: the JSON shape, key presence and uniqueness (the first line of a key
// stays), and at most one of html, markdown and blocks.
func ReadBundle(fsys fs.FS) (Bundle, []Problem, error) {
	raw, err := readLimited(fsys, "bundle.json", maxManifestSize)
	if err != nil {
		return Bundle{}, nil, fmt.Errorf("transfer: bundle.json: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(bytes.TrimPrefix(raw, utf8BOM), &m); err != nil {
		return Bundle{}, nil, fmt.Errorf("transfer: bundle.json: %w", err)
	}
	if (m.Format != formatName && m.Format != oldFormatName) || m.Version != formatVersion {
		return Bundle{}, nil, fmt.Errorf("transfer: unsupported bundle: format %q version %d, want %q version %d",
			m.Format, m.Version, formatName, formatVersion)
	}

	f, err := fsys.Open("entries.jsonl")
	if err != nil {
		return Bundle{}, nil, fmt.Errorf("transfer: entries.jsonl: %w", err)
	}
	defer f.Close()

	b := Bundle{Site: m.Site, Files: fsys}
	var problems []Problem
	seen := map[string]bool{}
	// One byte over the cap tells a file that is exactly the cap from one that is longer.
	r := bufio.NewReader(io.LimitReader(f, maxEntriesSize+1))
	var read int64
	for line := 1; ; line++ {
		data, err := r.ReadBytes('\n')
		read += int64(len(data))
		if read > maxEntriesSize {
			return Bundle{}, nil, fmt.Errorf("transfer: entries.jsonl is over %d MiB", maxEntriesSize>>20)
		}
		if err != nil && err != io.EOF {
			return Bundle{}, nil, fmt.Errorf("transfer: entries.jsonl: %w", err)
		}
		if line == 1 {
			data = bytes.TrimPrefix(data, utf8BOM)
		}
		if len(bytes.TrimSpace(data)) > 0 {
			item, p := parseLine(line, data)
			switch {
			case p != nil:
				problems = append(problems, *p)
			case seen[item.Key]:
				problems = append(problems, Problem{Key: item.Key, Line: line, Code: CodeDuplicateKey,
					Message: fmt.Sprintf("key %q is already used by an earlier line", item.Key)})
			case bodyCount(item) > 1:
				// The key stays taken, so a later line with it is a duplicate of this one, not a silent replacement.
				seen[item.Key] = true
				problems = append(problems, Problem{Key: item.Key, Line: line, Code: CodeBodyCount,
					Message: "only one of html, markdown and blocks is allowed"})
			default:
				seen[item.Key] = true
				b.Items = append(b.Items, item)
			}
		}
		if err == io.EOF {
			break
		}
	}
	return b, problems, nil
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func bodyCount(it Item) int {
	n := 0
	if it.HTML != nil {
		n++
	}
	if it.Markdown != nil {
		n++
	}
	if len(it.Blocks) > 0 {
		n++
	}
	return n
}

// parseLine turns one non-blank line into an Item, or a Problem saying why it cannot.
func parseLine(line int, data []byte) (Item, *Problem) {
	bad := func(key, msg string) (Item, *Problem) {
		return Item{}, &Problem{Key: key, Line: line, Code: CodeInvalidLine, Message: msg}
	}
	var r rawItem
	if err := json.Unmarshal(data, &r); err != nil {
		return bad("", "not a valid entry: "+err.Error())
	}
	if strings.TrimSpace(r.Key) == "" {
		return bad("", "key is required")
	}
	fields := r.Fields
	if isNull(fields) {
		fields = nil
	} else if fields[0] != '{' {
		return bad(r.Key, "fields must be an object")
	}
	blocks := r.Blocks
	if isNull(blocks) {
		blocks = nil
	}
	return Item{
		Line: line, Key: r.Key, Type: r.Type, Locale: r.Locale, Slug: r.Slug,
		TranslationOf: r.TranslationOf, Source: r.Source,
		Fields: fields, Terms: lists(r.Terms), Refs: lists(r.Refs), Media: r.Media,
		HTML: r.HTML, Markdown: r.Markdown, Blocks: blocks,
	}, nil
}

func isNull(raw json.RawMessage) bool {
	s := bytes.TrimSpace(raw)
	return len(s) == 0 || string(s) == "null"
}

func lists(in map[string]stringList) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		if len(v) > 0 {
			out[k] = []string(v)
		}
	}
	return out
}
