package releases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// userAgent names the client to GitHub, which refuses requests without one; it names no site.
	userAgent = "openholm-releases"
	// maxReply caps the body read from GitHub; a release with its notes and assets is far below it.
	maxReply = 4 << 20
	// maxError caps a stored fetch error.
	maxError = 300
	// maxPages is the most pages of a repository's release list a count reads (100 releases a page); a longer list
	// is an error, never a partial count.
	maxPages = 20
)

var (
	tagRe  = regexp.MustCompile(`^v(\d+\.\d+\.\d+)$`)
	keyRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)
	repoRe = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
)

// validRepo reports whether repo is an "owner/name" a source may hold; "owner/." and "owner/.." would leave the
// repository's path.
func validRepo(repo string) bool {
	return repoRe.MatchString(repo) && !strings.HasSuffix(repo, "/.") && !strings.HasSuffix(repo, "/..")
}

// ghRelease is the part of GitHub's release object the module reads.
type ghRelease struct {
	TagName     string     `json:"tag_name"`
	Draft       bool       `json:"draft"`
	Prerelease  bool       `json:"prerelease"`
	PublishedAt *time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// fetch reads the latest release of repo from GitHub: a stable release (not a draft, not a prerelease) tagged vX.Y.Z,
// with the assets whose URL is a download of repo. Key is left empty. Any other answer is an error, short enough to
// show in the admin.
func (m *Module) fetch(ctx context.Context, repo string) (Release, error) {
	if !validRepo(repo) {
		return Release{}, fmt.Errorf("%q is not a GitHub repository (owner/name)", repo)
	}
	resp, err := m.get(ctx, m.api+"/repos/"+repo+"/releases/latest")
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, maxReply))
		if resp.StatusCode == http.StatusNotFound {
			return Release{}, errors.New("GitHub answered 404: no such repository, or it has no published release")
		}
		return Release{}, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var gr ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReply)).Decode(&gr); err != nil {
		return Release{}, fmt.Errorf("GitHub's answer is not a release: %w", err)
	}
	switch {
	case gr.Draft:
		return Release{}, fmt.Errorf("the latest release %s is a draft", gr.TagName)
	case gr.Prerelease:
		return Release{}, fmt.Errorf("the latest release %s is a prerelease", gr.TagName)
	}
	sub := tagRe.FindStringSubmatch(gr.TagName)
	if sub == nil {
		return Release{}, fmt.Errorf("the latest release's tag %q is not vX.Y.Z", cut(gr.TagName, 60))
	}
	rel := Release{
		Repo: repo, Version: sub[1], Tag: gr.TagName, Assets: []Asset{},
		// Built, not read: the notes link is always the tag's page of the source's repository.
		NotesURL: "https://github.com/" + repo + "/releases/tag/" + gr.TagName,
	}
	if gr.PublishedAt != nil {
		rel.PublishedAt = gr.PublishedAt.UTC()
	}
	for _, a := range gr.Assets {
		if a.Name != "" && a.Size >= 0 && downloadOf(repo, a.URL) {
			rel.Assets = append(rel.Assets, Asset{Name: a.Name, Size: a.Size, URL: a.URL})
		}
	}
	return rel, nil
}

// request is a GET of u on the GitHub API with the headers GitHub asks for, and token when it is not "".
func (m *Module) request(ctx context.Context, u, token string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req, nil
}

// get sends a GET of u with the module's token. A token GitHub rejects (401: expired or revoked) is logged and the
// request is sent again without it, so a stale token only lowers the rate limit and never stops the releases.
func (m *Module) get(ctx context.Context, u string) (*http.Response, error) {
	resp, err := m.send(ctx, u, m.token)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || m.token == "" {
		return resp, err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxReply))
	resp.Body.Close()
	slog.WarnContext(ctx, "releases: GitHub rejected the token the site set with WithToken; asking without it")
	return m.send(ctx, u, "")
}

// send sends the request of u with token; an error is "GitHub did not answer", without the URL.
func (m *Module) send(ctx context.Context, u, token string) (*http.Response, error) {
	req, err := m.request(ctx, u, token)
	if err != nil {
		return nil, err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the URL is the same for every source of the repo and only makes the message longer
		}
		return nil, fmt.Errorf("GitHub did not answer: %w", err)
	}
	return resp, nil
}

// ghListed is the part of a release in GitHub's release list a count reads.
type ghListed struct {
	Assets []struct {
		Name      string `json:"name"`
		Downloads int64  `json:"download_count"`
	} `json:"assets"`
}

// downloads is the number of downloads of repo: the download counts of the assets of all its releases (drafts and
// prereleases included, as GitHub lists them), checksums and signatures left out. It reads the list page by page,
// following GitHub's next link only on the API's own host, so the token never goes elsewhere.
func (m *Module) downloads(ctx context.Context, repo string) (int64, error) {
	if !validRepo(repo) {
		return 0, fmt.Errorf("%q is not a GitHub repository (owner/name)", repo)
	}
	var total int64
	next := m.api + "/repos/" + repo + "/releases?per_page=100"
	for page := 1; next != ""; page++ {
		if page > maxPages {
			return 0, fmt.Errorf("more than %d pages of releases", maxPages)
		}
		if !strings.HasPrefix(next, m.api+"/") {
			return 0, errors.New("GitHub's next page of releases is on another host")
		}
		resp, err := m.get(ctx, next)
		if err != nil {
			return 0, err
		}
		var list []ghListed
		if resp.StatusCode != http.StatusOK {
			io.Copy(io.Discard, io.LimitReader(resp.Body, maxReply))
			resp.Body.Close()
			return 0, fmt.Errorf("GitHub answered %s for the release list", resp.Status)
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxReply)).Decode(&list)
		resp.Body.Close()
		if err != nil {
			return 0, fmt.Errorf("GitHub's answer is not a release list: %w", err)
		}
		for _, r := range list {
			for _, a := range r.Assets {
				if countedAsset(a.Name) && a.Downloads > 0 {
					total += a.Downloads
				}
			}
		}
		next = nextLink(resp.Header)
	}
	return total, nil
}

// countedAsset reports whether downloads of the file name count: checksums and signatures do not.
func countedAsset(name string) bool {
	return name != "SHA256SUMS" && name != "SHA256SUMS.asc" && !strings.HasSuffix(name, ".sha256") && !strings.HasSuffix(name, ".asc")
}

// nextLink is the rel="next" address of a Link header; "" when there is none.
func nextLink(h http.Header) string {
	for _, part := range strings.Split(h.Get("Link"), ",") {
		target, params, ok := strings.Cut(part, ";")
		if !ok || !strings.Contains(params, `rel="next"`) {
			continue
		}
		target = strings.TrimSpace(target)
		if strings.HasPrefix(target, "<") && strings.HasSuffix(target, ">") {
			return target[1 : len(target)-1]
		}
	}
	return ""
}

// downloadOf reports whether u is a file download of repo's releases: https://github.com/{repo}/releases/download/…
// (owner and name in any case, as GitHub takes them), with nothing that could lead elsewhere once a browser resolves it.
func downloadOf(repo, u string) bool {
	prefix := "https://github.com/" + repo + "/releases/download/"
	if len(u) <= len(prefix) || !strings.EqualFold(u[:len(prefix)], prefix) {
		return false
	}
	rest := u[len(prefix):]
	low := strings.ToLower(rest)
	if strings.Contains(rest, "..") || strings.ContainsAny(rest, `\?#`) ||
		strings.Contains(low, "%2e") || strings.Contains(low, "%2f") || strings.Contains(low, "%5c") {
		return false
	}
	for _, r := range rest {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// cut shortens s to n bytes at most, on a rune boundary.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
