package credsvc

// I-bb of docs/cross-repo-context: a Bitbucket run reads a context repository
// at a pinned commit through the real loopback forwarder and the real service
// route, and a push to it is refused. It lives here and not in internal/cli
// because the service's fakes are this package's test helpers; the runner's own
// clone is B3's test.

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// remoteTransport sends every call for bitbucket.org to the git remote, with the
// repository's path mapped onto the remote's own, and counts what it forwards.
type remoteTransport struct {
	base *url.URL
	mu   sync.Mutex
	n    int
}

func (r *remoteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.n++
	r.mu.Unlock()
	c := req.Clone(req.Context())
	_, rest, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), ".git/")
	c.URL.Scheme, c.URL.Host, c.Host = r.base.Scheme, r.base.Host, r.base.Host
	c.URL.Path = r.base.Path + "/" + rest
	return http.DefaultTransport.RoundTrip(c)
}

func (r *remoteTransport) forwarded() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.n
}

// gitIn runs git with its wire trace, headers unredacted, appended to trace: a
// credential in anything the service sends a job shows up there.
func gitIn(t *testing.T, trace, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TRACE_CURL="+trace, "GIT_TRACE_REDACT=0")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestBitbucketContextEndToEnd(t *testing.T) {
	testutil.IsolateGit(t)
	var bundleToken string
	remote := testutil.NewHTTPRemote(t, map[string]string{"lib.go": "package lib\n"},
		func(_, pass string) bool { return bundleToken != "" && pass == bundleToken })
	tmp := t.TempDir()
	seed := filepath.Join(tmp, "seed")
	testutil.Git(t, tmp, "clone", "--quiet", remote.Bare, seed)
	pinned := testutil.Git(t, seed, "rev-parse", "HEAD")
	testutil.WriteFiles(t, seed, map[string]string{"lib.go": "package lib // moved\n"})
	testutil.Git(t, seed, "commit", "-qam", "move")
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD")

	base, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	rt := &remoteTransport{base: base}
	s, _, token := proxySharedSvc(t, func(_ *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: rt}
	})
	bundleToken = token
	ctxClaims(t, nil, proxySiblingRepo)

	slug := bitbucketSlug(t, testBitbucketRepo)
	runTok := s.sharedRunToken(append(proxyClaims(s.proxyBranch()),
		func(c map[string]any) { c["frp"] = s.repo },
		func(c map[string]any) { c["fs"] = slug },
		func(c map[string]any) { c["sub"] = "r~" + slug + "~" + s.run },
		func(c map[string]any) { c["user_id"] = "r~" + slug + "~" + s.run },
	)...)
	fwd, err := gateway.StartGitForward(context.Background(), gateway.GitForwardOptions{
		Service: s.http.URL,
		Identity: gateway.Service{
			IDToken:    func(context.Context) (string, error) { return s.sharedJobToken(), nil },
			RunIDToken: func() string { return runTok },
			Job:        s.job,
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fwd.Close(context.Background()) })
	remoteURL := fwd.URL() + proxySiblingRepo + ".git"

	// The read: a clone at the pinned commit, not the moved tip.
	dir := filepath.Join(tmp, "ctx")
	trace := filepath.Join(tmp, "trace")
	ctx := context.Background()
	env := gitops.WithVars(gitops.IdentityEnv(), map[string]string{"GIT_TRACE_CURL": trace, "GIT_TRACE_REDACT": "0"})
	repo, err := gitops.CloneBlobless(ctx, dir, remoteURL, "", env)
	if err != nil {
		t.Fatalf("clone through the proxy: %v", err)
	}
	if err := repo.CheckoutRef(ctx, pinned); err != nil {
		t.Fatalf("checkout of the pinned commit: %v", err)
	}
	if err := repo.DisablePush(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "lib.go")); string(got) != "package lib\n" {
		t.Errorf("the checkout reads %q, want the pinned commit's file", got)
	}
	reads := s.auditLines(t)
	if len(reads) == 0 || len(reads) != rt.forwarded() {
		t.Fatalf("%d audit lines for %d forwarded reads, want one each", len(reads), rt.forwarded())
	}
	want := bitbucketSlug(t, proxySiblingRepo)
	for _, l := range reads {
		if l["repository"] != want || l["status"] != StatusOK {
			t.Errorf("a read's audit line = %v, want the context repository %q and ok", l, want)
		}
	}

	// The push: refused by the service, nothing reaches the remote, one line.
	before := rt.forwarded()
	testutil.WriteFiles(t, dir, map[string]string{"x.go": "package lib\n"})
	testutil.Git(t, dir, "add", "x.go")
	testutil.Git(t, dir, "commit", "-qm", "x")
	out, err := gitIn(t, trace, dir, "push", remoteURL, "HEAD:refs/heads/x")
	if err == nil {
		t.Fatalf("a push to a context repository succeeded:\n%s", out)
	}
	if !strings.Contains(out, "400") {
		t.Errorf("the push was not refused as a bad request by the service:\n%s", out)
	}
	if rt.forwarded() != before {
		t.Errorf("the push reached the remote")
	}
	if _, err := gitIn(t, trace, remote.Bare, "rev-parse", "--verify", "refs/heads/x"); err == nil {
		t.Errorf("the remote holds the pushed branch")
	}
	lines := s.auditLines(t)
	if len(lines) != len(reads)+1 {
		t.Fatalf("the push wrote %d audit lines, want exactly 1", len(lines)-len(reads))
	}
	refused := lines[len(lines)-1]
	if refused["repository"] != want || refused["status"] != ErrorRequestRefused {
		t.Errorf("the refusal's audit line = %v, want the context repository and %s", refused, ErrorRequestRefused)
	}

	// A name outside the claim is refused under the run's own repository.
	other := fwd.URL() + testWorkspace + "/repo-z.git"
	if out, err := gitIn(t, trace, tmp, "ls-remote", other); err == nil {
		t.Errorf("a name outside the claim was served:\n%s", out)
	}
	all := s.auditLines(t)
	if len(all) != len(lines)+1 {
		t.Fatalf("the outside name wrote %d lines, want 1", len(all)-len(lines))
	}
	// Not a context read, so it is recorded under the run's own repository.
	if outside := all[len(all)-1]; outside["repository"] != slug || outside["status"] != ErrorRequestRefused {
		t.Errorf("the outside name's audit line = %v, want the run's own repository %q and %s", outside, slug, ErrorRequestRefused)
	}

	// No token anywhere a job can see.
	cfg, _ := os.ReadFile(filepath.Join(dir, ".git", "config"))
	wire, _ := os.ReadFile(trace)
	if !strings.Contains(string(wire), "git-upload-pack") {
		t.Fatalf("the wire trace holds no git exchange: %s", wire)
	}
	s.noTokenAnywhere(t, token, string(cfg)+string(wire))
	for _, l := range s.auditLines(t) {
		for k, v := range l {
			if str, ok := v.(string); ok && strings.Contains(str, "refs/heads/x") {
				t.Errorf("audit field %s carries the ref: %q", k, str)
			}
		}
	}
}
