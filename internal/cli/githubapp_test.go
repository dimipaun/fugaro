package cli

//fugaro:labels githubapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

var (
	appKeyOnce sync.Once
	appKeyData []byte
)

// appKey is a GitHub App private key for the tests (generating one is slow).
func appKey(t *testing.T) []byte {
	t.Helper()
	appKeyOnce.Do(func() { appKeyData = []byte(appKeyPEM(t)) })
	return appKeyData
}

// githubRig is a GitHub that answers the App's installation lookup, and the
// secret read behind it.
type githubRig struct {
	status int
	perms  map[string]string
	auth   []string // the Authorization headers GitHub saw
	keyErr error    // what reading the key answers
	key    []byte
	reads  int
	srv    *httptest.Server
}

var fullPerms = map[string]string{"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read"}

func newGitHubRig(t *testing.T) *githubRig {
	t.Helper()
	g := &githubRig{status: 200, perms: fullPerms, key: appKey(t)}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.auth = append(g.auth, r.Header.Get("Authorization"))
		if r.URL.Path != "/repos/acme/app/installation" {
			t.Errorf("unexpected GitHub request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(g.status)
		if g.status == 200 {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 9, "permissions": g.perms})
		} else {
			_, _ = w.Write([]byte(`{"message":"nope"}`))
		}
	}))
	t.Cleanup(g.srv.Close)
	oldAPI, oldRead := githubAPIURL, readSecretValue
	githubAPIURL = g.srv.URL
	readSecretValue = func(_ context.Context, _ *localcfg.Config, secretID string) ([]byte, error) {
		g.reads++
		if secretID != "app-key-secret" {
			t.Errorf("read secret %q", secretID)
		}
		return append([]byte(nil), g.key...), g.keyErr
	}
	t.Cleanup(func() { githubAPIURL, readSecretValue = oldAPI, oldRead })
	return g
}

func (g *githubRig) check(t *testing.T) appCheck {
	t.Helper()
	return g.checkWith(t, appKeySource{Read: true, SecretID: "app-key-secret", Notice: io.Discard})
}

func (g *githubRig) checkWith(t *testing.T, src appKeySource) appCheck {
	t.Helper()
	return checkGitHubApp(t.Context(), &localcfg.Config{Name: "aurora", GCPProject: initProject}, "acme/app", "12345", src)
}

// leaks is whether any of text holds the key, a JWT, or what GitHub was sent.
func (g *githubRig) leaks(t *testing.T, text string) bool {
	t.Helper()
	key := string(appKey(t))
	body := strings.Join(strings.Split(strings.TrimSpace(key), "\n")[1:len(strings.Split(strings.TrimSpace(key), "\n"))-1], "")
	for _, secret := range []string{key, body, base64.StdEncoding.EncodeToString(appKey(t)), "BEGIN RSA PRIVATE KEY", "eyJhbGciOi"} {
		if secret != "" && strings.Contains(text, secret) {
			return true
		}
	}
	for _, a := range g.auth {
		if tok := strings.TrimPrefix(a, "Bearer "); tok != "" && strings.Contains(text, tok) {
			return true
		}
	}
	return false
}

func TestGitHubAppPreCheck(t *testing.T) {
	t.Run("fine", func(t *testing.T) {
		g := newGitHubRig(t)
		c := g.check(t)
		if c.Verdict != appFine || len(c.Warnings) != 0 || g.reads != 1 || len(g.auth) != 1 || !strings.HasPrefix(g.auth[0], "Bearer ") {
			t.Fatalf("%+v reads %d auth %v", c, g.reads, g.auth)
		}
	})
	t.Run("not installed", func(t *testing.T) {
		g := newGitHubRig(t)
		g.status = 404
		c := g.check(t)
		if c.Verdict != appFailed || c.Problem != "the GitHub App 12345 is not installed on acme/app" ||
			c.Fix != "install it on this repository only (Settings, GitHub Apps, Install App)" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("each missing permission, with its fix", func(t *testing.T) {
		g := newGitHubRig(t)
		g.perms = map[string]string{"contents": "read", "metadata": "read"}
		c := g.check(t)
		if c.Verdict != appFailed {
			t.Fatalf("%+v", c)
		}
		for _, want := range []string{"Contents: Write", "Issues: Write", "Pull requests: Write"} {
			if !strings.Contains(c.Problem, want) {
				t.Errorf("the problem lacks %q: %s", want, c.Problem)
			}
		}
		for _, want := range []string{"add Issues: Write, then accept the new permission on the installation", "add Pull requests: Write", "change Contents to Read and write"} {
			if !strings.Contains(c.Fix, want) {
				t.Errorf("the fix lacks %q: %s", want, c.Fix)
			}
		}
		if strings.Contains(c.Problem, "Metadata") {
			t.Errorf("a granted permission is named: %s", c.Problem)
		}
	})
	t.Run("workflows write is a warning, never silence", func(t *testing.T) {
		g := newGitHubRig(t)
		g.perms = map[string]string{"contents": "write", "pull_requests": "write", "issues": "write", "metadata": "read", "workflows": "write", "administration": "read"}
		c := g.check(t)
		if c.Verdict != appFine || len(c.Warnings) != 2 || !strings.Contains(c.Warnings[0], "Workflows: Write") || !strings.Contains(c.Warnings[0], "must never have it") ||
			!strings.Contains(c.Warnings[1], "Administration: Read") {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("GitHub unreachable is not a verdict", func(t *testing.T) {
		g := newGitHubRig(t)
		g.srv.Close()
		c := g.check(t)
		if c.Verdict != appUnknown || !strings.Contains(c.Problem, "does not say the App is fine") {
			t.Fatalf("%+v", c)
		}
		g = newGitHubRig(t)
		g.status = 500
		if c = g.check(t); c.Verdict != appUnknown {
			t.Fatalf("a 500: %+v", c)
		}
	})
	t.Run("rejected credentials", func(t *testing.T) {
		g := newGitHubRig(t)
		g.status = 401
		c := g.check(t)
		if c.Verdict != appFailed || !strings.Contains(c.Problem, "App 12345") || !strings.Contains(c.Fix, "secrets set github-app-key --repo acme/app") {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("the key cannot be read", func(t *testing.T) {
		for name, tc := range map[string]struct {
			err  error
			want string
		}{
			"no version": {gcp.ErrNoVersion, "not stored yet"},
			"no access":  {gcp.ErrNoAccess, "you may not read secret values"},
			"other":      {errors.New("connection reset"), "could not be read"},
		} {
			g := newGitHubRig(t)
			g.keyErr = tc.err
			c := g.check(t)
			if c.Verdict != appUnknown || !strings.Contains(c.Problem, tc.want) || len(g.auth) != 0 {
				t.Errorf("%s: %+v, GitHub asked %d times", name, c, len(g.auth))
			}
		}
	})
	t.Run("a stored value that is not a key is never echoed", func(t *testing.T) {
		g := newGitHubRig(t)
		g.key = []byte("hunter2-not-a-key")
		c := g.check(t)
		if c.Verdict != appFailed || strings.Contains(c.Problem+c.Fix, "hunter2") || len(g.auth) != 0 {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("no secret reaches any output", func(t *testing.T) {
		for _, status := range []int{200, 404, 401, 500} {
			g := newGitHubRig(t)
			g.status = status
			if status == 200 {
				g.perms = map[string]string{"workflows": "write"}
			}
			c := g.check(t)
			all := c.Problem + "\n" + c.Fix + "\n" + strings.Join(c.Warnings, "\n")
			if g.leaks(t, all) {
				t.Errorf("status %d: the result holds the key or a JWT:\n%s", status, all)
			}
		}
	})
}

// The key is never read from Secret Manager without --check-github-app: the
// check is then "not made" and says how to make it, and nothing is read or
// sent. The key typed in this run is used from memory, with no read either.
func TestGitHubAppKeyIsReadOnlyBehindTheFlag(t *testing.T) {
	g := newGitHubRig(t)
	c := g.checkWith(t, appKeySource{SecretID: "app-key-secret"})
	if c.Verdict != appUnknown || g.reads != 0 || len(g.auth) != 0 ||
		!strings.Contains(c.Problem, "rerun with --check-github-app (reads the key with your own credentials) or run") || !strings.Contains(c.Problem, "doctor --check-github-app in your own terminal") {
		t.Fatalf("%+v reads %d GitHub asked %d", c, g.reads, len(g.auth))
	}
	// From this run's memory: checked, nothing read, the caller's copy kept.
	mem := append([]byte(nil), appKey(t)...)
	c = g.checkWith(t, appKeySource{Mem: mem, SecretID: "app-key-secret"})
	if c.Verdict != appFine || g.reads != 0 || len(g.auth) != 1 || string(mem) != string(appKey(t)) {
		t.Fatalf("%+v reads %d asked %d", c, g.reads, len(g.auth))
	}
	// The notice comes before the read, and only with the flag.
	var notice strings.Builder
	g.checkWith(t, appKeySource{Read: true, SecretID: "app-key-secret", Notice: &notice})
	for _, want := range []string{"reads the App's private key with your own credentials", "only the PEM byte copy is cleared", "garbage collection", "GODEBUG=http2debug"} {
		if !strings.Contains(notice.String(), want) {
			t.Errorf("the notice lacks %q: %s", want, notice.String())
		}
	}
	if strings.Contains(notice.String(), "\n\n") || strings.Count(strings.TrimSpace(notice.String()), "\n") != 0 || g.reads != 1 {
		t.Fatalf("notice %q reads %d", notice.String(), g.reads)
	}
}

// --check-github-app is refused under a coding agent's marker, by init and by
// doctor, before anything is read or sent.
func TestCheckGitHubAppRefusedInAgentSession(t *testing.T) {
	for _, marker := range agentMarkers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t) // every one of the six is an agent's session with no terminal
			g := newGitHubRig(t)
			t.Setenv(marker, "1")
			for _, args := range [][]string{{"setup", "--check-github-app", "--plan-only"}, {"setup", "--repo", "--check-github-app", "--plan-only"}, {"doctor", "--check-github-app", "--json"}} {
				_, _, err := execute(t, args...)
				if err == nil || !strings.Contains(err.Error(), "refused in a coding agent's session") || ExitCode(err) != ExitUserError {
					t.Errorf("%v: %v", args, err)
				}
			}
			if g.reads != 0 || len(g.auth) != 0 {
				t.Errorf("the key was read (%d) or GitHub asked (%d)", g.reads, len(g.auth))
			}
		})
	}
}

// A repository name that is not owner/name never reaches the key or GitHub.
func TestGitHubAppCheckRefusesOddRepoNames(t *testing.T) {
	g := newGitHubRig(t)
	for _, repo := range []string{"acme/..", "../app", "a%2Fb/x", "acme/app/x"} {
		c := checkGitHubApp(t.Context(), &localcfg.Config{Name: "aurora", GCPProject: initProject}, repo, "12345", appKeySource{Read: true, SecretID: "app-key-secret"})
		if c.Verdict != appUnknown {
			t.Errorf("%s: %+v", repo, c)
		}
	}
	if g.reads != 0 || len(g.auth) != 0 {
		t.Errorf("reads %d, GitHub asked %d", g.reads, len(g.auth))
	}
}

// Small item 5, second half: both of the check's "store the App's .pem
// again" fixes name the repository-scoped command, and a --repo copy wins
// over a project-wide one forever. When this repository may read the
// project-wide github-app-key, the fix therefore has to say so and name
// --project-wide as the alternative, or the person following it silently
// moves this repository off the project-wide key for good.
//
// D2 (plan Task 2.1 step 2) makes that the ordinary state: the App key is
// one of the reserved names swept into project scope, so it is covered by an
// empty local config as much as by a project_secrets entry. Both cases below
// therefore warn; the second is the one every installation is in on the day
// this ships.
func TestCheckGitHubAppFixWarnsOnProjectCoveredName(t *testing.T) {
	covered := func(t *testing.T) *localcfg.Config {
		t.Helper()
		return &localcfg.Config{Name: "aurora", GCPProject: initProject,
			ProjectSecrets: map[string]config.ProjectSecret{"github-app-key": {AllowDataTo: []string{"acme/app"}}}}
	}
	for name, tc := range map[string]struct {
		lc   func(*testing.T) *localcfg.Config
		warn bool
	}{
		"covered by an entry of project_secrets": {covered, true},
		"covered by the sweep, with no entry at all": {
			func(t *testing.T) *localcfg.Config { return &localcfg.Config{Name: "aurora", GCPProject: initProject} }, true},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubRig(t)
			g.key = []byte("not a PEM private key") // the parse-error Fix
			c := checkGitHubApp(t.Context(), tc.lc(t), "acme/app", "12345", appKeySource{Read: true, SecretID: "app-key-secret"})
			if c.Verdict != appFailed || !strings.Contains(c.Fix, "secrets set github-app-key --repo acme/app") {
				t.Fatalf("%+v", c)
			}
			if got := strings.Contains(c.Fix, "--project-wide"); got != tc.warn {
				t.Errorf("the fix warns of the project-wide copy: %v, want %v: %s", got, tc.warn, c.Fix)
			}
		})
	}
}
