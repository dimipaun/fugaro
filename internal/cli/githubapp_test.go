package cli

//fugaro:labels githubapp

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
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

// appCheckerRig is a credentials service that answers the check route with
// what it is told, and counts what it was asked.
type appCheckerRig struct {
	ans    creds.PersonCheckAnswer
	status int
	asked  []creds.PersonCheckRequest
}

func newAppCheckerRig(t *testing.T, in *creds.PersonCheckInstallation) *appCheckerRig {
	t.Helper()
	g := &appCheckerRig{status: http.StatusOK, ans: creds.PersonCheckAnswer{Installation: in}}
	standPersonCheck(t, func(w http.ResponseWriter, r *http.Request) {
		var req creds.PersonCheckRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		g.asked = append(g.asked, req)
		w.WriteHeader(g.status)
		if g.status == http.StatusOK {
			_ = json.NewEncoder(w).Encode(g.ans)
		} else {
			_, _ = w.Write([]byte(`{"message":"the credentials service is stopped"}`))
		}
	})
	return g
}

func (g *appCheckerRig) check(t *testing.T) appCheck {
	t.Helper()
	return checkGitHubApp(t.Context(), &localcfg.Config{Name: "aurora", GCPProject: initProject}, "acme/app", "12345")
}

func TestGitHubAppPreCheck(t *testing.T) {
	t.Run("fine", func(t *testing.T) {
		g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true})
		if c := g.check(t); c.Verdict != appFine || len(c.Warnings) != 0 || len(g.asked) != 1 {
			t.Fatalf("%+v asked %v", c, g.asked)
		}
	})
	t.Run("not installed", func(t *testing.T) {
		g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Problem: "the GitHub App 12345 is not installed on acme/app", Fix: "install it"})
		if c := g.check(t); c.Verdict != appFailed || c.Problem != "the GitHub App 12345 is not installed on acme/app" || c.Fix != "install it" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("missing permissions, with the fix", func(t *testing.T) {
		g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true, Missing: []string{"Contents: Write", "Issues: Write"}, Fix: "add them"})
		c := g.check(t)
		if c.Verdict != appFailed || !strings.Contains(c.Problem, "lacks Contents: Write, Issues: Write") || c.Fix != "add them" {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("forbidden and extra are warnings, never silence", func(t *testing.T) {
		g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true, Forbidden: []string{"Workflows: Write"}, Extra: []string{"Administration: Read"}})
		c := g.check(t)
		if c.Verdict != appFine || len(c.Warnings) != 2 || !strings.Contains(c.Warnings[0], "Workflows: Write") || !strings.Contains(c.Warnings[0], "must never have it") ||
			!strings.Contains(c.Warnings[1], "Administration: Read") {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("rejected credentials name the creds command", func(t *testing.T) {
		g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Problem: "GitHub rejected the App 12345's key"})
		c := g.check(t)
		if c.Verdict != appFailed || !strings.Contains(c.Fix, "creds set github-app-key") || strings.Contains(c.Fix, "secrets set") {
			t.Fatalf("%+v", c)
		}
	})
	t.Run("the service down is one line and no verdict", func(t *testing.T) {
		g := newAppCheckerRig(t, nil)
		g.status = http.StatusServiceUnavailable
		c := g.check(t)
		if c.Verdict != appUnknown || strings.Contains(c.Problem, "\n") || !strings.Contains(c.Problem, "the credentials service is stopped") || !strings.Contains(c.Problem, " doctor") {
			t.Fatalf("%+v", c)
		}
	})
}

// The ladder's permissions are named only where the ladder is on; Actions keeps
// its test_selection line either way.
func TestDoctorNamesLadderPermissionsOnlyWhenOn(t *testing.T) {
	newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true, Optional: []string{"Actions: Read", "Administration: Read", "Checks: Read", "Commit statuses: Read"}})
	for _, on := range []bool{false, true} {
		lc := &localcfg.Config{Name: "aurora", GCPProject: initProject, Escalation: &localcfg.Escalation{Enabled: &on},
			Repos: map[string]localcfg.Repo{"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: "12345"}}}
		t.Chdir(t.TempDir())
		lines := map[string]string{}
		for _, c := range doctorGitHubApps(t.Context(), lc) {
			if c.Severity == "info" {
				lines[c.ID] = c.Problem
			}
		}
		want := map[string]string{"github-app-optional:acme/app": "the GitHub App 12345 lacks Actions: Read on acme/app, which only test_selection needs"}
		if on {
			want["github-app-ladder:acme/app"] = "the GitHub App 12345 lacks Administration: Read, Checks: Read, Commit statuses: Read on acme/app, which the escalation ladder needs"
		}
		if !maps.Equal(lines, want) {
			t.Errorf("on=%v: %q", on, lines)
		}
	}
}

// A repository name that is not owner/name never reaches the service.
func TestGitHubAppCheckRefusesOddRepoNames(t *testing.T) {
	g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true})
	for _, repo := range []string{"acme/..", "../app", "a%2Fb/x", "acme/app/x"} {
		if c := checkGitHubApp(t.Context(), &localcfg.Config{Name: "aurora", GCPProject: initProject}, repo, "12345"); c.Verdict != appUnknown {
			t.Errorf("%s: %+v", repo, c)
		}
	}
	if len(g.asked) != 0 {
		t.Errorf("the service was asked %d times", len(g.asked))
	}
}

// --check-github-app is refused under a coding agent's marker, by init and by
// doctor, before anything is asked.
func TestCheckGitHubAppRefusedInAgentSession(t *testing.T) {
	for _, marker := range agentMarkers {
		t.Run(marker, func(t *testing.T) {
			noTerminal(t) // every one of the six is an agent's session with no terminal
			g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true})
			t.Setenv(marker, "1")
			for _, args := range [][]string{{"setup", "--check-github-app", "--plan-only"}, {"setup", "--repo", "--check-github-app", "--plan-only"}, {"doctor", "--check-github-app", "--json"}} {
				_, _, err := execute(t, args...)
				if err == nil || !strings.Contains(err.Error(), "refused in a coding agent's session") || ExitCode(err) != ExitUserError {
					t.Errorf("%v: %v", args, err)
				}
			}
			if len(g.asked) != 0 {
				t.Errorf("the service was asked %d times", len(g.asked))
			}
		})
	}
}
