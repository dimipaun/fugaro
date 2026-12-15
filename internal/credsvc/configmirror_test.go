package credsvc

// The config-mirror act (GM2, D4099): the service commits the published
// project config, read by itself, to the node's repository on one branch.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

const mirrorRepo = testWorkspace + "/mirror"

type fakeConfigObjects map[string][]byte

func (f fakeConfigObjects) ReadGeneration(_ context.Context, key string, gen int64) ([]byte, error) {
	if b, ok := f[key+"#"+strconv.FormatInt(gen, 10)]; ok {
		return b, nil
	}
	return nil, blobx.ErrNotExist
}

type mirrorRig struct {
	*svc
	up    *proxyUpstream
	bb    *actBitbucket
	files map[string][]byte // path under the mirror repo's branch head
}

func mirrorSvc(t *testing.T, dir string, objs ConfigObjectReader, mutate ...func(*svc, *Config)) *mirrorRig {
	t.Helper()
	m := &mirrorRig{files: map[string][]byte{}}
	s, up, bb, _ := personActSvc(t, append([]func(*svc, *Config){func(s *svc, cfg *Config) {
		doc := strings.Replace(proxyPolicyDoc(t), `"credentials":`,
			`"config_mirror": {"repo": "`+mirrorRepo+`", "dir": "`+dir+`"}, "credentials":`, 1)
		pol := &fakePolicy{shared: decodeTestPolicy(t, doc), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
		cfg.ConfigObjects = objs
	}}, mutate...)...)
	m.svc, m.up, m.bb = s, up, bb
	up.mu.Lock()
	base := up.answer
	up.answer = func(r *http.Request) proxyAnswer {
		if i := strings.Index(r.URL.Path, "/src/"); r.Method == http.MethodGet && i >= 0 {
			parts := strings.SplitN(r.URL.Path[i+len("/src/"):], "/", 2)
			if len(parts) == 2 {
				if b, ok := m.files[parts[1]]; ok {
					return proxyAnswer{status: 200, body: b}
				}
			}
			return proxyAnswer{status: 404, body: []byte(`{}`)}
		}
		a := base(r)
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/src") {
			bb.mu.Lock()
			bb.branches[configMirrorBranch] = true
			bb.mu.Unlock()
		}
		return a
	}
	up.mu.Unlock()
	return m
}

func (m *mirrorRig) call(t *testing.T, body any, tok string) (*http.Response, []byte) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return m.callPerson(t, PersonActPath, string(b), tok)
}

func mirrorReq(doc string, gen int64) creds.ConfigMirrorRequest {
	return creds.ConfigMirrorRequest{Act: creds.PersonActConfigMirror, Document: doc, Generation: gen, Message: "config: layer 7"}
}

var layerObjs = func() fakeConfigObjects {
	return fakeConfigObjects{config.LayerKey + "#7": []byte("version: 3\n"), configMirrorProjectKey + "#9": []byte("name: p\n")}
}

func TestMirrorCommitsThePublishedBytes(t *testing.T) {
	m := mirrorSvc(t, "ops/cfg", layerObjs())
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.ConfigMirrorAnswer
	if err := json.Unmarshal(body, &ans); err != nil || ans.Commit != personActHead || ans.Branch != "fugaro/config-mirror" {
		t.Fatalf("the answer = %s (%v)", body, err)
	}
	posts := srcPosts(t, m.up)
	if len(posts) != 1 {
		t.Fatalf("%d commits, want one", len(posts))
	}
	f := posts[0]
	if f.Get("ops/cfg/layer.yaml") != "version: 3\n" || f.Get("branch") != "fugaro/config-mirror" || f.Get("message") != "config: layer 7" {
		t.Errorf("the commit form = %v", f)
	}
	for _, c := range m.up.calls() {
		if !strings.Contains(c.path, "/repositories/workspace-a/mirror") {
			t.Errorf("%s %s left the node's repository", c.method, c.path)
		}
		if c.method == http.MethodPost && strings.HasSuffix(c.path, "/pullrequests") {
			t.Error("the act opened a pull request")
		}
	}
	checkActLine(t, m.svc, bitbucketSlug(t, mirrorRepo), StatusOK)

	r2 := mirrorSvc(t, "", layerObjs())
	resp, body = r2.call(t, mirrorReq("project", 9), r2.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("project answered %d: %s", resp.StatusCode, body)
	}
	if p := srcPosts(t, r2.up); len(p) != 1 || p[0].Get("project-config.yaml") != "name: p\n" {
		t.Errorf("a root-dir commit = %v", p)
	}
}

func TestMirrorRefusesAnUnpublishedGeneration(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs())
	for name, req := range map[string]creds.ConfigMirrorRequest{
		"absent":              mirrorReq("layer", 8),
		"another document's":  mirrorReq("project", 7),
		"the layer's reverse": mirrorReq("layer", 9),
	} {
		resp, body := m.call(t, req, m.personToken(testPersonAccount))
		proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "published generation")
		if n := len(srcPosts(t, m.up)); n != 0 {
			t.Errorf("%s: %d commits", name, n)
		}
	}
	if n := len(m.auditLines(t)); n != 3 {
		t.Errorf("%d audit lines for 3 refusals", n)
	}
}

func TestMirrorRefusesNonOperator(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs())
	for name, tok := range map[string]string{
		"a stranger":      m.personToken("stranger@example.invalid"),
		"a run's job":     m.jobToken(),
		"a build":         m.buildToken(),
		"an orchestrator": m.personToken(testOrchestratorAccount),
		"a coordinator":   m.personToken(testCoordinatorAccount),
	} {
		resp, body := m.call(t, mirrorReq("layer", 7), tok)
		if resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d: %s", name, resp.StatusCode, body)
		}
	}
	if n := m.up.count(); n != 0 || len(m.auditLines(t)) != 0 {
		t.Errorf("upstream %d calls, %d lines", n, len(m.auditLines(t)))
	}
}

func TestMirrorOnlyToTheNodesRepo(t *testing.T) {
	// The body has no field that names a repository, a path, a branch or bytes.
	m := mirrorSvc(t, "d", layerObjs())
	for _, extra := range []string{`"repository":"` + personActRepo + `"`, `"file":"x"`, `"branch":"main"`, `"content":"eA=="`, `"dir":"."`} {
		body := `{"act":"config-mirror","document":"layer","generation":7,` + extra + `}`
		resp, b := m.callPerson(t, PersonActPath, body, m.personToken(testPersonAccount))
		proxyRefused(t, resp, b, StatusRequestRefused, ErrorRequestRefused, "fields")
	}
	// No mirror published: refused naming the fix.
	n := mirrorSvc(t, "d", layerObjs(), func(s *svc, cfg *Config) {
		pol := &fakePolicy{shared: decodeTestPolicy(t, proxyPolicyDoc(t)), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
	})
	resp, b := n.call(t, mirrorReq("layer", 7), n.personToken(testPersonAccount))
	proxyRefused(t, resp, b, StatusRequestRefused, ErrorRequestRefused, "config_mirror")
	if c := n.up.count(); c != 0 {
		t.Errorf("%d upstream calls with no mirror published", c)
	}
}

func TestMirrorAppendsToItsBranch(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs())
	m.bb.mu.Lock()
	m.bb.branches[configMirrorBranch] = true
	m.bb.mu.Unlock()
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	if p := srcPosts(t, m.up); len(p) != 1 || p[0].Get("branch") != configMirrorBranch || p[0].Get("parents") != personActHead {
		t.Fatalf("the commit form = %v", p)
	}
	// The branch already holds these bytes: nothing is written.
	m.files["d/layer.yaml"] = []byte("version: 3\n")
	resp, body = m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	if resp.StatusCode != 200 {
		t.Fatalf("repeat answered %d: %s", resp.StatusCode, body)
	}
	if n := len(srcPosts(t, m.up)); n != 1 {
		t.Errorf("a repeat wrote %d commits in all, want 1", n)
	}
}

func TestMirrorRefusesAWorkflowDir(t *testing.T) {
	for _, dir := range []string{".github/workflows", ".github", "a/.GitHub", ".bitbucket", ".bitbucket-x/y"} {
		m := mirrorSvc(t, dir, layerObjs())
		resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
		proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "folder")
		if n := m.up.count(); n != 0 {
			t.Errorf("%q reached the upstream %d times", dir, n)
		}
	}
}

func TestMirrorRateLimited(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs())
	tok := m.personToken(testPersonAccount)
	for i := 0; i < mergeMintPerRepo; i++ {
		m.bb.mu.Lock()
		delete(m.bb.branches, configMirrorBranch)
		m.bb.mu.Unlock()
		if resp, body := m.call(t, mirrorReq("layer", 7), tok); resp.StatusCode != 200 {
			t.Fatalf("call %d answered %d: %s", i, resp.StatusCode, body)
		}
	}
	m.bb.mu.Lock()
	delete(m.bb.branches, configMirrorBranch)
	m.bb.mu.Unlock()
	resp, body := m.call(t, mirrorReq("layer", 7), tok)
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "10 times an hour")
	if n := len(srcPosts(t, m.up)); n != mergeMintPerRepo {
		t.Errorf("%d commits, want %d", n, mergeMintPerRepo)
	}
}

func TestMirrorAuditFailsClosed(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs(), func(_ *svc, cfg *Config) {
		cfg.AuditLog = &recordHandler{err: errors.New("the log is not recording")}
	})
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "audited")
	if n := len(srcPosts(t, m.up)); n != 0 {
		t.Errorf("an unaudited act wrote %d commits", n)
	}
}

func TestMirrorNoReaderFailsClosed(t *testing.T) {
	m := mirrorSvc(t, "d", nil)
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "reads no published")
}

func TestMirrorRefusesAnEmptyBranchHead(t *testing.T) {
	m := mirrorSvc(t, "d", layerObjs())
	m.up.mu.Lock()
	base := m.up.answer
	m.up.answer = func(r *http.Request) proxyAnswer {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/refs/branches") && strings.Contains(r.URL.Query().Get("q"), configMirrorBranch) {
			return proxyAnswer{status: 200, body: []byte(`{"values":[{"name":"` + configMirrorBranch + `","target":{"hash":""}}]}`)}
		}
		return base(r)
	}
	m.up.mu.Unlock()
	resp, body := m.call(t, mirrorReq("layer", 7), m.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "head")
	if n := len(srcPosts(t, m.up)); n != 0 || len(m.auditLines(t)) != 1 {
		t.Errorf("%d commits, %d lines", n, len(m.auditLines(t)))
	}
}
