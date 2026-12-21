package releases

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"openholm.com/core/adminapi"
)

type siteIn struct {
	Site int64 `path:"site"`
}

// sourceStatus is one release source as the status shows it.
type sourceStatus struct {
	Key         string     `json:"key"`
	Repo        string     `json:"repo" doc:"owner/name on GitHub"`
	Version     string     `json:"version" doc:"The version pages show, without the v; empty when there is none yet"`
	Tag         string     `json:"tag"`
	PublishedAt *time.Time `json:"publishedAt" doc:"When the release was published on GitHub"`
	LastSuccess *time.Time `json:"lastSuccess" doc:"The last fetch that succeeded; null when none did"`
	LastError   string     `json:"lastError" doc:"Why the fetches since the last success failed; empty when the last one succeeded"`
	LastErrorAt *time.Time `json:"lastErrorAt"`
	Downloads   *int64     `json:"downloads" doc:"The download count of the repository, all releases, checksums and signatures left out; null until a count succeeded"`
	DownloadsAt *time.Time `json:"downloadsAt" doc:"The last count that succeeded"`
	// DownloadsError is why the counts since the last success failed; the last count stays meanwhile.
	DownloadsError string `json:"downloadsError" doc:"Why the counts since the last success failed; empty when the last one succeeded"`
}

type statusOut struct {
	Body struct {
		Sources []sourceStatus `json:"sources" doc:"The site's sources in the order of the settings"`
	}
}

type refreshOut struct {
	Body struct {
		Status string `json:"status" doc:"queued: the site's sources are fetched within a minute"`
	}
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// registerAPI adds the status and the refresh of a site's sources; both are open to access tokens (the refresh is the
// MCP tool releases_refresh).
func (m *Module) registerAPI(api huma.API) {
	access := adminapi.Access{SitePerm: permManage, Token: adminapi.TokenAllowed}
	tags := []string{name}

	adminapi.Register(api, access, huma.Operation{
		OperationID: "releases-status", Method: http.MethodGet, Path: "/modules/releases/{site}/status", Tags: tags,
		Summary: "Each release source of the site with the version pages show, the last success and the last error",
	}, func(ctx context.Context, _ *siteIn) (*statusOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		srcs, ok := m.sources(ctx, s.ID)
		if !ok {
			return nil, adminapi.Error(http.StatusInternalServerError, "internal", "the release sources cannot be read")
		}
		rows, err := m.store.list(ctx, s.ID)
		if err != nil {
			return nil, adminapi.Internal(ctx, "list releases", err)
		}
		out := &statusOut{}
		out.Body.Sources = make([]sourceStatus, 0, len(srcs))
		for _, src := range srcs {
			st := sourceStatus{Key: src.Key, Repo: src.Repo}
			// A row of another repository is what the key showed before its repository was changed: not this source's.
			if r, found := rows[src.Key]; found && strings.EqualFold(r.Repo, src.Repo) {
				st.Version, st.Tag, st.PublishedAt = r.Version, r.Tag, timeOrNil(r.PublishedAt)
				st.LastSuccess, st.LastError, st.LastErrorAt = timeOrNil(r.FetchedAt), r.Error, timeOrNil(r.ErrorAt)
				if r.Downloads >= 0 {
					n := r.Downloads
					st.Downloads = &n
				}
				st.DownloadsAt, st.DownloadsError = timeOrNil(r.DownloadsAt), r.DownloadsError
			}
			out.Body.Sources = append(out.Body.Sources, st)
		}
		return out, nil
	})

	adminapi.Register(api, access, huma.Operation{
		OperationID: "releases-refresh", Method: http.MethodPost, Path: "/modules/releases/{site}/refresh", Tags: tags,
		Summary:       "Fetch the latest release of each of the site's sources now; queued, it answers at once",
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, _ *siteIn) (*refreshOut, error) {
		s, _ := adminapi.SiteFrom(ctx)
		if err := m.queueRefresh(ctx, s.ID); err != nil {
			return nil, adminapi.Internal(ctx, "queue a refresh", err)
		}
		out := &refreshOut{}
		out.Body.Status = "queued"
		return out, nil
	})
}
