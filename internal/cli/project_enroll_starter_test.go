package cli

//fugaro:labels project

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func publishedLayerAt(t *testing.T, r *addRig, text string) {
	t.Helper()
	p := filepath.Join(r.dir, "runs", filepath.FromSlash(config.ReposKey))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// starterHost records the one publish a starter makes and the branch it was
// asked about.
type starterHost struct {
	got    []statePublish
	open   string // the pull request the branch already has, "" for none
	kind   string // the provider the command opened the host for
	asked  []string
	seeErr error
}

func (h *starterHost) Visibility(context.Context, string) (stateVisibility, error) {
	return stateVisibilityPrivate, nil
}

func (h *starterHost) OpenPR(_ context.Context, repo, branch string) (string, error) {
	h.asked = append(h.asked, repo+" "+branch)
	return h.open, h.seeErr
}

func (h *starterHost) Publish(_ context.Context, p statePublish) (string, error) {
	h.got = append(h.got, p)
	return "https://github.com/" + p.Repo + "/pull/7", nil
}

func useStarterHost(t *testing.T, h *starterHost) *starterHost {
	t.Helper()
	old := enrolStarterHosts
	enrolStarterHosts = func(*localcfg.Config) stateHostFor {
		return func(kind string) (stateHost, error) {
			h.kind = kind
			return h, nil
		}
	}
	t.Cleanup(func() { enrolStarterHosts = old })
	return h
}

// A repository with no fugaro.yaml gets a pull request for the minimal one and
// the enrolment stops there, writing nothing; one that has a file is enrolled
// as before and no pull request is opened.
func TestReposAddOpensAPullRequestForTheStarterFugaroYAML(t *testing.T) {
	t.Run("none", func(t *testing.T) {
		r := enrolRig(t)
		publishedLayerAt(t, r, testProjectLayer)
		host := useStarterHost(t, &starterHost{})
		file := enrolCheckoutFile(t)
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		before := readFileString(t, r.cfg)
		out, errOut, err := r.enrol(t, enrolRepo)
		if err != nil {
			t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
		}
		if len(host.got) != 1 {
			t.Fatalf("publishes = %d, want 1", len(host.got))
		}
		p := host.got[0]
		if p.Repo != enrolRepo || p.Path() != "fugaro.yaml" || p.Branch != enrolStarterBranch || !strings.HasPrefix(string(p.Bytes), minimalAnchored) || strings.Contains(string(p.Bytes), "agent") {
			t.Errorf("publish = %+v, want the minimal file on %s", p, enrolStarterBranch)
		}
		for _, want := range []string{"pull request https://github.com/" + enrolRepo + "/pull/7", "merge it, then run `fugaro project repos add " + enrolRepo + "` again"} {
			if !strings.Contains(out, want) {
				t.Errorf("the output lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, enrolNoteLine) {
			t.Errorf("the run planned the enrolment:\n%s", out)
		}
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("the checkout was written to: %v", err)
		}
		if got := readFileString(t, r.cfg); got != before {
			t.Errorf("the local config changed:\n%s", got)
		}
	})

	t.Run("one", func(t *testing.T) {
		r := enrolRig(t)
		publishedLayerAt(t, r, testProjectLayer)
		host := useStarterHost(t, &starterHost{})
		out, errOut, err := r.enrol(t, enrolRepo)
		if err != nil {
			t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
		}
		if len(host.got) != 0 {
			t.Errorf("a repository with a fugaro.yaml had a pull request opened: %+v", host.got)
		}
		if !strings.Contains(out, enrolNoteLine) {
			t.Errorf("the enrolment did not run:\n%s", out)
		}
	})
}

// The second run, before the first pull request is merged: the branch is not
// pushed again — the pull request the first run opened is the answer — and the
// person gets the same two lines, with nothing written.
func TestReposAddFindsTheStarterPullRequestAlreadyOpen(t *testing.T) {
	r := enrolRig(t)
	publishedLayerAt(t, r, testProjectLayer)
	pr := "https://github.com/" + enrolRepo + "/pull/7"
	host := useStarterHost(t, &starterHost{open: pr})
	file := enrolCheckoutFile(t)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	before := readFileString(t, r.cfg)
	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("the second project repos add %s failed: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if len(host.got) != 0 {
		t.Errorf("the second run pushed the branch again: %+v", host.got)
	}
	if len(host.asked) != 1 || host.asked[0] != enrolRepo+" "+enrolStarterBranch {
		t.Errorf("the run asked about %v, want one read of %s on %s", host.asked, enrolStarterBranch, enrolRepo)
	}
	for _, want := range []string{"pull request " + pr, "merge it, then run `fugaro project repos add " + enrolRepo + "` again"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, enrolNoteLine) {
		t.Errorf("the run planned the enrolment:\n%s", out)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the checkout was written to: %v", err)
	}
	if got := readFileString(t, r.cfg); got != before {
		t.Errorf("the local config changed:\n%s", got)
	}
}

// enrolRigLocalBitbucket is enrolRigLocal with enrolRepo enrolled as a Bitbucket
// one: a repository with no fugaro.yaml has no file to read its provider out of,
// so it is this machine's own entry that says which host the starter goes to.
var enrolRigLocalBitbucket = strings.Replace(
	strings.Replace(enrolRigLocal,
		`  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }`+"\n",
		`  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }`+"\n"+
			`  owner/repo-b: { provider: bitbucket, workflows: [web] }`+"\n", 1),
	"      - github/owner/repo-a\n",
	"      - github/owner/repo-a\n      - bitbucket/owner/repo-b\n", 1)

// starterService is the credentials service as the starter meets it: the proxy
// read of the open pull request and the act. It records what it was asked.
type starterService struct {
	srv   *httptest.Server
	mu    sync.Mutex
	paths []string
	auth  []string
	acts  []creds.PersonActRequest
	// refuse, when set, is the 503 message the act answers with.
	refuse string
}

func newStarterService(t *testing.T) *starterService {
	t.Helper()
	s := &starterService{}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		if r.URL.Path == creds.PersonActPath {
			var req creds.PersonActRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s.acts = append(s.acts, req)
			if s.refuse != "" {
				w.WriteHeader(http.StatusServiceUnavailable)
				json.NewEncoder(w).Encode(map[string]string{"message": s.refuse})
				return
			}
			io.WriteString(w, `{"url":"https://bitbucket.example/owner/repo-b/pull-requests/3","number":3,"branch":"fugaro/starter-fugaro-yaml","pushed":true}`)
			return
		}
		io.WriteString(w, `{"values":[],"is_private":true}`)
	}))
	t.Cleanup(s.srv.Close)
	oldID, oldHTTP := serviceReadIdentity, personProxyHTTP
	serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: identityTokenFixture}, nil
	}
	personProxyHTTP = s.srv.Client()
	t.Cleanup(func() { serviceReadIdentity, personProxyHTTP = oldID, oldHTTP })
	return s
}

func (s *starterService) rigLocal() string {
	return enrolRigLocalBitbucket + "credentials_service: { url: " + s.srv.URL + " }\n"
}

func removeStarterFile(t *testing.T) {
	t.Helper()
	if err := os.Remove(enrolCheckoutFile(t)); err != nil {
		t.Fatal(err)
	}
}

// A Bitbucket repository with no fugaro.yaml gets its starter through the
// credentials service's act: the person's ID token is all this machine sends,
// and no secret is read.
func TestEnrolStarterBitbucketThroughService(t *testing.T) {
	svc := newStarterService(t)
	r := enrolRigOver(t, svc.rigLocal())
	publishedLayerAt(t, r, testProjectLayer)
	asked := stubStarterSecrets(t, nil)
	removeStarterFile(t)

	out, errOut, err := r.enrol(t, enrolRepo)
	if err != nil {
		t.Fatalf("project repos add %s: %v\nstdout:\n%s\nstderr:\n%s", enrolRepo, err, out, errOut)
	}
	if len(*asked) != 0 {
		t.Errorf("the starter read the secrets %v", *asked)
	}
	if len(svc.acts) != 1 {
		t.Fatalf("acts = %d, want 1", len(svc.acts))
	}
	a := svc.acts[0]
	if a.Act != creds.PersonActStarter || a.Repository != enrolRepo || !strings.Contains(string(a.Content), "provider: bitbucket") {
		t.Errorf("act = %+v, want the starter with the bitbucket provider", a)
	}
	for _, h := range svc.auth {
		if h != "Bearer "+identityTokenFixture {
			t.Errorf("a call carried %q, want the person's ID token alone", h)
		}
	}
	if !strings.Contains(out, "pull-requests/3") {
		t.Errorf("the output names no pull request:\n%s", out)
	}
}

// The service down is one line naming doctor.
func TestEnrolStarterBitbucketServiceDown(t *testing.T) {
	svc := newStarterService(t)
	r := enrolRigOver(t, svc.rigLocal())
	publishedLayerAt(t, r, testProjectLayer)
	removeStarterFile(t)
	svc.srv.Close()

	out, errOut, err := r.enrol(t, enrolRepo)
	if err == nil {
		t.Fatalf("a starter with the service down succeeded:\n%s%s", out, errOut)
	}
	if strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "doctor") || strings.Contains(err.Error(), "secrets set") {
		t.Errorf("the refusal is not one line naming doctor: %q", err)
	}
}

// An agent's session is refused before the service is asked, on Bitbucket.
func TestEnrolStarterAgentRefusedBeforeService(t *testing.T) {
	svc := newStarterService(t)
	r := enrolRigOver(t, svc.rigLocal())
	publishedLayerAt(t, r, testProjectLayer)
	removeStarterFile(t)
	t.Setenv(agentMarkers[0], "1")

	out, errOut, err := r.enrolOwnerAt(t, enrolRepo)
	if err == nil {
		t.Fatalf("a coding agent's session opened the starter:\n%s%s", out, errOut)
	}
	if !strings.Contains(err.Error(), initflow.AgentRefusal(agentMarkers[0])) {
		t.Errorf("the refusal is not the session's own: %v", err)
	}
	if len(svc.paths) != 0 {
		t.Errorf("a refused session reached the service: %v", svc.paths)
	}
}

// stubStarterSecrets replaces the secret read and records the IDs it is asked
// for: a Bitbucket push reads none.
func stubStarterSecrets(t *testing.T, answers map[string][]byte) *[]string {
	t.Helper()
	var asked []string
	old := readSecretValue
	readSecretValue = func(_ context.Context, _ *localcfg.Config, id string) ([]byte, error) {
		asked = append(asked, id)
		if v, ok := answers[id]; ok {
			return v, nil
		}
		return nil, gcp.ErrNoVersion
	}
	t.Cleanup(func() { readSecretValue = old })
	return &asked
}

// The starter is a person's step and not a coding agent's, on either provider:
// it opens a pull request in the operator's own repository, under their own
// credentials, and the one confirmation every other write of `project repos
// add` takes is never reached on this path — the enrolment stops until that
// pull request is merged, so the confirmation is not what a session meets here.
// The refusal comes before a host is opened, which the GitHub subtest pins
// and TestEnrolStarterAgentRefusedBeforeService pins for Bitbucket.
func TestReposAddStarterRefusedInAnAgentSession(t *testing.T) {
	t.Run("github", func(t *testing.T) {
		r := enrolRig(t)
		publishedLayerAt(t, r, testProjectLayer)
		host := useStarterHost(t, &starterHost{})
		if err := os.Remove(enrolCheckoutFile(t)); err != nil {
			t.Fatal(err)
		}
		before := readFileString(t, r.cfg)
		t.Setenv(agentMarkers[0], "1")

		out, errOut, err := r.enrolOwnerAt(t, enrolRepo)
		if err == nil {
			t.Fatalf("a coding agent's session opened the starter pull request:\n%s%s", out, errOut)
		}
		if !strings.Contains(err.Error(), initflow.AgentRefusal(agentMarkers[0])) {
			t.Errorf("the refusal is not the session's own: %v", err)
		}
		if len(host.got) != 0 || len(host.asked) != 0 {
			t.Errorf("a refused session reached the host: publishes %+v, asked %v", host.got, host.asked)
		}
		if got := readFileString(t, r.cfg); got != before {
			t.Errorf("the refused run wrote the local config:\n%s", got)
		}
	})
}
