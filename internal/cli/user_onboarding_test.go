package cli

//fugaro:labels user

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	onboardNew  = "new@example.com"
	onboardProj = "project: aurora (GCP proj-1234)\n"
	onboardWho  = "Only a project owner, or an admin an earlier update gave access, can run the update.\n"
	onboardSend = "Send these instructions to new@example.com:\n\n"
)

// onboardRig is an installation where new@example.com holds grants, has access
// to the runs bucket, and the published routing names the launcher's own pool.
func onboardRig(t *testing.T, grants ...accesslib.Grant) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := userPairRig(t, userPairLists{}, grants...)
	r.gcs.SetBucketPolicy(initRunsBucket, []gcpfake.Binding{{Role: "roles/storage.objectViewer", Members: []string{"user:New@example.com"}}})
	onboardRouting(db, map[string]any{"kind": "launcher-pool"})
	return r, db
}

func onboardRouting(db *gcpfake.RTDB, source map[string]any) {
	node := rigDerived(v3Node(nil))
	node["model_routing"] = map[string]any{"entries": []any{map[string]any{"match": "claude-*", "chain": []any{source}}}}
	db.Set(projectpolicy.PathShared(), node)
}

func onboardOperator(t *testing.T) accesslib.Grant {
	t.Helper()
	return userStored(t, "user:"+onboardNew, accesslib.RoleOperator, "project")
}

func onboardText(token bool) string {
	return OnboardingText(onboardNew, initProjectName, initProject, token, true)
}

func onboard(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return execute(t, append([]string{"user", "onboarding-instructions"}, args...)...)
}

func TestOnboardingTextIsTheSpecs(t *testing.T) {
	spec, err := os.ReadFile("../../docs/superpowers/specs/2026-12-31-onboarding-instructions-design.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(spec), "```\n"+onboardSend)
	want, _, closed := strings.Cut(rest, "```\n")
	if !ok || !closed {
		t.Fatal("the spec has no instructions block")
	}
	if got := OnboardingText(onboardNew, "acme", "acme-fugaro", true, true); got != want {
		t.Errorf("the message is\n%s\nwant\n%s", got, want)
	}
	got := OnboardingText(onboardNew, "acme", "acme-fugaro", false, true)
	if strings.Contains(got, "accounts add") || !strings.HasSuffix(got, "7. Check that it works:\n   fugaro watch --project acme\n") {
		t.Errorf("with no token step the message is\n%s", got)
	}
	if got := OnboardingText(onboardNew, "acme", "acme-fugaro", true, false); strings.Contains(got, "orchestrator") || !strings.Contains(got, "installs the Claude Code plugin:\n") {
		t.Errorf("with no queue the message is\n%s", got)
	}
}

func TestOnboardingReadiness(t *testing.T) {
	const (
		noCloud = "new@example.com's role gives no cloud access yet, so these steps would fail: only a project-wide operator or admin has it"
		noRole  = "new@example.com has no role in aurora: run fugaro user grant user:new@example.com --role operator --scope project"
	)
	member := "user:" + onboardNew
	for _, tc := range []struct {
		name    string
		grants  []accesslib.Grant
		setup   func(*testing.T, *initRig)
		args    []string
		refused string
		note    string
	}{
		{name: "ready", grants: []accesslib.Grant{onboardOperator(t)}},
		{name: "written as user:", grants: []accesslib.Grant{onboardOperator(t)}, args: []string{member}},
		{name: "an admin", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleAdmin, "project")}},
		{name: "several grants, one project-wide", grants: []accesslib.Grant{
			userStored(t, member, accesslib.RoleViewer, "all-repos"), userStored(t, member, accesslib.RoleAdmin, "github/acme/api"), onboardOperator(t)}},
		{name: "no role", refused: noRole},
		{name: "no role, with --project", args: []string{onboardNew, "--project", initProjectName},
			refused: "new@example.com has no role in aurora: run fugaro user grant user:new@example.com --role operator --scope project --project aurora"},
		{name: "a viewer", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleViewer, "project")}, refused: noCloud},
		{name: "a repository's admin", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleAdmin, "github/acme/*")}, refused: noCloud},
		{name: "every repository's operator", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleOperator, "all-repos")}, refused: noCloud},
		{name: "no bucket access yet", grants: []accesslib.Grant{onboardOperator(t)},
			setup: func(_ *testing.T, r *initRig) { r.gcs.SetBucketPolicy(initRunsBucket, nil) },
			note:  "new@example.com has no access yet: run fugaro update before you send this\n"},
		{name: "bucket policy unreadable", grants: []accesslib.Grant{onboardOperator(t)},
			setup: func(_ *testing.T, r *initRig) { r.gcs.RefuseBucketPolicy(initRunsBucket) },
			note:  "could not check whether new@example.com has access yet: run fugaro update first if you just granted the role\n"},
		{name: "a runs bucket of its own", grants: []accesslib.Grant{onboardOperator(t)},
			setup: func(t *testing.T, r *initRig) {
				cfg := strings.Replace(string(r.configNow(t)), "runs_bucket: "+initRunsBucket, "runs_bucket: custom-runs", 1)
				if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			refused: "teammates cannot join aurora: its runs bucket is custom-runs, not fugaro-runs-proj-1234"},
		{name: "a group", args: []string{"group:team@example.com"}, refused: "is not written as user:<email>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := onboardRig(t, tc.grants...)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			args := tc.args
			if args == nil {
				args = []string{onboardNew}
			}
			out, errOut, err := onboard(t, args...)
			if tc.refused != "" {
				if ExitCode(err) != ExitUserError || !strings.Contains(ErrorText(err), tc.refused) || out != "" {
					t.Errorf("exit %d, error %v, stdout %q; want the refusal %q", ExitCode(err), err, out, tc.refused)
				}
				return
			}
			if err != nil || out != onboardText(true) || errOut != onboardProj+tc.note+onboardSend {
				t.Errorf("error %v, stdout\n%s\nstderr %q, want %q", err, out, errOut, onboardProj+tc.note+onboardSend)
			}
		})
	}
}

// With no budget database the config's own two lists are the roles.
func TestOnboardingReadsTheListsWithNoBudget(t *testing.T) {
	r := userRigFor(t, []string{"user:" + onboardNew}, []string{"user:boss@example.com"})
	r.gcs.SetBucketPolicy(initRunsBucket, []gcpfake.Binding{{Role: "roles/storage.objectViewer", Members: []string{"user:" + onboardNew, "user:boss@example.com"}}})
	for _, address := range []string{onboardNew, "boss@example.com"} {
		if out, _, err := onboard(t, address); err != nil || !strings.Contains(out, "Sign in to Google as "+address) || strings.Contains(out, "orchestrator") {
			t.Errorf("%s: %v\n%s", address, err, out)
		}
	}
	if out, _, err := onboard(t, "other@example.com"); out != "" || !strings.Contains(ErrorText(err), "run fugaro user add user:other@example.com --role operator") {
		t.Errorf("a person on neither list: %v\n%s", err, out)
	}
}

// A domain's people are known by their address, and a group's are not.
func TestOnboardingReadsDomainsAndGroupsWithNoBudget(t *testing.T) {
	const person = "new@corp.example"
	for name, tc := range map[string]struct {
		operators []string
		refused   bool
		note      string
	}{
		"their domain":           {operators: []string{"domain:corp.example"}},
		"another domain":         {operators: []string{"domain:example"}, refused: true},
		"a group":                {operators: []string{"group:team@corp.example"}, note: "is on neither list: the steps work only for a member of group:team@corp.example\n"},
		"a group and the domain": {operators: []string{"group:team@corp.example", "domain:corp.example"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := userRigFor(t, tc.operators, nil)
			r.gcs.SetBucketPolicy(initRunsBucket, []gcpfake.Binding{{Role: "roles/storage.objectViewer", Members: tc.operators}})
			out, errOut, err := onboard(t, person)
			if tc.refused {
				if out != "" || !strings.Contains(ErrorText(err), "has no role in aurora") {
					t.Errorf("error %v, stdout %q, want the refusal", err, out)
				}
				return
			}
			if err != nil || !strings.Contains(out, "Sign in to Google as "+person) || !strings.Contains(errOut, tc.note) || strings.Contains(errOut, "access") {
				t.Errorf("error %v, stdout\n%s\nstderr %q", err, out, errOut)
			}
		})
	}
}

func TestOnboardingTokenStep(t *testing.T) {
	const note = "aurora's model routing is not known: drop the Claude token step if runs do not use each person's own pool\n"
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *initRig, *gcpfake.RTDB)
		token bool
		note  string
	}{
		{"the launcher's pool", func(*testing.T, *initRig, *gcpfake.RTDB) {}, true, ""},
		{"no launcher's pool", func(_ *testing.T, _ *initRig, db *gcpfake.RTDB) {
			onboardRouting(db, map[string]any{"kind": "anthropic"})
		}, false, ""},
		{"only this config has a table", func(t *testing.T, r *initRig, db *gcpfake.RTDB) {
			db.Set(projectpolicy.PathShared(), rigDerived(v3Node(nil)))
			r.appendConfig(t, "model_routing:\n  - match: claude-*\n    chain:\n      - { kind: anthropic }\n")
		}, false, ""},
		{"no table anywhere", func(_ *testing.T, _ *initRig, db *gcpfake.RTDB) {
			db.Set(projectpolicy.PathShared(), rigDerived(v3Node(nil)))
		}, true, note},
		{"unreadable", func(_ *testing.T, _ *initRig, db *gcpfake.RTDB) { db.DenyRead(projectpolicy.PathShared()) }, true, note},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, db := onboardRig(t, onboardOperator(t))
			tc.setup(t, r, db)
			out, errOut, err := onboard(t, onboardNew)
			if err != nil || out != onboardText(tc.token) || errOut != onboardProj+tc.note+onboardSend {
				t.Errorf("error %v, stdout\n%s\nstderr %q, want %q", err, out, errOut, onboardProj+tc.note+onboardSend)
			}
		})
	}
}

func TestOnboardingStdoutIsTheMessageAlone(t *testing.T) {
	r, _ := onboardRig(t, onboardOperator(t))
	r.gcs.SetBucketPolicy(initRunsBucket, nil)
	out, errOut, err := onboard(t, onboardNew, "--project", initProjectName)
	if err != nil || out != onboardText(true) {
		t.Errorf("error %v, stdout\n%s", err, out)
	}
	if want := onboardProj + "new@example.com has no access yet: run fugaro update --project aurora before you send this\n" + onboardSend; errOut != want {
		t.Errorf("stderr %q, want %q", errOut, want)
	}
}

func TestOnboardingRunsInAnAgentSession(t *testing.T) {
	r, db := onboardRig(t, onboardOperator(t))
	agentSession(t)
	// The project config where a checkout of an enrolled repository is remembered.
	home := os.Getenv("XDG_CONFIG_HOME")
	path := writeProject(t, initProjectName, initProject)
	if err := os.WriteFile(path, r.configNow(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	t.Chdir(checkoutsAt(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: aurora\ngcp_project: proj-1234\n", "https://bitbucket.org/acme/sandbox.git"))
	was, node, seen := snapshotTree(t, home), db.Value("/"), len(r.gcs.Requests())
	out, errOut, err := onboard(t, onboardNew)
	if err != nil || out != onboardText(true) {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if after := snapshotTree(t, home); after != was {
		t.Errorf("the config home was written:\n%s\nwas\n%s", after, was)
	}
	if after := db.Value("/"); !reflect.DeepEqual(after, node) {
		t.Errorf("the database was written:\n%v", after)
	}
	for _, rq := range r.gcs.Requests()[seen:] {
		if rq.Method != http.MethodGet {
			t.Errorf("Cloud Storage was written: %s %s", rq.Method, rq.Path)
		}
	}
}
