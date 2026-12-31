package cli

//fugaro:labels budget,project

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

var holdAt = time.Date(2026, 12, 30, 14, 5, 0, 0, time.Local)

func holdFixture(t *testing.T) *budgetFixture {
	t.Helper()
	noAgentSession(t)
	old := budgetNow
	budgetNow = func() time.Time { return holdAt }
	t.Cleanup(func() { budgetNow = old })
	return newBudgetFixture(t, "")
}

func holdOK(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"project", "hold"}, args...)...)
	if err != nil {
		t.Fatalf("project hold %v: %v\n%s%s", args, err, out, errOut)
	}
	return out + errOut
}

func holdNodeAt(f *budgetFixture, path string) map[string]any {
	m, _ := f.db.Value(path).(map[string]any)
	return m
}

// nodeNumber is a node's number as text, whatever type the fake holds it in.
func nodeNumber(v any) string { return fmt.Sprint(v) }

func says(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("output does not say %q:\n%s", want, out)
		}
	}
}

func TestProjectHoldWritesTheNode(t *testing.T) {
	f := holdFixture(t)
	out := holdOK(t, "--reason", "Upgrading", "--for", "2h")
	n := holdNodeAt(f, budget.PathHoldGlobal)
	if n["on"] != true || n["by"] != "someone@example.com" || n["reason"] != "Upgrading" ||
		nodeNumber(n["at"]) != nodeNumber(holdAt.UnixMilli()) || nodeNumber(n["until"]) != nodeNumber(holdAt.Add(2*time.Hour).UnixMilli()) {
		t.Errorf("node = %v", n)
	}
	says(t, out, "project aurora", "new runs are on hold (by someone, until 16:05); runs in progress finish\n", "lift it: fugaro project hold --lift\n")

	out = holdOK(t)
	if n := holdNodeAt(f, budget.PathHoldGlobal); n["on"] != true || n["until"] != nil || n["reason"] != nil {
		t.Errorf("node after a second hold = %v", n)
	}
	says(t, out, "(by someone, until lifted)")

	says(t, holdOK(t, "--for", "24h"), "until Dec 31 14:05)")
}

func TestProjectHoldRepo(t *testing.T) {
	for name, args := range map[string][]string{"named": {"--repo", "acme/app"}, "bare": {"--repo"}} {
		t.Run(name, func(t *testing.T) {
			f := holdFixture(t)
			if name == "bare" {
				testutil.IsolateGit(t)
				dir := t.TempDir()
				testutil.Git(t, dir, "init", "-q")
				testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
				t.Chdir(dir)
			}
			out := holdOK(t, args...)
			if n := holdNodeAt(f, budget.PathHoldRepo(appSlug)); n["on"] != true {
				t.Errorf("repository node = %v", n)
			}
			if v := f.db.Value(budget.PathHoldGlobal); v != nil {
				t.Errorf("project node = %v", v)
			}
			says(t, out, "repository acme/app", "lift it: fugaro project hold --lift --repo acme/app\n")
		})
	}
}

func TestProjectHoldLift(t *testing.T) {
	f := holdFixture(t)
	holdOK(t)
	says(t, holdOK(t, "--lift"), "new runs can start (hold lifted by someone)")
	n := holdNodeAt(f, budget.PathHoldGlobal)
	if n["on"] != false || n["by"] != "someone@example.com" || nodeNumber(n["at"]) != nodeNumber(holdAt.UnixMilli()) {
		t.Errorf("node = %v", n)
	}
	says(t, holdOK(t, "--lift"), "is not on hold; nothing changed")
}

func TestProjectHoldLiftsAnUnreadableNode(t *testing.T) {
	f := holdFixture(t)
	f.db.Set(budget.PathHoldGlobal, "stop")
	says(t, holdOK(t, "--lift"), "new runs can start")
	if n := holdNodeAt(f, budget.PathHoldGlobal); n["on"] != false {
		t.Errorf("node = %v", n)
	}
}

func TestProjectHoldLiftCannotClearAValueAboveTheNodes(t *testing.T) {
	for _, path := range []string{budget.PathHold, budget.PathHold + "/repos"} {
		f := holdFixture(t)
		f.db.Set(path, "stop")
		out, _, err := execute(t, "project", "hold", "--lift")
		if err == nil || ExitCode(err) != ExitUserError {
			t.Fatalf("%s: err = %v, out = %q", path, err, out)
		}
		msg := ErrorText(err)
		says(t, msg, "config/hold", "Firebase console")
		if utf8.RuneCountInString(msg) > 140 {
			t.Errorf("%d characters: %s", utf8.RuneCountInString(msg), msg)
		}
		if strings.Contains(out, "new runs can start") {
			t.Errorf("%s: out = %q", path, out)
		}
	}
}

func TestProjectHoldLiftRepoSaysTheProjectStillHolds(t *testing.T) {
	const still = "the project is still on hold: fugaro project hold --lift\n"
	holdFixture(t)
	holdOK(t, "--repo", "acme/app")
	if out := holdOK(t, "--lift", "--repo", "acme/app"); strings.Contains(out, "still on hold") {
		t.Errorf("no project hold, yet: %s", out)
	}
	holdOK(t)
	holdOK(t, "--repo", "acme/app")
	says(t, holdOK(t, "--lift", "--repo", "acme/app"), "new runs can start", still)
}

func TestProjectHoldLiftFailsWhenTheRereadFails(t *testing.T) {
	for _, held := range []bool{true, false} {
		holdFixture(t)
		if held {
			holdOK(t)
		}
		// Only the re-read asks for the hold whole.
		budgetTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet && r.URL.Path == "/"+budget.PathHold+".json" {
				return nil, errors.New("connection reset")
			}
			return http.DefaultTransport.RoundTrip(r)
		})
		t.Cleanup(func() { budgetTransport = nil })
		out, _, err := execute(t, "project", "hold", "--lift")
		if err == nil || ExitCode(err) != ExitRemoteError {
			t.Fatalf("held %v: err = %v, out = %q", held, err, out)
		}
		if strings.Contains(out, "new runs can start") != held || strings.Contains(out, "is not on hold") {
			t.Errorf("held %v: out = %q, err = %v", held, out, err)
		}
	}
}

func TestProjectHoldLiftRepoWithNoHoldOfItsOwn(t *testing.T) {
	holdFixture(t)
	holdOK(t)
	says(t, holdOK(t, "--lift", "--repo", "acme/app"), "is not on hold; nothing changed", "the project is still on hold: fugaro project hold --lift\n")
}

func TestProjectHoldLiftRepoUnderAValueAboveTheNodes(t *testing.T) {
	f := holdFixture(t)
	f.db.Set(budget.PathHold, "stop")
	out, _, err := execute(t, "project", "hold", "--lift", "--repo", "acme/app")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, out = %q", err, out)
	}
	says(t, ErrorText(err), "config/hold", "Firebase console")
	if strings.Contains(out, "is not on hold") {
		t.Errorf("out = %q", out)
	}
}

func TestProjectHoldLinesAreShort(t *testing.T) {
	const repo = "lattica-ai/EdgeServer"
	f := holdFixture(t)
	f.addRepo(t, repo)
	f.rewriteConfig(t, "user: someone@", "user: "+strings.Repeat("n", 30)+"@")
	out := holdOK(t, "--repo", repo, "--for", "48h") + holdOK(t, "--for", "48h") +
		holdOK(t, "--lift", "--repo", repo) + holdOK(t, "--lift", "--repo", repo)
	says(t, out, "until Jan 1 14:05", "lift it: fugaro project hold --lift --repo "+repo+"\n")
	for _, line := range strings.Split(out, "\n") {
		if n := utf8.RuneCountInString(line); n > 140 {
			t.Errorf("%d characters: %s", n, line)
		}
	}
}

func TestProjectHoldRefusesBadFlags(t *testing.T) {
	f := holdFixture(t)
	for _, args := range [][]string{
		{"--for", "0"}, {"--for", "-1h"}, {"--lift", "--for", "1h"}, {"--lift", "--reason", "x"},
		{"--reason", strings.Repeat("é", 201)},
	} {
		_, _, err := execute(t, append([]string{"project", "hold"}, args...)...)
		if err == nil || ExitCode(err) != ExitUserError {
			t.Errorf("%v: err = %v", args, err)
		}
	}
	if v := f.db.Value(budget.PathHold); v != nil {
		t.Errorf("written: %v", v)
	}
}

// A refused write must not speak of the kill switch.
func TestProjectHoldWriteErrorsSpeakOfTheHold(t *testing.T) {
	f := holdFixture(t)
	f.db.Deny(budget.PathHold)
	_, _, err := execute(t, "project", "hold")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v", err)
	}
	for _, msg := range []string{ErrorText(err), ErrorText(holdWriteErr(nil, budget.ErrKillContention))} {
		if strings.Contains(msg, "kill") || !strings.Contains(msg, "hold") || utf8.RuneCountInString(msg) > 140 {
			t.Errorf("message = %q", msg)
		}
	}
}

func TestProjectHoldReadsOldNames(t *testing.T) {
	f := holdFixture(t)
	f.db.Set(projectpolicy.PathShared(), map[string]any{"version": projectpolicy.Version - 1, "budget": map[string]any{"mode": "enforce", "per_run_usd": 5}})
	cfg := oldConfigFile(t, os.Getenv("FUGARO_CONFIG"))
	holdOK(t)
	if n := holdNodeAt(f, budget.PathHoldGlobal); n["on"] != true {
		t.Errorf("node = %v", n)
	}
	if readWhole(t, os.Getenv("FUGARO_CONFIG")) != cfg {
		t.Error("the hold wrote the config")
	}
}

func TestProjectHoldAsksTheResolver(t *testing.T) {
	for _, lift := range []bool{false, true} {
		declined, doing, doingRepo := "nothing was held", "holding the project's new runs", "holding this repository's new runs"
		var flags []string
		if lift {
			declined, doing, doingRepo = "nothing was lifted", "lifting the project's hold", "lifting this repository's hold"
			flags = []string{"--lift"}
		}
		for _, role := range []struct {
			role  accesslib.Role
			scope string
			named string
		}{
			{accesslib.RoleAdmin, "all-repos", "hold admin at all-repos"},
			{accesslib.RoleOperator, "project", "hold operator at project"},
		} {
			f := accessFixture(t, false)
			accessAs(t, f.db, accessAdminAddr, userStored(t, accessMember(t, accessAdminAddr), role.role, role.scope))
			_, _, err := execute(t, append([]string{"project", "hold"}, flags...)...)
			accessRefused(t, err, declined, doing+" needs admin at project scope", role.named)
			if v := f.db.Value(budget.PathHold); v != nil {
				t.Errorf("the refusal wrote %v", v)
			}
		}
		f := accessFixture(t, false)
		accessAs(t, f.db, accessAdminAddr, userStored(t, accessMember(t, accessAdminAddr), accesslib.RoleOperator, accessRepoCanon))
		_, _, err := execute(t, append([]string{"project", "hold", "--repo", "acme/app"}, flags...)...)
		accessRefused(t, err, declined, doingRepo+" needs admin on "+accessRepoCanon)
		if v := f.db.Value(budget.PathHold); v != nil {
			t.Errorf("the refusal wrote %v", v)
		}
	}
}

func TestProjectHoldFromAnAgentSession(t *testing.T) {
	f := holdFixture(t)
	g, c := gcpfake.NewGCS(t), gcpfake.NewCRM(t)
	c.AddProject(initProject, initProjectNumber)
	markManagedProject(t, &initRig{gcs: g, crm: c})
	cfg := readWhole(t, os.Getenv("FUGARO_CONFIG"))
	cfg = strings.Replace(cfg, "endpoints: { no_auth: true }",
		"endpoints: { no_auth: true, storage: "+g.URL+"/storage/v1/, resource_manager: "+c.URL+"/ }", 1)
	if err := os.WriteFile(os.Getenv("FUGARO_CONFIG"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDECODE", "1")
	holdOK(t)
	holdOK(t, "--lift")
	if n := holdNodeAt(f, budget.PathHoldGlobal); n["on"] != false {
		t.Errorf("node = %v", n)
	}
	if len(c.Requests()) == 0 {
		t.Error("the managed read was never made")
	}
}
