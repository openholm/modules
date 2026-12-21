package transfer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
)

// dryPID stands for a picture a dry run does not upload: a pid of the right shape, so the blocks it is in pass the
// schema like real ones.
const dryPID = "000000000000"

// mediaResult is what taking a file into the library gave, kept so a file is taken once per run.
type mediaResult struct {
	pid string
	err error
}

// image takes a picture of the body into the library: a file of the bundle, else the address. A picture of the old
// site that cannot be fetched is counted in st.lost: the write pass then keeps a draft that has it from losing it.
func (imp *importer) image(st *state, abs string) (string, error) {
	if p, ok := imp.inBundle(st, abs); ok {
		return imp.bundleFile(p)
	}
	abs = imp.upgrade(st, "picture", abs)
	if !strings.HasPrefix(strings.ToLower(abs), "https://") {
		return "", errors.New("not an https address or a file of the bundle")
	}
	pid, err := imp.remote(abs)
	if err != nil {
		st.lost++
	}
	return pid, err
}

// mediaPID takes the file of a media field into the library: an https address or a media/ path of the bundle. An
// http address is fetched by https, as a link is.
func (imp *importer) mediaPID(st *state, field, src string) (string, error) {
	src = imp.upgrade(st, field, strings.TrimSpace(src))
	switch {
	case strings.HasPrefix(src, "media/"):
		return imp.bundleFile(src)
	case strings.HasPrefix(strings.ToLower(src), "https://"):
		return imp.remote(src)
	}
	return "", errors.New("src must be an https address or a media/ path of the bundle")
}

// upgrade turns an http address of a picture into https, as the converter does with links, and reports it once (the
// link pass converts the body again). The old site may serve https too; when it does not, the fetch fails and the
// picture is reported as media_failed.
func (imp *importer) upgrade(st *state, what, src string) string {
	if len(src) < len("http://") || !strings.EqualFold(src[:len("http://")], "http://") {
		return src
	}
	up := "https://" + src[len("http://"):]
	if !imp.linking {
		st.problem(CodeHTTPUpgraded, fmt.Sprintf("%s %s was http and now is %s", what, short(src), short(up)))
	}
	return up
}

// inBundle returns the bundle path of the address abs of a body when the bundle has that file. Convert hands every
// address over absolute, resolved against the old page, so "media/x.png" in the body of /2019/post/ arrives as
// https://old.site/2019/post/media/x.png; a body without a known page keeps it relative.
func (imp *importer) inBundle(st *state, abs string) (string, bool) {
	var cands []string
	if strings.HasPrefix(abs, "media/") {
		cands = append(cands, abs)
	} else if st.base != nil {
		u, err := url.Parse(abs)
		if err == nil && strings.EqualFold(u.Host, st.base.Host) {
			dir := st.base.Path[:strings.LastIndex(st.base.Path, "/")+1]
			for _, prefix := range []string{dir, "/"} {
				if rest, ok := strings.CutPrefix(u.Path, prefix); ok && strings.HasPrefix(rest, "media/") {
					cands = append(cands, rest)
				}
			}
		}
	}
	for _, p := range cands {
		p = path.Clean(p)
		if imp.b.Files == nil || !fs.ValidPath(p) {
			continue
		}
		if fi, err := fs.Stat(imp.b.Files, p); err == nil && fi.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

// bundleFile uploads the bundle's file at path p once per run; a dry run only checks that it is there.
func (imp *importer) bundleFile(p string) (string, error) {
	p = path.Clean(p)
	if r, ok := imp.media[p]; ok {
		return r.pid, r.err
	}
	pid, err := imp.uploadFile(p)
	imp.media[p] = mediaResult{pid, err}
	return pid, err
}

// uploadFile takes the bundle's file at path p into the library. A file an earlier run took (the same bytes) is taken
// as the library has it, also by a dry run, so a re-run of the same bundle plans the same draft.
func (imp *importer) uploadFile(p string) (string, error) {
	if imp.b.Files == nil || !fs.ValidPath(p) || !strings.HasPrefix(p, "media/") {
		return "", errors.New("not a file of the bundle")
	}
	sum, err := imp.fileSum(p)
	if err != nil {
		return "", err
	}
	if pid := imp.m.knownMedia(imp.ctx, imp.s.ID, sum); pid != "" {
		return pid, nil
	}
	if imp.o.DryRun {
		return dryPID, nil
	}
	f, err := imp.b.Files.Open(p)
	if err != nil {
		return "", errors.New("not in the bundle")
	}
	defer f.Close()
	pid, _, err := imp.m.media.Upload(imp.ctx, imp.s.ID, path.Base(p), f, imp.o.By)
	if err == nil {
		imp.m.rememberMedia(imp.ctx, imp.s.ID, sum, pid)
	}
	return pid, err
}

// fileSum is the transfer_media src of the bundle's file at p: "sha256:" and the hex digest of its bytes.
func (imp *importer) fileSum(p string) (string, error) {
	f, err := imp.b.Files.Open(p)
	if err != nil {
		return "", errors.New("not in the bundle")
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("not a file of the bundle")
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", errors.New("the file of the bundle could not be read: " + err.Error())
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// remote takes the file at an https address once per run: the file an earlier run fetched from there when the library
// still has it, else a fetch. A dry run does not fetch.
func (imp *importer) remote(u string) (string, error) {
	if r, ok := imp.media[u]; ok {
		return r.pid, r.err
	}
	pid, err := imp.m.knownMedia(imp.ctx, imp.s.ID, u), error(nil)
	switch {
	case pid != "":
	case imp.o.DryRun:
		pid = dryPID
	default:
		if pid, err = imp.m.fetch(imp.ctx, imp.s.ID, u, imp.o.By); err == nil {
			imp.m.rememberMedia(imp.ctx, imp.s.ID, u, pid)
		}
	}
	imp.media[u] = mediaResult{pid, err}
	return pid, err
}

// draftMedia is the value the draft of a known entry has for media field k, when the file of the bundle could not be
// taken: a re-run keeps the picture rather than drop it.
func (imp *importer) draftMedia(st *state, k string) (json.RawMessage, bool) {
	if st.cur == nil {
		return nil, false
	}
	var f map[string]json.RawMessage
	if json.Unmarshal(st.cur.Fields, &f) != nil {
		return nil, false
	}
	v, ok := f[k]
	if !ok || string(v) == "null" {
		return nil, false
	}
	return v, true
}

// filePIDs are the files blocks name: the id of every object inside a block that is not a block itself (an image's
// {"id", "alt"}, a span's mediaref).
func filePIDs(raw json.RawMessage) map[string]bool {
	out := map[string]bool{}
	var v any
	decodeNumbers(raw, &v)
	walkMaps(v, func(x map[string]any) {
		if _, block := x["type"]; block {
			return
		}
		if id, ok := x["id"].(string); ok && id != "" {
			out[id] = true
		}
	})
	return out
}

// losesFiles reports whether body leaves out a file that the blocks prev have.
func losesFiles(prev, body json.RawMessage) bool {
	now := filePIDs(body)
	for pid := range filePIDs(prev) {
		if !now[pid] {
			return true
		}
	}
	return false
}
