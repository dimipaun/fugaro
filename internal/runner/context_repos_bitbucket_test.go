package runner

//fugaro:labels core

// B3 of docs/cross-repo-context: a Bitbucket run clones its context
// repositories through the loopback forwarder, whose upstream here is a fake
// credentials service that attaches the read credential the job never holds.

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// bitbucketContextRun is a run on the Bitbucket provider with a forwarder
// pointed at a fake service serving remote as acme/lib. paths is every request
// path the service saw.
func bitbucketContextRun(t *testing.T, remote *testutil.HTTPRemote) (*run, string, func() []string) {
	t.Helper()
	r, work, _ := contextTestRun(t)
	r.providerKind = gitprov.KindBitbucket
	return r, work, attachForwarder(t, r, remote)
}

// attachForwarder starts a new forwarder (a new port) for r in front of a fake
// service, as a restarted execution has, and returns the paths the service saw.
func attachForwarder(t *testing.T, r *run, remote *testutil.HTTPRemote) func() []string {
	t.Helper()
	target, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		seen = append(seen, req.URL.Path)
		mu.Unlock()
		const prefix = gateway.GitProxyPrefix + "acme/lib.git"
		if !strings.HasPrefix(req.URL.Path, prefix) {
			http.Error(w, "not a context repository", http.StatusForbidden)
			return
		}
		// The service attaches the credential; the job never sends one.
		req.SetBasicAuth(github.GitUsername, contextToken)
		req.URL.Path = target.Path + strings.TrimPrefix(req.URL.Path, prefix)
		httputil.NewSingleHostReverseProxy(&url.URL{Scheme: target.Scheme, Host: target.Host}).ServeHTTP(w, req)
	}))
	t.Cleanup(svc.Close)
	f, err := gateway.StartGitForward(context.Background(), gateway.GitForwardOptions{
		Service: svc.URL,
		Identity: gateway.Service{
			IDToken:    func(context.Context) (string, error) { return "job-id-token-" + t.Name(), nil },
			RunIDToken: func() string { return "run-identity-" + t.Name() },
			Job:        "fugaro-run-job",
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.Background()) })
	r.forward = f
	r.credURL = gitops.CredentialURL(r.forwarderRemote("https://bitbucket.org/acme/app.git"))
	return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

// TestCloneContextsBitbucketPinnedThroughTheForwarder: the entry is split,
// canonicalised, cloned through the proxy path at its pinned commit, with the
// push URL disabled and no port, token or proxy path in the checkout's
// configuration.
func TestCloneContextsBitbucketPinnedThroughTheForwarder(t *testing.T) {
	pinned, remote := pinnedFixture(t)
	r, work, paths := bitbucketContextRun(t, remote)
	r.spec.ContextRepos = []string{"Acme/Lib.git@" + pinned}
	if err := r.cloneContextRepos(context.Background()); err != nil {
		t.Fatalf("cloning through the forwarder: %v", err)
	}
	dir := ContextRepoDir(work, "acme/lib")
	if head := testutil.Git(t, dir, "rev-parse", "HEAD"); head != pinned {
		t.Errorf("the checkout is at %s, want the pinned %s", head, pinned)
	}
	got := paths()
	if len(got) == 0 {
		t.Fatal("the service saw no request: the clone did not go through the forwarder")
	}
	for _, p := range got {
		if !strings.HasPrefix(p, gateway.GitProxyPrefix+"acme/lib.git") {
			t.Errorf("the service saw %q, want the proxy path of acme/lib.git alone", p)
		}
	}
	repo, err := gitops.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if origin, _ := repo.OriginURL(context.Background()); origin != "https://bitbucket.org/acme/lib.git" {
		t.Errorf("origin is %q, want the bitbucket.org URL: a forwarder port written into the checkout is dead on the next execution", origin)
	}
	cfg, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"127.0.0.1", contextToken, "insteadOf"} {
		if strings.Contains(string(cfg), bad) {
			t.Errorf("the checkout's git config holds %q:\n%s", bad, cfg)
		}
	}
	if push := testutil.Git(t, dir, "remote", "get-url", "--push", "origin"); push != gitops.NoPushURL {
		t.Errorf("the push URL is %q, want %q", push, gitops.NoPushURL)
	}
}

// TestCloneContextsBitbucketUnreachablePinnedStops: a commit the repository
// does not hold stops the run naming the entry; the default branch's tip is
// not read instead.
func TestCloneContextsBitbucketUnreachablePinnedStops(t *testing.T) {
	r, work, _ := bitbucketContextRun(t, contextRemote(t))
	sha := strings.Repeat("a", 40)
	r.spec.ContextRepos = []string{contextRepoFixture + "@" + sha}
	err := r.cloneContextRepos(context.Background())
	if err == nil {
		t.Fatal("an unreachable pinned commit did not stop the run")
	}
	if !strings.Contains(err.Error(), contextRepoFixture+"@"+sha) {
		t.Errorf("the refusal %q does not name the entry", err)
	}
	dir := ContextRepoDir(work, contextRepoFixture)
	if _, statErr := os.Stat(filepath.Join(dir, "lib.go")); statErr == nil {
		t.Errorf("the default branch's files are checked out at %s after a refused pin", dir)
	}
}

// TestCloneContextsBitbucketWithoutAForwarderIsRefused: no forwarder, no
// clone, and no direct bitbucket.org read in its place.
func TestCloneContextsBitbucketWithoutAForwarderIsRefused(t *testing.T) {
	r, work, _ := contextTestRun(t)
	r.providerKind = gitprov.KindBitbucket
	r.spec.ContextRepos = []string{contextRepoFixture}
	if err := r.cloneContextRepos(context.Background()); err == nil {
		t.Fatal("a Bitbucket run with no forwarder was not refused")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(work), ContextRepoRoot)); !os.IsNotExist(err) {
		t.Errorf("stat of the context root: %v, want not-exist", err)
	}
}

// TestCloneContextsBitbucketOtherProviderIsRefused: a provider with no context
// path is refused by its kind.
func TestCloneContextsBitbucketOtherProviderIsRefused(t *testing.T) {
	r, _, _ := bitbucketContextRun(t, contextRemote(t))
	r.providerKind = "gitlab"
	r.spec.ContextRepos = []string{contextRepoFixture}
	err := r.cloneContextRepos(context.Background())
	if err == nil || !strings.Contains(err.Error(), "gitlab") {
		t.Fatalf("a gitlab run's refusal is %v, want one naming the provider", err)
	}
}

// TestCloneContextsBitbucketGitHubRunKeepsItsOwnPath: a GitHub run is served
// by the service's mint whether or not a forwarder is up, never by the proxy.
func TestCloneContextsBitbucketGitHubRunKeepsItsOwnPath(t *testing.T) {
	r, _, paths := bitbucketContextRun(t, contextRemote(t))
	r.providerKind = gitprov.KindGitHub
	r.spec.ContextRepos = []string{contextRepoFixture}
	err := r.cloneContextRepos(context.Background())
	if err == nil || !strings.Contains(err.Error(), "credentials service") {
		t.Fatalf("a GitHub run's refusal is %v, want the mint path's (no credentials service)", err)
	}
	if len(paths()) != 0 {
		t.Errorf("a GitHub run's context clone reached the Bitbucket proxy: %v", paths())
	}
}

// TestCloneContextsBitbucketSecondCloneIsNoOp: a second bootstrap, on the same
// forwarder and on a new one, reopens the checkout: the origin is read as
// configured, not as the insteadOf rewrite of this execution reports it.
func TestCloneContextsBitbucketSecondCloneIsNoOp(t *testing.T) {
	pinned, remote := pinnedFixture(t)
	r, work, _ := bitbucketContextRun(t, remote)
	r.spec.ContextRepos = []string{contextRepoFixture + "@" + pinned}
	ctx := context.Background()
	for i, again := range []func(){func() {}, func() { attachForwarder(t, r, remote) }} {
		if err := r.cloneContextRepos(ctx); err != nil {
			t.Fatalf("clone %d: %v", i, err)
		}
		again()
	}
	if err := r.cloneContextRepos(ctx); err != nil {
		t.Fatalf("clone on a new forwarder: %v", err)
	}
	dir := ContextRepoDir(work, contextRepoFixture)
	if head := testutil.Git(t, dir, "rev-parse", "HEAD"); head != pinned {
		t.Errorf("HEAD is %s, want the pin %s", head, pinned)
	}
	if origin := testutil.Git(t, dir, "config", "--get", "remote.origin.url"); origin != "https://bitbucket.org/acme/lib.git" {
		t.Errorf("configured origin is %q", origin)
	}
}

// TestCloneContextsBitbucketCloneCarriesNoToken: the job-side environment of a
// Bitbucket context clone has an empty git token; the service attaches the real
// one upstream.
func TestCloneContextsBitbucketCloneCarriesNoToken(t *testing.T) {
	r, _, _ := bitbucketContextRun(t, contextRemote(t))
	r.spec.ContextRepos = []string{contextRepoFixture}
	plan, err := r.bitbucketContextPlan()
	if err != nil || len(plan) != 1 {
		t.Fatalf("plan %v, %v", plan, err)
	}
	if plan[0].token != "" || plan[0].vars["FUGARO_GIT_TOKEN"] != "" || plan[0].vars["FUGARO_GIT_USERNAME"] != "" {
		t.Errorf("the clone carries a credential: token %q, vars %v", plan[0].token, plan[0].vars)
	}
}
