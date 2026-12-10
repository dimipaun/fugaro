package cli

//fugaro:labels gitcred

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/buildtoken"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpfixture"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// gitCredentialEnv clears every variable git-credential reads, so the
// developer's environment can't leak into a test.
func gitCredentialEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"GIT_TOKEN", "GIT_USER", "GITHUB_APP_KEY", "GITHUB_APP_ID", "FUGARO_GITHUB_API_URL",
		envCredentialsServiceURL} {
		t.Setenv(k, "")
	}
}

// readCredential asks real git for the credential of host in file.
func readCredential(t *testing.T, file, host string) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	get := exec.Command(git, "credential-store", "--file="+file, "get")
	get.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
	out, err := get.Output()
	if err != nil {
		t.Fatalf("git credential-store get: %v", err)
	}
	return string(out)
}

func TestGitCredentialBitbucket(t *testing.T) {
	testutil.IsolateGit(t)
	gitCredentialEnv(t)
	const token = "t/o@k:e%n+ 'x\"y"
	t.Setenv("GIT_TOKEN", token)
	t.Setenv("GIT_USER", "x-token-auth")
	out := filepath.Join(t.TempDir(), "git-credentials")
	stdout, stderr, err := execute(t, "image", "git-credential", "--provider", "bitbucket", "--repo-url", "https://bitbucket.org/acme/app.git", "--out", out)
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("git-credential printed %q / %q", stdout, stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://x-token-auth:t%2Fo%40k%3Ae%25n%2B%20%27x%22y@bitbucket.org\n"; string(data) != want {
		t.Errorf("line = %q, want %q", data, want)
	}
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", fi.Mode(), err)
	}
	if got := readCredential(t, out, "bitbucket.org"); !strings.Contains(got, "username=x-token-auth\n") || !strings.Contains(got, "password="+token+"\n") {
		t.Errorf("git read back %q", got)
	}
	// A file that is already there, with a looser mode, is replaced and
	// tightened.
	if err := os.Chmod(out, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "image", "git-credential", "--provider", "bitbucket", "--repo-url", "https://bitbucket.org/acme/app.git", "--out", out); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode after a rewrite = %v", fi.Mode())
	}

	t.Setenv("GIT_TOKEN", "tok\nen")
	if _, _, err := execute(t, "image", "git-credential", "--provider", "bitbucket", "--repo-url", "https://bitbucket.org/acme/app.git", "--out", out); ExitCode(err) != ExitUserError || strings.Contains(err.Error(), "tok") {
		t.Errorf("a token with a newline: exit %d, %v", ExitCode(err), err)
	}
	t.Setenv("GIT_TOKEN", "")
	if _, _, err := execute(t, "image", "git-credential", "--provider", "bitbucket", "--repo-url", "https://bitbucket.org/acme/app.git", "--out", out); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "GIT_TOKEN") {
		t.Errorf("no token: exit %d, %v", ExitCode(err), err)
	}
}

// TestGitCredentialRefusesAnOutThatKeptNothing: the step reads back what it
// wrote, so a step that wrote none fails where the step that owed the
// credential is named. Without it the build runs on and clones with an empty
// file, answering `could not read Username for 'https://github.com'` — a
// sentence naming neither the credential nor the build that failed to write it
// (check 390).
func TestGitCredentialRefusesAnOutThatKeptNothing(t *testing.T) {
	testutil.IsolateGit(t)
	line := "https://x-token-auth:tok3n@bitbucket.org\n"
	empty := filepath.Join(t.TempDir(), "git-credentials")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := credentialLanded(empty, line)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("a credential the out kept nothing of: exit %d, %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "holds no credential after writing it") || strings.Contains(err.Error(), "tok3n") {
		t.Errorf("the refusal does not name what happened, or prints the token: %v", err)
	}
	// The control: the line the step wrote is what a build reads.
	wrote := filepath.Join(t.TempDir(), "git-credentials")
	if err := os.WriteFile(wrote, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := credentialLanded(wrote, line); err != nil {
		t.Errorf("the credential the step wrote was refused: %v", err)
	}
}

func appKeyPEM(t *testing.T) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
}

// TestGitCredentialGitHubMints: for GitHub the step mints an installation
// token that can only read the one repository; the fixture fails the test
// on any other permissions or repositories.
func TestGitCredentialGitHubMints(t *testing.T) {
	testutil.IsolateGit(t)
	gitCredentialEnv(t)
	srv := httpfixture.Serve(t, filepath.Join("testdata", "github_build_token.json"))
	t.Setenv("GITHUB_APP_KEY", appKeyPEM(t))
	t.Setenv("GITHUB_APP_ID", "12345")
	defer func(u string) { gitCredGitHubAPI = u }(gitCredGitHubAPI)
	gitCredGitHubAPI = srv.URL
	out := filepath.Join(t.TempDir(), "git-credentials")
	stdout, stderr, err := execute(t, "image", "git-credential", "--provider", "github", "--repo-url", "https://github.com/acme/webapp.git", "--out", out)
	if err != nil {
		t.Fatal(err)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("git-credential printed %q / %q", stdout, stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://x-access-token:ghs_fixture%2Fbuild%2Btoken@github.com\n"; string(data) != want {
		t.Errorf("line = %q, want %q", data, want)
	}
	if got := readCredential(t, out, "github.com"); !strings.Contains(got, "password=ghs_fixture/build+token\n") {
		t.Errorf("git read back %q", got)
	}

	t.Setenv("GITHUB_APP_ID", "")
	if _, _, err := execute(t, "image", "git-credential", "--provider", "github", "--repo-url", "https://github.com/acme/webapp.git", "--out", out); ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "GITHUB_APP_ID") {
		t.Errorf("no App ID: exit %d, %v", ExitCode(err), err)
	}
}

// TestGitCredentialRefusesForeignHost: the credential is only ever for the
// provider's own host, over https, at a URL that carries none already.
func TestGitCredentialRefusesForeignHost(t *testing.T) {
	gitCredentialEnv(t)
	t.Setenv("GIT_TOKEN", "tok")
	t.Setenv("GIT_USER", "x-token-auth")
	t.Setenv("GITHUB_APP_KEY", "not a key")
	t.Setenv("GITHUB_APP_ID", "12345")
	dir := t.TempDir()
	for _, c := range []struct{ provider, url string }{
		{"bitbucket", "https://evil.example/acme/app.git"},
		{"bitbucket", "https://bitbucket.org.evil.example/acme/app.git"},
		{"bitbucket", "https://bitbucket.org:8443/acme/app.git"},
		{"bitbucket", "http://bitbucket.org/acme/app.git"},
		{"bitbucket", "https://user:pw@bitbucket.org/acme/app.git"},
		{"bitbucket", "https://github.com/acme/app.git"},
		{"github", "https://bitbucket.org/acme/app.git"},
		{"github", "https://github.com/acme"},
		{"gitlab", "https://gitlab.com/acme/app.git"},
	} {
		out := filepath.Join(dir, "git-credentials")
		_, _, err := execute(t, "image", "git-credential", "--provider", c.provider, "--repo-url", c.url, "--out", out)
		if ExitCode(err) != ExitUserError {
			t.Errorf("%s %s: exit %d, %v", c.provider, c.url, ExitCode(err), err)
		}
		if err != nil && strings.Contains(err.Error(), "pw") {
			t.Errorf("the error shows the URL's password: %v", err)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("%s %s: a credential file was written", c.provider, c.url)
		}
	}
}

// TestGitCredentialIgnoresAPIOverride: the step holds the App's private
// key, so its JWT only ever goes to GitHub's own API, whatever the step's
// environment says.
func TestGitCredentialIgnoresAPIOverride(t *testing.T) {
	gitCredentialEnv(t)
	if gitCredGitHubAPI != "https://api.github.com" {
		t.Fatalf("the credential step's GitHub API is %s", gitCredGitHubAPI)
	}
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true; http.Error(w, "no", http.StatusTeapot) }))
	defer srv.Close()
	t.Setenv("FUGARO_GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_APP_KEY", appKeyPEM(t))
	t.Setenv("GITHUB_APP_ID", "12345")
	// A GitHub API that refuses every connection stands in for the real
	// one, so the test never reaches the network.
	defer func(u string) { gitCredGitHubAPI = u }(gitCredGitHubAPI)
	gitCredGitHubAPI = "http://127.0.0.1:1"
	out := filepath.Join(t.TempDir(), "git-credentials")
	if _, _, err := execute(t, "image", "git-credential", "--provider", "github", "--repo-url", "https://github.com/acme/webapp.git", "--out", out); err == nil {
		t.Fatal("minted without reaching GitHub")
	}
	if hit {
		t.Error("the App JWT went to FUGARO_GITHUB_API_URL")
	}
}

// buildTokenRoute is a stand-in for the installation's credentials service on
// the entry route (`/v1/build/token`): it serves one answer the test names,
// records what each call asked for and what identity token it presented, and
// refuses every other method and path — so a step that asked the wrong route,
// asked with no token or asked twice is caught rather than assumed. It is the
// shape of the route and not a model of the service: what the service decides
// (which repositories the entry's own image map puts on a build) is
// internal/credsvc's own, and this stands in for its answer alone.
type buildTokenRoute struct {
	mu       sync.Mutex
	requests []buildtoken.Request
	bearers  []string
	answer   buildtoken.Response
}

func (s *buildTokenRoute) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != credsvc.BuildTokenPath {
			http.Error(w, "not a route of this service", http.StatusNotFound)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable", http.StatusBadRequest)
			return
		}
		var req buildtoken.Request
		if err := json.Unmarshal(raw, &req); err != nil {
			http.Error(w, "not this contract's body", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.requests = append(s.requests, req)
		s.bearers = append(s.bearers, r.Header.Get("Authorization"))
		answer := s.answer
		s.mu.Unlock()
		out, err := json.Marshal(answer)
		if err != nil {
			http.Error(w, "unbuildable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (s *buildTokenRoute) asked() []buildtoken.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

func (s *buildTokenRoute) presented() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.bearers)
}

// TestCatalogGitCredentialFromService is the catalog build's credential step
// end to end: with FUGARO_CREDENTIALS_SERVICE_URL set the step no longer reads
// a secret of the entry's at all — the catalog build names none (IS8, D3330) —
// and asks the installation's service for the one credential it clones the
// entry's repositories with, presenting the build's own identity token minted
// at the metadata server. It is the entry route a catalog build asks, not the
// repository route a repository's build asks, and the request is the entry,
// the build's own id, the provider, the repositories the bake composed stages
// for and how long the step needs them.
//
// A Bitbucket build is answered a proxy grant and no token (R6), and this step
// writes only a token: it refuses and writes nothing, so the build fails at its
// credential step rather than cloning with a placeholder. The refusal is proven
// here with the same route and the same identity a GitHub case passes with, so
// what is refused is the answer's shape and not the wiring.
//
// Mutation (verified, run and restored): make writeBuildToken accept a grant
// (write the grant's URL as a credential) and the Bitbucket case writes a file
// and fails; drop the entry mode's canonicalization of --repos and the request
// names Acme/App rather than acme/app, which the service refuses by name.
func TestCatalogGitCredentialFromService(t *testing.T) {
	const (
		token = "entry-token-not-a-real-credential"
		ttl   = 3600
	)
	t.Run("github", func(t *testing.T) {
		testutil.IsolateGit(t)
		gitCredentialEnv(t)
		meta := buildCallMetadata(t)
		t.Setenv(gitCredAppIDEnv, "12345")
		route := &buildTokenRoute{answer: buildtoken.Response{Token: &buildtoken.Token{
			Value: token, User: github.GitUsername, Host: "github.com",
			ExpiresAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		}}}
		srv := route.start(t)
		t.Setenv(envCredentialsServiceURL, srv.URL)
		out := filepath.Join(t.TempDir(), "git-credentials")
		stdout, stderr, err := execute(t, "image", "git-credential",
			"--entry", "agent", "--build-id", "b-1", "--provider", gitprov.KindGitHub,
			// Two spellings of one repository, so what the request carries is
			// the canonical name once (the key space the service reads the
			// entry's own from).
			"--repos", "Acme/App,acme/app", "--ttl-seconds", strconv.Itoa(ttl), "--out", out)
		if err != nil {
			t.Fatalf("the catalog build's credential step failed: %v", err)
		}
		asked := route.asked()
		if len(asked) != 1 {
			t.Fatalf("the step asked the service %d times, want the one request it is", len(asked))
		}
		req := asked[0]
		if req.Entry != "agent" || req.BuildID != "b-1" || req.Provider != gitprov.KindGitHub || req.TTLSeconds != ttl {
			t.Errorf("the step asked for %+v, want the entry being built, this build's own id, its provider and the lifetime it needs", req)
		}
		if len(req.Repositories) != 1 || req.Repositories[0] != "acme/app" {
			t.Errorf("the step named the repositories %v, want acme/app once: the entry route reads them against the entry's own map", req.Repositories)
		}
		if presented := route.presented(); len(presented) != 1 || !strings.HasPrefix(presented[0], "Bearer ") {
			t.Errorf("the step presented %v, want the build's own identity token as the bearer", presented)
		}
		if meta.count() != 1 {
			t.Errorf("the metadata server was read %d times for one call, want the one mint a call makes", meta.count())
		}
		got := readCredential(t, out, "github.com")
		if !strings.Contains(got, "password="+token) {
			t.Errorf("the step wrote %q, want the credential the service answered", got)
		}
		if strings.Contains(stdout+stderr, token) {
			t.Errorf("the step printed what it wrote: %q / %q", stdout, stderr)
		}
	})
	t.Run("bitbucket", func(t *testing.T) {
		grant := func(srv string, mutate func(*buildtoken.ProxyGrant)) buildtoken.Response {
			g := &buildtoken.ProxyGrant{
				URL: srv + credsvc.BitbucketProxyPrefix, Repositories: []string{"acme/app"},
				ExpiresAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
			}
			if mutate != nil {
				mutate(g)
			}
			return buildtoken.Response{Proxy: g}
		}
		run := func(t *testing.T, mutate func(*buildtoken.ProxyGrant)) (string, error) {
			t.Helper()
			testutil.IsolateGit(t)
			gitCredentialEnv(t)
			buildCallMetadata(t)
			route := &buildTokenRoute{}
			srv := route.start(t)
			route.answer = grant(srv.URL, mutate)
			t.Setenv(envCredentialsServiceURL, srv.URL)
			// The mounted token is a decoy: a step that fell back to its
			// environment instead of the grant would pass on it.
			t.Setenv(gitCredTokenEnv, "mounted-token-not-a-real-credential")
			t.Setenv(gitCredUserEnv, "x-token-auth")
			out := filepath.Join(t.TempDir(), "git-credentials")
			_, _, err := execute(t, "image", "git-credential",
				"--entry", "agent", "--build-id", "b-1", "--provider", gitprov.KindBitbucket,
				"--repos", "acme/app", "--ttl-seconds", strconv.Itoa(ttl), "--out", out)
			if err != nil {
				if _, serr := os.Stat(out); !os.IsNotExist(serr) {
					t.Errorf("a refused build wrote a credential file")
				}
				return "", err
			}
			got, rerr := os.ReadFile(out)
			if rerr != nil {
				t.Fatal(rerr)
			}
			return string(got), nil
		}
		t.Run("the grant is written as the one rewrite, with no token", func(t *testing.T) {
			got, err := run(t, nil)
			if err != nil {
				t.Fatalf("the step refused its own installation's grant: %v", err)
			}
			if !strings.HasPrefix(got, "[url \"http://127.0.0.1:") || !strings.HasSuffix(got, credsvc.BitbucketProxyPrefix+"\"]\n\tinsteadOf = https://bitbucket.org/\n") || strings.Count(got, "\n") != 2 {
				t.Errorf("the step wrote %q, want the one insteadOf section for the proxy and nothing else", got)
			}
			if strings.Contains(got, "mounted-token") {
				t.Errorf("the step wrote the mounted token: %q", got)
			}
		})
		// Mutation (verified, run and restored): compare the grant's URL by its
		// path alone and the other-host case writes a rewrite to a host that
		// would be offered the build's identity; drop the repository set check and
		// the wider case does too.
		for _, c := range []struct {
			name   string
			mutate func(*buildtoken.ProxyGrant)
			want   string
		}{
			{"another host", func(g *buildtoken.ProxyGrant) { g.URL = "https://evil.example" + credsvc.BitbucketProxyPrefix }, "not this installation's credentials service"},
			{"another path", func(g *buildtoken.ProxyGrant) { g.URL = strings.TrimSuffix(g.URL, "/") + "x/" }, "not this installation's credentials service"},
			{"a wider repository set", func(g *buildtoken.ProxyGrant) { g.Repositories = []string{"acme/app", "acme/other"} }, "held to exactly"},
			{"a narrower repository set", func(g *buildtoken.ProxyGrant) { g.Repositories = nil }, "held to exactly"},
			{"a grant that has ended", func(g *buildtoken.ProxyGrant) { g.ExpiresAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) }, "already ended"},
		} {
			t.Run("refuses "+c.name, func(t *testing.T) {
				_, err := run(t, c.mutate)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("err = %v, want it to say %q", err, c.want)
				}
			})
		}
	})
}
