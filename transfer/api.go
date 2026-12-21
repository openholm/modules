package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"openholm.com/core/adminapi"
	"openholm.com/core/db"
)

// maxUpload caps the bundle an import uploads.
const maxUpload = 512 << 20

type siteIn struct {
	Site int64 `path:"site"`
}

type importForm struct {
	File huma.FormFile `form:"file" required:"true" doc:"The bundle: a zip with bundle.json, entries.jsonl and media/ (the transfer README), at most 512 MB"`
}

type importIn struct {
	Site    int64 `path:"site"`
	DryRun  bool  `query:"dryRun" doc:"Check and report only: nothing is written"`
	Force   bool  `query:"force" doc:"Overwrite drafts edited since their import, and import again entries deleted since"`
	RawBody huma.MultipartFormFiles[importForm]
}

type runIn struct {
	Site int64 `path:"site"`
	Run  int64 `path:"run" doc:"The run id the import or export answered"`
}

// itemsPage is the page of report items transfer-run gives when the call names no limit (at most 1000).
const itemsPage = 100

type runStatusIn struct {
	Site   int64 `path:"site"`
	Run    int64 `path:"run" doc:"The run id the import or export answered"`
	All    bool  `query:"all" doc:"List every entry of the report; by default only the entries with something to tell (not created, updated, unchanged or exported, or with problems)"`
	Offset int   `query:"offset" minimum:"0" doc:"Skip this many entries of the list"`
	Limit  int   `query:"limit" minimum:"0" maximum:"1000" doc:"At most this many entries; 0 or none: 100"`
}

type startedOut struct {
	Body struct {
		Run int64 `json:"run" doc:"The run id: its status and report are at runs/{run}"`
	}
}

type runOut struct {
	Body struct {
		Status     string     `json:"status" enum:"queued,running,done,failed,stopped"`
		Kind       string     `json:"kind" enum:"import,export"`
		DryRun     bool       `json:"dryRun"`
		StartedAt  time.Time  `json:"startedAt" doc:"When the run started; while it is queued, when it was asked for"`
		FinishedAt *time.Time `json:"finishedAt" doc:"null until the run is over"`
		// The report is not typed here: its types would clash with the core's schema names (Problem), and its shape
		// is the transfer README's.
		Report        any `json:"report" doc:"null until the run is over: the counts of every entry, the entries asked for (items) with their problems, the new terms and the error of a failed run (the transfer README)"`
		ItemsTotal    int `json:"itemsTotal" doc:"The entries of the whole report"`
		ItemsMatching int `json:"itemsMatching" doc:"The entries of the list asked for (all, or those with something to tell); report.items is the page of them from offset"`
	}
}

// plain reports whether an entry of a report went as asked with nothing to tell: the short report leaves it out.
func plain(it ItemReport) bool {
	if len(it.Problems) > 0 {
		return false
	}
	switch it.Result {
	case ResultCreated, ResultUpdated, ResultUnchanged, ResultWouldCreate, ResultWouldUpdate, ResultExported:
		return true
	}
	return false
}

// pageItems is the report of a run with the entries asked for: all of them, or only those with something to tell,
// from offset, at most limit (0: itemsPage). The counts stay those of every entry.
func pageItems(r runReport, all bool, offset, limit int) (out runReport, matching int) {
	if limit <= 0 {
		limit = itemsPage
	}
	var list []ItemReport
	for _, it := range r.Items {
		if all || !plain(it) {
			list = append(list, it)
		}
	}
	out = r
	out.Items = []ItemReport{}
	if offset < len(list) {
		out.Items = list[offset:min(offset+limit, len(list))]
	}
	return out, len(list)
}

type commandsIn struct {
	Site   int64  `path:"site"`
	Path   string `query:"path" doc:"The bundle zip on the machine that runs curl; BUNDLE.zip when not given"`
	DryRun bool   `query:"dryRun" doc:"The import only checks and reports"`
	Force  bool   `query:"force" doc:"The import overwrites drafts edited since their import"`
}

type commandsOut struct {
	Body struct {
		Import      string `json:"import" doc:"Uploads the bundle and starts an import; it prints {\"run\": id}"`
		StartExport string `json:"startExport" doc:"Starts an export; it prints {\"run\": id}"`
		Download    string `json:"download" doc:"Downloads the zip of a done export: put its run id in place of RUN"`
	}
}

// msgExportElsewhere answers the download of a done export whose zip is in another copy's data directory.
const msgExportElsewhere = "this export was made on another Openholm copy; download it there, or run openholm export on the CLI"

func notFound(what string) error {
	return adminapi.Error(http.StatusNotFound, "not_found", what)
}

// registerAPI adds the runs of imports and exports. They are the owner's: a browser session of an owner, or an
// owner's token with the settings grant (SiteMember makes a token reach the site; an owner holds every site).
func (m *Module) registerAPI(api huma.API) {
	access := adminapi.Access{Owner: true, SiteMember: true, Token: adminapi.TokenSettings}
	tags := []string{"transfer"}
	const base = "/modules/transfer/{site}"

	adminapi.Register(api, access, huma.Operation{
		OperationID: "transfer-import", Method: http.MethodPost, Path: base + "/import", Tags: tags,
		Summary:       "Upload a bundle and import it as drafts in the background",
		Description:   "The answer is the run id; runs/{run} gives the status and the report. The upload is deleted when the run ends.",
		DefaultStatus: http.StatusAccepted, MaxBodyBytes: maxUpload,
	}, func(ctx context.Context, in *importIn) (*startedOut, error) {
		form := in.RawBody.Data()
		if form.File.File == nil {
			return nil, adminapi.Error(http.StatusUnprocessableEntity, "invalid_body", "the bundle file is missing")
		}
		// The form's file is closed here; the core removes its temp file after the call.
		defer form.File.Close()
		s, _ := adminapi.SiteFrom(ctx)
		u, _ := adminapi.UserFrom(ctx)
		id, err := m.newRun(ctx, s.ID, kindImport, in.DryRun, in.Force, u.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "new import run", err)
		}
		// fail ends the run that could not start, so it never waits for a job that will not come.
		fail := func(what string, err error) error {
			os.Remove(filepath.Join(m.r.DataDir(), runFile(id)))
			rep := runReport{Report: emptyReport(), Error: "the import could not start: " + what}
			if ferr := m.finishRun(context.WithoutCancel(ctx), id, statusFailed, rep, ""); ferr != nil {
				err = errors.Join(err, ferr)
			}
			return adminapi.Internal(ctx, what, err)
		}
		if err := m.storeUpload(id, form.File); err != nil {
			return nil, fail("store the bundle", err)
		}
		if err := m.setRunFile(ctx, id, runFile(id)); err != nil {
			return nil, fail("record the bundle", err)
		}
		if err := m.enqueueRun(ctx, s.ID, id, true); err != nil {
			return nil, fail("queue the import", err)
		}
		out := &startedOut{}
		out.Body.Run = id
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "transfer-export", Method: http.MethodPost, Path: base + "/export", Tags: tags,
		Summary:       "Export the site's content as a bundle in the background",
		Description:   "The answer is the run id; once runs/{run} says done, runs/{run}/file downloads the zip (kept 30 days).",
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, _ *siteIn) (*startedOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		u, _ := adminapi.UserFrom(ctx)
		id, err := m.newRun(ctx, s.ID, kindExport, false, false, u.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "new export run", err)
		}
		if err := m.enqueueRun(ctx, s.ID, id, false); err != nil {
			rep := runReport{Report: emptyReport(), Error: "the export could not be queued"}
			if ferr := m.finishRun(context.WithoutCancel(ctx), id, statusFailed, rep, ""); ferr != nil {
				err = errors.Join(err, ferr)
			}
			return nil, adminapi.Internal(ctx, "queue the export", err)
		}
		out := &startedOut{}
		out.Body.Run = id
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "transfer-run", Method: http.MethodGet, Path: base + "/runs/{run}", Tags: tags,
		Summary:     "The status and report of an import or export run",
		Description: "The report has the counts of every entry and, by default, only the entries with something to tell; all=true lists every entry, offset and limit page the list.",
	}, func(ctx context.Context, in *runStatusIn) (*runOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		if err := m.expireRuns(ctx); err != nil {
			return nil, adminapi.Internal(ctx, "end stale runs", err)
		}
		r, ok, err := m.loadRun(ctx, s.ID, in.Run)
		if err != nil {
			return nil, adminapi.Internal(ctx, "read run", err)
		}
		if !ok {
			return nil, notFound("no such run")
		}
		out := &runOut{}
		out.Body.Status, out.Body.Kind, out.Body.DryRun = r.Status, r.Kind, r.DryRun
		out.Body.StartedAt = r.StartedAt
		if r.Report != nil {
			rep, matching := pageItems(*r.Report, in.All, in.Offset, in.Limit)
			out.Body.Report = rep
			out.Body.ItemsTotal, out.Body.ItemsMatching = len(r.Report.Items), matching
		}
		if !r.FinishedAt.IsZero() {
			out.Body.FinishedAt = &r.FinishedAt
		}
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "transfer-stop", Method: http.MethodPost, Path: base + "/runs/{run}/stop", Tags: tags,
		Summary:       "Stop a run: an import stops between two entries, a queued run before it starts",
		Description:   "The entries written so far stay. An export that is running finishes; a run that is over is not changed.",
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *runIn) (*struct{}, error) {
		s, _ := adminapi.SiteFrom(ctx)
		ok, err := m.askStop(ctx, s.ID, in.Run)
		if err != nil {
			return nil, adminapi.Internal(ctx, "stop run", err)
		}
		if !ok {
			return nil, notFound("no such run")
		}
		return nil, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "transfer-file", Method: http.MethodGet, Path: base + "/runs/{run}/file", Tags: tags,
		Summary: "Download the zip of a done export",
		Responses: map[string]*huma.Response{"200": {
			Description: "The bundle",
			Content:     map[string]*huma.MediaType{"application/zip": {Schema: &huma.Schema{Type: "string", Format: "binary"}}},
		}},
	}, func(ctx context.Context, in *runIn) (*huma.StreamResponse, error) {
		s, _ := adminapi.SiteFrom(ctx)
		r, ok, err := m.loadRun(ctx, s.ID, in.Run)
		if err != nil {
			return nil, adminapi.Internal(ctx, "read run", err)
		}
		if !ok || r.Kind != kindExport || r.Status != statusDone || r.File == "" {
			return nil, notFound("no file: the run is not a done export")
		}
		f, err := os.Open(filepath.Join(m.r.DataDir(), r.File))
		if errors.Is(err, os.ErrNotExist) {
			// On Postgres every copy of Openholm has a data directory of its own and the export job ran on any of
			// them; on SQLite the copies share one, so the file is gone.
			if db.DialectOf(m.db) == db.Postgres {
				return nil, adminapi.Error(http.StatusConflict, "export_elsewhere", msgExportElsewhere)
			}
			return nil, notFound("no file: it was removed")
		}
		if err != nil {
			return nil, adminapi.Internal(ctx, "open export", err)
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, adminapi.Internal(ctx, "open export", err)
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			defer f.Close()
			hc.SetHeader("Content-Type", "application/zip")
			hc.SetHeader("Content-Length", strconv.FormatInt(st.Size(), 10))
			hc.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="export-%d-%d.zip"`, s.ID, r.ID))
			if _, err := io.Copy(hc.BodyWriter(), f); err != nil {
				// The answer has started: the zip ends short.
				slog.ErrorContext(ctx, "transfer: send export", "run", r.ID, "err", err)
			}
		}}, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "transfer-commands", Method: http.MethodGet, Path: base + "/commands", Tags: tags,
		Summary: "The curl commands that start an import, start an export and download it, with $OPENHOLM_TOKEN",
	}, func(ctx context.Context, in *commandsIn) (*commandsOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		api := m.r.AdminURL("/api/v1/modules/transfer/" + strconv.FormatInt(s.ID, 10))
		if api == "" {
			return nil, adminapi.Error(http.StatusConflict, "no_admin_host", "the installation serves no admin host")
		}
		out := &commandsOut{}
		out.Body.Import, out.Body.StartExport, out.Body.Download = commands(api, in.Path, in.DryRun, in.Force)
		return out, nil
	})
}

// commands are the curl lines of an import of path, an export and its download, against the operations at api
// (the origin and path of the site's transfer operations). A token call needs no X-Openholm header.
func commands(api, path string, dry, force bool) (imp, export, download string) {
	if path == "" {
		path = "BUNDLE.zip"
	}
	q := url.Values{}
	if dry {
		q.Set("dryRun", "1")
	}
	if force {
		q.Set("force", "1")
	}
	target := api + "/import"
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	const auth = `-H "Authorization: Bearer $OPENHOLM_TOKEN"`
	// curl reads a double-quoted file name as is (commas, semicolons); the shell gets it single-quoted.
	form := `file=@"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
	imp = "curl -sS -X POST " + auth + " -F " + shellQuote(form) + " " + shellQuote(target)
	export = "curl -sS -X POST " + auth + " " + shellQuote(api+"/export")
	download = "curl -sS -f " + auth + " -o export.zip " + shellQuote(api+"/runs/RUN/file")
	return imp, export, download
}

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
