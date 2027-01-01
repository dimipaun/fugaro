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
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/mobilesession"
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
		noCloud = "new@example.com's role gives no cloud access: only a project-wide role does"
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
		{name: "a repository's viewer", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleViewer, "github/acme/*")}, refused: noCloud},
		{name: "a repository's admin", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleAdmin, "github/acme/*")}, refused: noCloud},
		{name: "every repository's operator", grants: []accesslib.Grant{userStored(t, member, accesslib.RoleOperator, "all-repos")}, refused: noCloud},
		{name: "no bucket access yet", grants: []accesslib.Grant{onboardOperator(t)},
			setup: func(_ *testing.T, r *initRig) { r.gcs.SetBucketPolicy(initRunsBucket, nil) },
			note:  "new@example.com has no access yet: run fugaro update before you send this\n"},
		{name: "only their domain has bucket access", grants: []accesslib.Grant{onboardOperator(t)},
			setup: func(_ *testing.T, r *initRig) {
				r.gcs.SetBucketPolicy(initRunsBucket, []gcpfake.Binding{{Role: "roles/storage.objectViewer", Members: []string{"domain:example.com"}}})
			},
			note: "new@example.com has no access yet: run fugaro update before you send this\n"},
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
		holders   []string
		refused   bool
		note      string
	}{
		"their domain":           {operators: []string{"domain:corp.example"}},
		"another domain":         {operators: []string{"domain:example"}, refused: true},
		"a group":                {operators: []string{"group:team@corp.example"}, note: "is on neither list: the steps work only for a member of group:team@corp.example\n"},
		"two groups":             {operators: []string{"group:team@corp.example", "group:ops@corp.example"}, note: "only for a member of group:ops@corp.example, group:team@corp.example\n"},
		"a group with no access": {operators: []string{"group:team@corp.example"}, holders: []string{"user:boss@example.com"}, note: "new@corp.example has no access yet: run fugaro update before you send this\n"},
		"a group and the domain": {operators: []string{"group:team@corp.example", "domain:corp.example"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := userRigFor(t, tc.operators, nil)
			holders := tc.holders
			if holders == nil {
				holders = tc.operators
			}
			r.gcs.SetBucketPolicy(initRunsBucket, []gcpfake.Binding{{Role: "roles/storage.objectViewer", Members: holders}})
			out, errOut, err := onboard(t, person)
			if tc.refused {
				if out != "" || !strings.Contains(ErrorText(err), "has no role in aurora") {
					t.Errorf("error %v, stdout %q, want the refusal", err, out)
				}
				return
			}
			if err != nil || !strings.Contains(out, "Sign in to Google as "+person) || !strings.Contains(errOut, tc.note) || strings.Contains(errOut, "access") != (tc.holders != nil) {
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

// signInOnboardRig is an installation where people sign in with `fugaro login`,
// run by its admin.
func signInOnboardRig(t *testing.T, grants ...accesslib.Grant) (*pairFixture, *gcpfake.Run) {
	t.Helper()
	run := gcpfake.NewRun(t)
	f := newPairFixture(t, pairMe, pairInviteEndpoint, func(cfg *string, _ *pairFixture) {
		*cfg = strings.Replace(*cfg, "runs_bucket: unused-bucket", "runs_bucket: fugaro-runs-proj-1234", 1)
		*cfg = strings.Replace(*cfg, "endpoints: { no_auth: true,", "endpoints: { no_auth: true, run: "+run.URL+",", 1)
	})
	f.pairSeedConsumerKey(t)
	userRevokeMobileAs(t)
	noAgentSession(t)
	f.phonesOff()
	run.SetServicePolicy(tf.MobileServiceName, gcpfake.Binding{Role: "roles/run.invoker", Members: []string{"allUsers"}})
	f.pairSeedGrants(t, append(grants, pairGrant(t, pairMe, accesslib.RoleAdmin, "project"))...)
	node := rigDerived(v3Node(nil))
	node["model_routing"] = map[string]any{"entries": []any{map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "launcher-pool"}}}}}
	f.db.Set(projectpolicy.PathShared(), node)
	return f, run
}

// A viewer where nobody can sign in gets the gcloud steps, and no step for what a
// viewer does not have: a token to launch with, or a queue.
func TestOnboardingAViewerWithGcloud(t *testing.T) {
	onboardRig(t, userStored(t, "user:"+onboardNew, accesslib.RoleViewer, "project"))
	out, errOut, err := onboard(t, onboardNew)
	if err != nil || out != OnboardingText(onboardNew, "aurora", "proj-1234", false, false) {
		t.Errorf("%v\n%s", err, out)
	}
	if errOut != onboardProj+onboardSend {
		t.Errorf("stderr %q", errOut)
	}
}

func TestOnboardingWithASignInLink(t *testing.T) {
	for role, token := range map[accesslib.Role]bool{accesslib.RoleOperator: true, accesslib.RoleViewer: false} {
		t.Run(string(role), func(t *testing.T) {
			f, _ := signInOnboardRig(t, pairGrant(t, onboardNew, role, "project"))
			out, errOut, err := onboard(t, onboardNew)
			if err != nil {
				t.Fatal(err)
			}
			link := inviteLinkIn(t, out)
			if f.inviteSlot(t, onboardNew)["nonce_hash"] != mobilesession.InviteNonceHash(link.Nonce) {
				t.Error("the link is not the stored invitation's")
			}
			url, err := link.URL()
			if err != nil {
				t.Fatal(err)
			}
			if want := SignInText(onboardNew, "aurora", url, pairT0.Add(mobilesession.InviteLinkLifetime), token, false); out != want {
				t.Errorf("the message is\n%s\nwant\n%s", out, want)
			}
			if strings.Contains(out, "gcloud") || strings.Contains(out, "project join") || strings.Contains(out, "accounts add") != token {
				t.Errorf("the wrong steps:\n%s", out)
			}
			if errOut != onboardProj+onboardSend {
				t.Errorf("stderr %q", errOut)
			}
			if !inviteHas(t, f, "user:"+onboardNew+" ("+string(role)+") at project") {
				t.Error("the role changed")
			}
			// Again is a new link, and the admin is told the old one is dead.
			out, errOut, err = onboard(t, onboardNew)
			if err != nil || inviteLinkIn(t, out).Nonce == link.Nonce || !strings.Contains(errOut, inviteReplacedText+"\n") || strings.Contains(errOut, mobilesession.InviteLinkBase) {
				t.Errorf("again: %v\n%s", err, errOut)
			}
		})
	}
}

func TestSignInTextNamesThePhoneWherePhonesAreOn(t *testing.T) {
	for phone, want := range map[bool]string{false: "The link works on one computer, until ", true: "The link works on one computer and one phone, until "} {
		if got := SignInText(onboardNew, "aurora", "https://example.com/i", pairT0, true, phone); !strings.Contains(got, want) {
			t.Errorf("phone %v: no %q in\n%s", phone, want, got)
		}
	}
	f, _ := signInOnboardRig(t, pairGrant(t, onboardNew, accesslib.RoleOperator, "project"))
	f.db.Set(mobilesession.EnabledPath, true)
	if out, _, err := onboard(t, onboardNew); err != nil || !strings.Contains(out, "one computer and one phone") {
		t.Errorf("phones on: %v\n%s", err, out)
	}
}

func TestOnboardingIssuesNoLinkInAnAgentSession(t *testing.T) {
	f, _ := signInOnboardRig(t, pairGrant(t, onboardNew, accesslib.RoleOperator, "project"))
	agentSession(t)
	out, _, err := onboard(t, onboardNew)
	if ExitCode(err) != ExitUserError || out != "" || !strings.Contains(err.Error(), "user onboarding-instructions new@example.com") {
		t.Errorf("out %q, err = %v, want a refusal naming the command", out, err)
	}
	if f.db.Value(mobilesession.InviteRoot) != nil {
		t.Error("a refused command issued a link")
	}
}

// An admin and a person with repositories' roles keep what they had where others
// sign in, and where it is not known whether they can, no link is made.
func TestOnboardingKeepsTheGcloudSteps(t *testing.T) {
	const noCloud = "'s role gives no cloud access: only a project-wide role does"
	for name, tc := range map[string]struct {
		role    accesslib.Role
		scope   string
		unread  bool
		refused string
	}{
		"an admin":                     {accesslib.RoleAdmin, "project", false, ""},
		"a repository's operator":      {accesslib.RoleOperator, "github/acme/app", false, noCloud},
		"every repository's viewer":    {accesslib.RoleViewer, "all-repos", false, noCloud},
		"an operator, sign-in unread":  {accesslib.RoleOperator, "project", true, ""},
		"a viewer, and sign-in unread": {accesslib.RoleViewer, "project", true, "could not check whether new@example.com can use fugaro login"},
	} {
		t.Run(name, func(t *testing.T) {
			f, run := signInOnboardRig(t, pairGrant(t, onboardNew, tc.role, tc.scope))
			if tc.unread {
				run.Close()
			}
			out, errOut, err := onboard(t, onboardNew)
			if f.db.Value(mobilesession.InviteRoot) != nil {
				t.Error("a link was issued")
			}
			if tc.refused != "" {
				if err == nil || out != "" || !strings.Contains(err.Error(), tc.refused) {
					t.Errorf("out %q, err = %v, want %q", out, err, tc.refused)
				}
				return
			}
			if err != nil || out != OnboardingText(onboardNew, "aurora", "proj-1234", true, true) {
				t.Errorf("%v\n%s", err, out)
			}
			if strings.Contains(errOut, "whether fugaro login works could not be read") != tc.unread {
				t.Errorf("stderr %q", errOut)
			}
		})
	}
}
