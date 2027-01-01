package github

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// What one read of an artifact may cost. An artifact is written by whatever
// the CI run executed, so none of its sizes or names is believed.
const (
	actionsPageSize    = 100
	actionsMaxPages    = 3
	maxArtifacts       = 50
	maxZipBytes        = 32 << 20
	maxDownloadBytes   = 64 << 20
	maxZipEntries      = 1000
	maxUnzippedBytes   = 128 << 20
	maxZipRatio        = 200
	zipRatioFloor      = 1 << 20 // a small file may compress arbitrarily well
	artifactTimeout    = 5 * time.Minute
	actionsTokenMinTTL = artifactTimeout
)

// ActionsOptions configure an Actions.
type ActionsOptions struct {
	Owner, Repo string
	// Token holds actions: read and nothing else (D5001).
	Token   gitprov.TokenSource
	BaseURL string       // REST API root; empty means DefaultBaseURL
	HTTP    *http.Client // nil means the default timeouts
	// MergedPRs and ChangedFiles are the run's clone's answers: the host is
	// not asked.
	MergedPRs    func(ctx context.Context, from, to string) ([]int, error)
	ChangedFiles func(ctx context.Context, from, to string) ([]string, error)
}

// Actions reads one repository's GitHub Actions runs and artifacts.
type Actions struct {
	o        ActionsOptions
	api      *httpjson.Client
	download *http.Client // never follows a redirect
}

// NewActions returns a reader for o.
func NewActions(o ActionsOptions) (*Actions, error) {
	if o.Owner == "" || o.Repo == "" || o.Token == nil {
		return nil, errors.New("github: owner, repository and a token source are required")
	}
	if o.BaseURL == "" {
		o.BaseURL = DefaultBaseURL
	}
	o.BaseURL = strings.TrimSuffix(o.BaseURL, "/")
	download := http.Client{Timeout: artifactTimeout}
	if o.HTTP != nil {
		download = *o.HTTP
	}
	download.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	a := &Actions{o: o, download: &download}
	a.api = &httpjson.Client{
		BaseURL: o.BaseURL, HTTP: o.HTTP,
		Header: http.Header{
			"Accept":               {"application/vnd.github+json"},
			"X-Github-Api-Version": {"2022-11-28"},
			"User-Agent":           {"fugaro"},
		},
		Auth: a.auth,
	}
	return a, nil
}

func (a *Actions) auth(ctx context.Context) (string, error) {
	tok, _, err := a.o.Token.Token(ctx, actionsTokenMinTTL)
	return "Bearer " + tok, err
}

func (a *Actions) path(suffix string) string {
	return "/repos/" + url.PathEscape(a.o.Owner) + "/" + url.PathEscape(a.o.Repo) + "/actions" + suffix
}

// Runs implements testreg.CIRuns, newest first within each of
// gitprov.FullCIEvents. Other events are not asked for, so a fork's runs do not
// use up the cap.
func (a *Actions) Runs(ctx context.Context, workflow, branch string) ([]gitprov.CIRun, error) {
	// PathEscape leaves dots, and a ".." segment would name another endpoint.
	if workflow == "" || workflow == "." || workflow == ".." || branch == "" {
		return nil, errors.New("listing CI runs: a workflow and a branch are required")
	}
	var out []gitprov.CIRun
	for _, event := range gitprov.FullCIEvents {
		runs, err := a.eventRuns(ctx, workflow, branch, event)
		if err != nil {
			return nil, fmt.Errorf("listing the runs of workflow %q: %w", workflow, err)
		}
		out = append(out, runs...)
	}
	return out, nil
}

func (a *Actions) eventRuns(ctx context.Context, workflow, branch, event string) ([]gitprov.CIRun, error) {
	q := url.Values{"branch": {branch}, "event": {event}, "status": {"completed"}, "per_page": {fmt.Sprint(actionsPageSize)}}
	next := a.path("/workflows/" + url.PathEscape(workflow) + "/runs?" + q.Encode())
	var out []gitprov.CIRun
	// shortcut: only the newest 300 runs of an event are listed; older history
	// is not read.
	for page := 0; next != "" && page < actionsMaxPages; page++ {
		var reply struct {
			Runs []struct {
				ID             int64     `json:"id"`
				SHA            string    `json:"head_sha"`
				Event          string    `json:"event"`
				Status         string    `json:"status"`
				Conclusion     string    `json:"conclusion"`
				At             time.Time `json:"created_at"`
				HeadRepository struct {
					FullName string `json:"full_name"`
				} `json:"head_repository"`
			} `json:"workflow_runs"`
		}
		var err error
		if next, err = a.api.DoPage(ctx, "GET", next, nil, &reply); err != nil {
			return nil, err
		}
		for _, r := range reply.Runs {
			if r.Status != "completed" || r.Conclusion == "cancelled" {
				continue
			}
			// A deleted fork has no head repository: HeadRepo stays empty,
			// which is never this repository.
			out = append(out, gitprov.CIRun{ID: r.ID, SHA: r.SHA, HeadRepo: r.HeadRepository.FullName, Event: r.Event, Conclusion: r.Conclusion, At: r.At})
		}
	}
	return out, nil
}

type artifactRef struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size_in_bytes"`
	Expired bool   `json:"expired"`
}

// Artifacts implements testreg.CIRuns. Any artifact past a bound fails the
// whole read: part of a run's results must not pass for all of them. An error
// that would come back wraps gitprov.ErrBadArtifact.
func (a *Actions) Artifacts(ctx context.Context, run int64, prefix string) ([]gitprov.CIArtifact, error) {
	refs, err := a.listArtifacts(ctx, run, prefix)
	if err != nil {
		return nil, fmt.Errorf("listing the artifacts of run %d: %w", run, err)
	}
	downloadLeft, unzippedLeft := int64(maxDownloadBytes), int64(maxUnzippedBytes)
	var out []gitprov.CIArtifact
	for _, ref := range refs {
		limit := min(downloadLeft, maxZipBytes)
		if ref.Size > limit {
			return nil, fmt.Errorf("artifact %d of run %d: %w: %d bytes is over the download limit", ref.ID, run, gitprov.ErrBadArtifact, ref.Size)
		}
		data, err := a.fetch(ctx, fmt.Sprintf("/artifacts/%d/zip", ref.ID), limit)
		if err != nil {
			return nil, fmt.Errorf("downloading artifact %d of run %d: %w", ref.ID, run, err)
		}
		downloadLeft -= int64(len(data))
		files, n, err := unzip(data, unzippedLeft)
		if err != nil {
			return nil, fmt.Errorf("artifact %d of run %d: %w: %w", ref.ID, run, gitprov.ErrBadArtifact, err)
		}
		unzippedLeft -= n
		out = append(out, gitprov.CIArtifact{Name: ref.Name, Files: files})
	}
	return out, nil
}

func (a *Actions) listArtifacts(ctx context.Context, run int64, prefix string) ([]artifactRef, error) {
	next := a.path(fmt.Sprintf("/runs/%d/artifacts?per_page=%d", run, actionsPageSize))
	// A re-run lists every attempt's artifacts: the highest ID of a name is the
	// one that stands.
	newest := map[string]artifactRef{}
	for page := 0; next != ""; page++ {
		if page == actionsMaxPages {
			return nil, fmt.Errorf("%w: too many pages of artifacts", gitprov.ErrBadArtifact)
		}
		var reply struct {
			Artifacts []artifactRef `json:"artifacts"`
		}
		var err error
		if next, err = a.api.DoPage(ctx, "GET", next, nil, &reply); err != nil {
			return nil, err
		}
		for _, r := range reply.Artifacts {
			if p, ok := newest[r.Name]; strings.HasPrefix(r.Name, prefix) && (!ok || r.ID > p.ID) {
				newest[r.Name] = r
			}
		}
	}
	var out []artifactRef
	expired := false
	for _, name := range slices.Sorted(maps.Keys(newest)) {
		r := newest[name]
		if r.Expired {
			expired = true
			continue
		}
		if len(out) == maxArtifacts {
			return nil, fmt.Errorf("%w: more than %d artifacts", gitprov.ErrBadArtifact, maxArtifacts)
		}
		out = append(out, r)
	}
	// What is left of a run is not a full one. With all of it expired there is
	// nothing to read, which is no error.
	if expired && len(out) > 0 {
		return nil, fmt.Errorf("%w: some of its artifacts expired", gitprov.ErrBadArtifact)
	}
	return out, nil
}

// maxLogTail is how much of a job's log is kept.
const maxLogTail = 64 << 10

// logTime is the time Actions puts before each line of a log.
var logTime = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d\d-\d\dT[\d:.]+Z ?`)

// JobLog is the end of one job's log, up to its last error: what follows are the
// steps that clean up. It is whatever the job printed.
func (a *Actions) JobLog(ctx context.Context, job int64) (string, error) {
	// shortcut: a log over maxZipBytes is not read; stream it if that is ever met.
	data, err := a.fetch(ctx, fmt.Sprintf("/jobs/%d/logs", job), maxZipBytes)
	if err != nil {
		return "", fmt.Errorf("reading the log of job %d: %w", job, err)
	}
	if at := bytes.LastIndex(data, []byte("##[error]")); at >= 0 {
		if end := bytes.IndexByte(data[at:], '\n'); end >= 0 {
			data = data[:at+end]
		}
	}
	if cut := len(data) - maxLogTail; cut > 0 {
		// From a whole line on, so that a secret cut in two is not missed.
		data = data[cut:]
		data = data[bytes.IndexByte(data, '\n')+1:]
	}
	return logTime.ReplaceAllString(strings.ToValidUTF8(string(data), ""), ""), nil
}

// fetch downloads one file of Actions. The API answers with a redirect to a
// signed URL on a storage host, which is followed here by hand so that the
// token stays with the API: Go's own redirect would keep it for a subdomain.
// The path is built from an ID, never taken from the listing.
func (a *Actions) fetch(ctx context.Context, path string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, artifactTimeout)
	defer cancel()
	auth, err := a.auth(ctx)
	if err != nil {
		return nil, err
	}
	api := a.o.BaseURL + a.path(path)
	resp, err := a.get(ctx, api, auth)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	// The listing just worked, so the file is gone for good.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return nil, fmt.Errorf("%w: HTTP %d", gitprov.ErrBadArtifact, resp.StatusCode)
	}
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return nil, fmt.Errorf("HTTP %d, not a redirect to the file", resp.StatusCode)
	}
	loc, err := resp.Location()
	if err != nil {
		return nil, errors.New("a redirect with no usable location")
	}
	// Plain http only where the API itself is, which is a test server.
	if loc.Scheme != "https" && !strings.HasPrefix(a.o.BaseURL, "http://") {
		return nil, errors.New("redirected to a URL that is not https")
	}
	resp, err = a.get(ctx, loc.String(), "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the storage host answered HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("reading the file: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: over the download limit", gitprov.ErrBadArtifact)
	}
	return data, nil
}

// get is one request with no redirect followed. Its error carries no URL: the
// storage host's is signed.
func (a *Actions) get(ctx context.Context, u, auth string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("a URL that cannot be requested")
	}
	req.Header.Set("User-Agent", "fugaro")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := a.download.Do(req)
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return resp, err
}

// unzip returns the files' contents, at most limit bytes in all, and their
// total. Entry names are checked and then dropped: nothing is written to disk.
func unzip(data []byte, limit int64) ([][]byte, int64, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, 0, fmt.Errorf("not a zip file: %w", err)
	}
	if len(zr.File) > maxZipEntries {
		return nil, 0, fmt.Errorf("more than %d zip entries", maxZipEntries)
	}
	var files [][]byte
	var total int64
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
			return nil, 0, fmt.Errorf("zip entry %q is not a path inside the archive", f.Name)
		}
		if f.Mode().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() {
			return nil, 0, fmt.Errorf("zip entry %q is not a regular file", f.Name)
		}
		b, err := readEntry(f, limit-total)
		if err != nil {
			return nil, 0, fmt.Errorf("zip entry %q: %w", f.Name, err)
		}
		total += int64(len(b))
		if total > zipRatioFloor && total/maxZipRatio > int64(len(data)) {
			return nil, 0, fmt.Errorf("the zip expands more than %d times", maxZipRatio)
		}
		files = append(files, b)
	}
	return files, total, nil
}

// readEntry counts the bytes itself: the size an archive declares is its own
// claim.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("over the unzipped size limit")
	}
	return b, nil
}

// MergedPRs implements testreg.CIRuns.
func (a *Actions) MergedPRs(ctx context.Context, from, to string) ([]int, error) {
	if a.o.MergedPRs == nil {
		return nil, errors.New("github: no clone to list merged pull requests from")
	}
	return a.o.MergedPRs(ctx, from, to)
}

// ChangedFiles implements testreg.CIRuns.
func (a *Actions) ChangedFiles(ctx context.Context, from, to string) ([]string, error) {
	if a.o.ChangedFiles == nil {
		return nil, errors.New("github: no clone to list changed files from")
	}
	return a.o.ChangedFiles(ctx, from, to)
}
