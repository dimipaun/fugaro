package credsvc

// The config-mirror act on a GitHub mirror repository (GM3, D4099): the same
// act as configmirror_test.go, committed through the git data API with an
// installation token the service mints and never returns.

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

const (
	ghMirrorRepo   = "acme/mirror"
	ghMirrorHead   = "d0d0d0"
	ghMirrorCommit = "c1c1c1"
)

// ghMirrorFake is the few api.github.com calls the act makes, with the state a
// repository has: branches, the files at a commit and what was written.
type ghMirrorFake struct {
	t   *testing.T
	srv *httptest.Server
	tok string

	mu            sync.Mutex
	installed     bool
	defaultBranch string
	branches      map[string]string // branch -> head sha
	files         map[string][]byte // "sha/path" -> bytes
	seen          []ghSeen
	blob          []byte
	tree          map[string]any
	commit        map[string]any
	patched       map[string]any
}

func newGHMirrorFake(t *testing.T) *ghMirrorFake {
	f := &ghMirrorFake{t: t, installed: true, defaultBranch: "main", tok: fakeCred(t, "mirror-token"),
		branches: map[string]string{"main": ghMirrorHead}, files: map[string][]byte{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *ghMirrorFake) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, ghSeen{method: r.Method, path: r.URL.Path, body: string(raw), auth: r.Header.Get("Authorization")})
	reply := func(status int, v any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	repo := "/repos/" + ghMirrorRepo
	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && p == repo+"/installation":
		if !f.installed {
			reply(404, map[string]any{"message": "Not Found"})
			return
		}
		reply(200, map[string]any{"id": 777})
	case r.Method == http.MethodPost && strings.HasSuffix(p, "/access_tokens"):
		reply(201, map[string]any{"token": f.tok, "expires_at": ghExpiry.UTC().Format("2006-01-02T15:04:05Z")})
	case r.Method == http.MethodGet && p == repo:
		reply(200, map[string]any{"default_branch": f.defaultBranch})
	case r.Method == http.MethodGet && strings.HasPrefix(p, repo+"/git/ref/heads/"):
		if sha, ok := f.branches[strings.TrimPrefix(p, repo+"/git/ref/heads/")]; ok {
			reply(200, map[string]any{"object": map[string]any{"sha": sha}})
			return
		}
		reply(404, map[string]any{"message": "Not Found"})
	case r.Method == http.MethodGet && strings.HasPrefix(p, repo+"/contents/"):
		if b, ok := f.files[r.URL.Query().Get("ref")+"/"+strings.TrimPrefix(p, repo+"/contents/")]; ok {
			_, _ = w.Write(b)
			return
		}
		reply(404, map[string]any{"message": "Not Found"})
	case r.Method == http.MethodGet && strings.HasPrefix(p, repo+"/git/commits/"):
		reply(200, map[string]any{"tree": map[string]any{"sha": "tree0"}})
	case r.Method == http.MethodPost && p == repo+"/git/blobs":
		f.blob, _ = base64.StdEncoding.DecodeString(in["content"].(string))
		reply(201, map[string]any{"sha": "blob1"})
	case r.Method == http.MethodPost && p == repo+"/git/trees":
		f.tree = in
		reply(201, map[string]any{"sha": "tree1"})
	case r.Method == http.MethodPost && p == repo+"/git/commits":
		f.commit = in
		reply(201, map[string]any{"sha": ghMirrorCommit})
	case r.Method == http.MethodPost && p == repo+"/git/refs":
		f.branches[strings.TrimPrefix(in["ref"].(string), "refs/heads/")] = in["sha"].(string)
		reply(201, map[string]any{})
	case r.Method == http.MethodPatch && strings.HasPrefix(p, repo+"/git/refs/heads/"):
		f.patched = in
		f.branches[strings.TrimPrefix(p, repo+"/git/refs/heads/")] = in["sha"].(string)
		reply(200, map[string]any{})
	default:
		f.t.Errorf("the fake GitHub was asked for %s %s", r.Method, p)
		reply(404, map[string]any{})
	}
}

func (f *ghMirrorFake) count(method, suffix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.seen {
		if s.method == method && strings.HasSuffix(s.path, suffix) {
			n++
		}
	}
	return n
}

func mirrorGitHubSvc(t *testing.T, dir string, objs ConfigObjectReader) (*mirrorRig, *ghMirrorFake) {
	t.Helper()
	gh := newGHMirrorFake(t)
	m := mirrorSvc(t, dir, objs, func(s *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: ghTransport{srv: gh.srv}}
		cfg.RepoAppIDs = map[string]string{githubSlug(t, ghMirrorRepo): testAppID}
		s.src.docs = [][]byte{mintBundleDoc(t)}
		pol := &fakePolicy{shared: decodeTestPolicy(t, strings.Replace(proxyPolicyDoc(t), `"credentials":`,
			`"config_mirror": {"repo": "`+ghMirrorRepo+`", "dir": "`+dir+`"}, "credentials":`, 1)), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
	})
	return m, gh
}

func TestMirrorGitHubCommitsThePublishedBytes(t *testing.T) {
	m, gh := mirrorGitHubSvc(t, "ops/cfg", layerObjs())
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.ConfigMirrorAnswer
	if err := json.Unmarshal(body, &ans); err != nil || ans.Commit != ghMirrorCommit || ans.Branch != configMirrorBranch {
		t.Fatalf("the answer = %s (%v)", body, err)
	}
	if string(gh.blob) != "version: 3\n" {
		t.Errorf("the blob = %q", gh.blob)
	}
	entries, _ := gh.tree["tree"].([]any)
	e, _ := entries[0].(map[string]any)
	if len(entries) != 1 || e["path"] != "ops/cfg/repos.yaml" || e["mode"] != "100644" || e["type"] != "blob" || gh.tree["base_tree"] != "tree0" {
		t.Errorf("the tree = %v", gh.tree)
	}
	if ps, _ := gh.commit["parents"].([]any); len(ps) != 1 || ps[0] != ghMirrorHead || gh.commit["message"] != "config: layer 7" {
		t.Errorf("the commit = %v", gh.commit)
	}
	if gh.branches[configMirrorBranch] != ghMirrorCommit || gh.branches["main"] != ghMirrorHead {
		t.Errorf("the branches = %v", gh.branches)
	}
	if gh.count(http.MethodPost, "/pulls") != 0 {
		t.Error("the act opened a pull request")
	}
	line := m.onlyAuditLine(t)
	if line["purpose"] != PurposePersonAct || line["status"] != StatusOK || line["repository"] != githubSlug(t, ghMirrorRepo) || line["credential"] != config.GitHubAppKeySecret {
		t.Errorf("the audit line = %v", line)
	}
}

func TestMirrorGitHubAppendsToItsBranch(t *testing.T) {
	m, gh := mirrorGitHubSvc(t, "d", layerObjs())
	gh.branches[configMirrorBranch] = "b2b2b2"
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	if ps, _ := gh.commit["parents"].([]any); len(ps) != 1 || ps[0] != "b2b2b2" {
		t.Errorf("the commit's parents = %v", gh.commit["parents"])
	}
	if gh.patched["force"] != false || gh.count(http.MethodPost, "/git/refs") != 0 {
		t.Errorf("the branch moved by %v, want a fast-forward only", gh.patched)
	}
	// The branch already holds these bytes: nothing is written.
	gh.files[ghMirrorCommit+"/d/repos.yaml"] = []byte("version: 3\n")
	if resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount)); resp.StatusCode != 200 {
		t.Fatalf("repeat answered %d: %s", resp.StatusCode, body)
	}
	if n := gh.count(http.MethodPost, "/git/commits"); n != 1 {
		t.Errorf("a repeat wrote %d commits in all, want 1", n)
	}
}

func TestMirrorGitHubAppNotInstalled(t *testing.T) {
	m, gh := mirrorGitHubSvc(t, "d", layerObjs())
	gh.installed = false
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	e := proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "not installed")
	if len(e.Message) > 140 {
		t.Errorf("the refusal is %d bytes, want at most 140", len(e.Message))
	}
	if n := gh.count(http.MethodPost, "/git/commits") + gh.count(http.MethodPost, "/git/refs"); n != 0 {
		t.Errorf("%d writes without an installation", n)
	}
	if n := len(m.auditLines(t)); n != 1 {
		t.Errorf("%d audit lines for one refusal", n)
	}
}

func TestMirrorGitHubTokenNeverReturned(t *testing.T) {
	m, gh := mirrorGitHubSvc(t, "d", layerObjs())
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), gh.tok) || strings.Contains(m.audit.String(), gh.tok) {
		t.Error("the installation token left the service")
	}
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	for _, s := range gh.seen {
		if strings.HasSuffix(s.path, "/access_tokens") {
			_ = json.Unmarshal([]byte(s.body), &sent)
		} else if strings.Contains(s.path, "/git/") && s.auth != "Bearer "+gh.tok {
			t.Errorf("%s %s was not made with the minted token", s.method, s.path)
		}
	}
	if len(sent.Permissions) != 2 || sent.Permissions["contents"] != "write" || sent.Permissions["metadata"] != "read" {
		t.Errorf("the mint asked for %v, want contents write and metadata read", sent.Permissions)
	}
}

func TestMirrorGitHubRefusesAWorkflowDirAndAnUnpublishedGeneration(t *testing.T) {
	m, gh := mirrorGitHubSvc(t, ".github/workflows", layerObjs())
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "folder")
	m2, gh2 := mirrorGitHubSvc(t, "d", layerObjs())
	resp, body = m2.call(t, mirrorReq("layer", 8), m2.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "published generation")
	if len(gh.seen)+len(gh2.seen) != 0 {
		t.Error("a refused act reached GitHub")
	}
}

func TestMirrorGitHubRefusesADefaultBranchOfTheMirrorsName(t *testing.T) {
	m, gh := mirrorGitHubSvc(t, "d", layerObjs())
	gh.defaultBranch = configMirrorBranch
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	e := proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "default branch")
	if strings.Contains(e.Message, "before any credential") {
		t.Errorf("the refusal says no credential was read: %s", e.Message)
	}
	for _, s := range gh.seen {
		if s.method != http.MethodGet && !strings.HasSuffix(s.path, "/access_tokens") {
			t.Errorf("%s %s was a write", s.method, s.path)
		}
	}
}

// A recorded App for some other repository does not make this mirror a GitHub one.
func TestMirrorGitHubIsNotChosenByAnotherRepositorysApp(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs(), func(_ *svc, cfg *Config) {
		cfg.RepoAppIDs = map[string]string{githubSlug(t, "acme/other"): testAppID}
	})
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	if n := len(srcPosts(t, m.up)); n != 1 {
		t.Errorf("%d Bitbucket commits, want 1", n)
	}
}
