package cli

//fugaro:labels githubapp

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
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

// What landing needs is named whether or not the ladder is on, with what the
// owner does; an answer nobody could read names no permission.
func TestDoctorNamesMissingPermissions(t *testing.T) {
	g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true, Optional: []string{"Actions: Read", "Administration: Read", "Checks: Read", "Commit statuses: Read"}})
	lc := &localcfg.Config{Name: "aurora", GCPProject: initProject,
		Repos: map[string]localcfg.Repo{"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: "12345"}}}
	t.Chdir(t.TempDir())
	lines := map[string]string{}
	for _, c := range doctorGitHubApps(t.Context(), lc) {
		if c.Severity == "info" {
			lines[c.ID] = c.Problem
			if len(c.Problem) > 140 || !strings.Contains(c.Fix, "accept it on the installation") {
				t.Errorf("%s: %q, fix %q", c.ID, c.Problem, c.Fix)
			}
		}
	}
	want := map[string]string{
		"github-app-optional:acme/app": "GitHub App 12345 on acme/app lacks Actions: Read, for test_selection only",
		"github-app-landing:acme/app":  "GitHub App 12345 on acme/app lacks Administration: Read, Checks: Read, Commit statuses: Read, for landing",
	}
	if !maps.Equal(lines, want) {
		t.Errorf("%q", lines)
	}
	long := "acme/" + strings.Repeat("r", 100)
	lc.Repos = map[string]localcfg.Repo{long: {Provider: gitprov.KindGitHub, GitHubAppID: "12345"}}
	for _, c := range doctorGitHubApps(t.Context(), lc) {
		if c.ID == "github-app-landing:"+long && (len(c.Problem) > 140 || !strings.Contains(c.Problem, " on acme/r")) {
			t.Errorf("%d characters: %s", len(c.Problem), c.Problem)
		}
	}
	g.status = http.StatusServiceUnavailable
	for _, c := range doctorGitHubApps(t.Context(), lc) {
		if c.OK || !c.unread || strings.Contains(c.Problem, "lacks") {
			t.Errorf("unread: %+v", c)
		}
	}
}

// An update names the same gaps once per owner in one short line, says an
// unread answer is unread, and never fails over either.
func TestUpdateNamesMissingLandingPermissions(t *testing.T) {
	gaps := []string{"Administration: Read", "Checks: Read", "Commit statuses: Read"}
	if l := landingPermissionsLine("1234567", strings.Repeat("o", 39), gaps); len(l) > 140 {
		t.Errorf("%d characters: %s", len(l), l)
	}
	for name, tc := range map[string]struct {
		in     *creds.PersonCheckInstallation
		status int
		door   string
		want   string
		asked  int
	}{
		"missing":      {in: &creds.PersonCheckInstallation{Installed: true, Optional: append([]string{"Actions: Read"}, gaps...)}, want: "GitHub App 12345 on acme: to land, add read of Administration, Checks, Commit statuses and accept it\n", asked: 1},
		"one missing":  {in: &creds.PersonCheckInstallation{Installed: true, Optional: gaps[1:2]}, want: "GitHub App 12345 on acme: to land, add read of Checks and accept it\n", asked: 1},
		"all granted":  {in: &creds.PersonCheckInstallation{Installed: true}, asked: 1},
		"unread":       {status: http.StatusServiceUnavailable, want: "landing not confirmed, run `", asked: 2},
		"another door": {in: &creds.PersonCheckInstallation{Installed: true, Optional: gaps}, door: "setup"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newAppCheckerRig(t, tc.in)
			g.status = cmp.Or(tc.status, http.StatusOK)
			clearAgentEnv(t)
			var out bytes.Buffer
			e := &initEngine{r: &initRun{o: &initOptions{door: cmp.Or(tc.door, updateDoor.name)}, w: &out},
				lc: &localcfg.Config{Name: "aurora", GCPProject: initProject, CredentialsService: &localcfg.CredentialsService{URL: "https://creds.example.com"},
					Repos: map[string]localcfg.Repo{
						"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: "12345"},
						"Acme/web": {Provider: gitprov.KindGitHub, GitHubAppID: "12345"},
						"acme/bb":  {Provider: gitprov.KindBitbucket},
					}}}
			e.nameLandingPermissions(t.Context())
			got := out.String()
			if len(g.asked) != tc.asked || (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) || strings.Count(got, "\n") > 1 || len(got) > 141 {
				t.Errorf("asked %d times, said %q", len(g.asked), got)
			}
			if tc.status != 0 && strings.Contains(got, "to land") {
				t.Errorf("an unread answer names a permission: %q", got)
			}
		})
	}
}

// The owner sees a gap and an unread answer on the update's screen, as a To do;
// the log alone has the whole reason of the second. Both run through the step that draws the tick.
func TestUpdateShowsMissingLandingPermissions(t *testing.T) {
	const gap = "GitHub App 12345 on acme: to land, add read of Checks and accept it"
	for name, tc := range map[string]struct {
		status  int
		onPaper string
		shown   string
	}{
		"missing": {status: http.StatusOK, onPaper: gap, shown: gap},
		"unread": {status: http.StatusServiceUnavailable, onPaper: "landing not confirmed, run `" + selfCommand() + " doctor --check-github-app`: the GitHub App's installation on acme/app was not checked: the credentials service is stopped",
			shown: "GitHub App 12345 on acme: landing not confirmed, run `" + selfCommand() + " doctor --check-github-app`"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newAppCheckerRig(t, &creds.PersonCheckInstallation{Installed: true, Optional: []string{"Checks: Read"}})
			g.status = tc.status
			clearAgentEnv(t)
			e, out, sink := owingEngine(t)
			e.lc = &localcfg.Config{Name: "aurora", GCPProject: initProject, CredentialsService: &localcfg.CredentialsService{URL: "https://creds.example.com"},
				Repos: map[string]localcfg.Repo{"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: "12345"}}}
			e.tailStep(landingPermissionsStep, func() { e.nameLandingPermissions(t.Context()) })
			e.endScreen(nil)
			if !strings.Contains(sink.String(), tc.onPaper) {
				t.Errorf("the log:\n%s", sink)
			}
			if !strings.Contains(out.String(), tc.shown) {
				t.Errorf("the screen:\n%s", out)
			}
			if len(e.tailResults) != 1 || e.tailResults[0].State != initflow.Done || e.tailResults[0].Warned {
				t.Errorf("tail results = %+v, want one unchanged step", e.tailResults)
			}
		})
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
