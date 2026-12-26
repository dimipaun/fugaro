package cli

//fugaro:labels user

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/shellword"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// userCommand runs the user command tree on its own, so a case here drives one
// command's own flags and output without the root's persistent hooks (the
// plugin staleness line, the update check). That the root reaches the command
// is TestUserIsRegisteredOnTheRoot's to say, not this harness's.
func userCommand(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return userCommandOn(t, newUserCmd(), args...)
}

// TestUserIsRegisteredOnTheRoot: `fugaro user` is wired into the released tree
// (root.go). Every other case here calls newUserCmd() directly, so nothing else
// in this file would notice the command falling out of the root.
func TestUserIsRegisteredOnTheRoot(t *testing.T) {
	cmd, _, err := NewRootCmd().Find([]string{"user", "add"})
	if err != nil {
		t.Fatalf("fugaro user add does not resolve on the root tree: %v", err)
	}
	if cmd == nil || cmd.CommandPath() != "fugaro user add" {
		t.Fatalf("the root tree resolves fugaro user add to %v, want fugaro user add", cmd)
	}
	if parent := cmd.Parent(); parent == nil || parent.Name() != "user" || parent.Hidden {
		t.Errorf("fugaro user add's parent is %v, want the visible fugaro user command", parent)
	}
}

// userCommandOn is userCommand on a command tree the caller built.
func userCommandOn(t *testing.T, cmd *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// userStateJSON is the installation's state as its read proves it managed:
// terraform state rm leaves the root's outputs behind, so outputs alone do
// not say the installation is there.
const userStateJSON = `{"format_version":"1.2","values":{"root_module":{"resources":[{"address":"module.installation.google_storage_bucket.runs"}]}}}`

// userRig is the initRig with the read both writing subcommands make: the
// installation's own outputs, and a state that still manages something.
type userRig struct {
	*initRig
	before []byte // the local config as it was, for the refusals that write nothing
}

// userRigFor builds the rig with these operators and admins in BOTH the
// local config and the installation's outputs, which is the state a change is
// allowed to start from: the two must agree, or the command refuses.
func userRigFor(t *testing.T, operators, admins []string) *userRig {
	t.Helper()
	noAgentSession(t)
	r := &userRig{initRig: newInitRig(t)}
	r.appendConfig(t, "terraform:\n  launchers: "+yamlList(operators)+"\n  operators: "+yamlList(admins)+"\n")
	r.installationSets(t, operators, admins)
	r.script["show -json"] = map[string]any{"stdout": userStateJSON}
	r.save(t)
	r.before = r.configNow(t)
	return r
}

// yamlList is a member list as the config writes it: quoted, so a member's
// own punctuation can never be read as YAML's.
func yamlList(members []string) string {
	if len(members) == 0 {
		return "[]"
	}
	quoted := make([]string, 0, len(members))
	for _, m := range members {
		quoted = append(quoted, `"`+m+`"`)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// installationSets rewrites what the installation's own outputs list.
func (r *userRig) installationSets(t *testing.T, operators, admins []string) {
	t.Helper()
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": operators, "operators": admins})}
	r.save(t)
}

// configNow is the local config as it is on disk now.
func (r *initRig) configNow(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// unchanged fails the test when the local config is not byte for byte what it
// was: a refused command writes nothing at all.
func (r *userRig) unchanged(t *testing.T) {
	t.Helper()
	if now := r.configNow(t); !bytes.Equal(now, r.before) {
		t.Errorf("the local config changed:\n%s\n→\n%s", r.before, now)
	}
}

// lists is the two lists the local config holds now.
func (r *userRig) lists(t *testing.T) (operators, admins []string) {
	t.Helper()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return lc.Terraform.Operators, lc.Terraform.Admins
}

// terraformReadsOnly fails the test when the run reached a Terraform
// subcommand that is not a read: the change this command makes is the local
// config's, and nothing is planned or applied.
func (r *userRig) terraformReadsOnly(t *testing.T) {
	t.Helper()
	for _, c := range r.calls(t) {
		switch c[0] {
		case "init", "output", "show", "version":
		default:
			t.Errorf("the command ran terraform %s", strings.Join(c, " "))
		}
	}
}

// noCloudWrites fails the test when any of the fakes was sent a call that
// would change something. The lists are the local config's, and an IAM grant is
// what a later fugaro update writes in its apply — a `user rm` revokes the
// grants it reaches itself (DG5, D3454), and this rig's policy holds nobody, so
// what it makes here is the Resource Manager read and never a write.
func (r *userRig) noCloudWrites(t *testing.T) {
	t.Helper()
	for name, s := range map[string]*gcpfake.Server{
		"artifact_registry": r.ar.Server, "crm": r.crm.Server, "gcs": r.gcs.Server,
		"iam": r.iam.Server, "logging": r.logs.Server, "run": r.run.Server,
		"scheduler": r.sched.Server, "secrets": r.sm.Server, "service_usage": r.su.Server,
	} {
		for _, req := range s.Requests() {
			switch req.Method {
			case "GET", "HEAD":
			// Resource Manager reads its IAM through POST (getIamPolicy,
			// testIamPermissions): a read the command is allowed, and not a
			// write.
			case "POST":
				if strings.HasSuffix(req.Path, ":getIamPolicy") || strings.HasSuffix(req.Path, ":testIamPermissions") {
					continue
				}
				t.Errorf("the command sent %s %s to %s", req.Method, req.Path, name)
			default:
				t.Errorf("the command sent %s %s to %s", req.Method, req.Path, name)
			}
		}
	}
}

// TestUserAddWritesOperator: the whole of a successful add — one member added
// to one list, the other list untouched, nothing applied anywhere.
func TestUserAddWritesOperator(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com"}, []string{"user:person-1@example.com"})
	out, _, err := userCommand(t, "add", "user:person-2@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	operators, admins := r.lists(t)
	want := []string{"user:person-1@example.com", "user:person-2@example.com"}
	if strings.Join(operators, ",") != strings.Join(want, ",") {
		t.Errorf("operators = %v, want %v", operators, want)
	}
	if len(admins) != 1 || admins[0] != "user:person-1@example.com" {
		t.Errorf("the admins list was changed: %v", admins)
	}
	if !strings.Contains(out, "user:person-2@example.com") || !strings.Contains(out, "now an operator") {
		t.Errorf("the command does not say what it did:\n%s", out)
	}
	// The write is what the read above it allowed: the installation's own
	// outputs were read, so a list that had drifted from them could not have
	// reached the file (TestUserRefusesStaleLocalList is that refusal).
	if len(r.ran(t, "output")) == 0 || len(r.ran(t, "show")) == 0 {
		t.Errorf("the installation's own outputs were not read: %v", r.calls(t))
	}
	r.terraformReadsOnly(t)
	r.noCloudWrites(t)
}

// TestUserAddWritesAdmin: the admin branch of the write, which is the
// same code path as the operator's with the other list behind it — and the one
// that decides who may settle the installation, so it is exercised on its own.
func TestUserAddWritesAdmin(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com"}, []string{"user:person-1@example.com"})
	out, _, err := userCommand(t, "add", "user:person-2@example.com", "--role", "admin")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	operators, admins := r.lists(t)
	if strings.Join(admins, ",") != "user:person-1@example.com,user:person-2@example.com" {
		t.Errorf("admins = %v, want both members", admins)
	}
	if strings.Join(operators, ",") != "user:person-1@example.com" {
		t.Errorf("the operators list was changed: %v", operators)
	}
	if !strings.Contains(out, "now an admin") {
		t.Errorf("the command does not say what it did:\n%s", out)
	}
	r.terraformReadsOnly(t)
	r.noCloudWrites(t)
}

// TestUserAddNamesTheGrantWhereARosterDecides: with a roster the update applies
// no person this config alone lists, so add does not say it will.
func TestUserAddNamesTheGrantWhereARosterDecides(t *testing.T) {
	const root = "user:root@example.com"
	for name, set := range map[string]func(*gcpfake.RTDB){
		"a roster":         func(*gcpfake.RTDB) {},
		"one that refuses": func(db *gcpfake.RTDB) { db.DenyRead(budget.PathMark) },
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			r, db := accessRig(t, []string{root}, []string{root}, []string{root}, []string{root})
			set(db)
			// The second add finds the member in the config, which says nothing
			// about the roster.
			for range 2 {
				out, _, err := userCommand(t, "add", "user:new@example.com", "--role", "operator")
				if err != nil {
					t.Fatal(err)
				}
				r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": []string{root, "user:new@example.com"}, "operators": []string{root}})}
				r.save(t)
				grant := "`" + selfCommand() + " user grant --config " + shellword.Quote(r.cfg) + " user:new@example.com --role operator --scope project`, which replaces their role there"
				if !strings.Contains(out, grant) || strings.Contains(out, "takes effect") || strings.Contains(out, "is now") || strings.Contains(out, "already") {
					t.Errorf("want %s named, and no role claimed:\n%s", grant, out)
				}
			}
		})
	}
}

// TestUserAddOfAnAdminNamesNoGrant: with a roster, a grant of operator replaces
// the admin role, so add names none for a person this config lists as an admin.
func TestUserAddOfAnAdminNamesNoGrant(t *testing.T) {
	const root = "user:root@example.com"
	noAgentSession(t)
	r, _ := accessRig(t, []string{root}, []string{root}, []string{root}, []string{root})
	before := r.configNow(t)
	out, _, err := userCommand(t, "add", root, "--role", "operator")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "as an admin") || !strings.Contains(out, "nothing was written") || strings.Contains(out, "user grant") {
		t.Errorf("want the admin named and no command:\n%s", out)
	}
	if !bytes.Equal(before, r.configNow(t)) {
		t.Error("the config was written")
	}
}

// TestUserAddDoesNotPersistRegion: --region addresses this invocation, and the
// config this command writes is the one on disk — the selection's copy has the
// flag applied to it (selectProject → announce → localcfg.Config.Override), so
// a document marshalled from that copy would make an ephemeral --region the
// installation's own region, which the next fugaro update applies to every
// resource of the project.
func TestUserAddDoesNotPersistRegion(t *testing.T) {
	r := userRigFor(t, nil, nil)
	out, _, err := userCommand(t, "add", "user:person-1@example.com", "--role", "operator", "--region", "europe-west1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lc, err := localcfg.Parse(r.configNow(t))
	if err != nil {
		t.Fatal(err)
	}
	if lc.Region != "us-east5" {
		t.Errorf("the written config's region is %q, want the file's own us-east5: an ephemeral --region became the installation's region on disk", lc.Region)
	}
	if got := strings.Join(lc.Terraform.Operators, ","); got != "user:person-1@example.com" {
		t.Errorf("the add did not write the list it was for: %q", got)
	}
}

// TestUserAddRequiresRole: --role has no default. Adding a person to the wrong
// list is a grant, and no default can be the right one for both.
func TestUserAddRequiresRole(t *testing.T) {
	r := userRigFor(t, nil, nil)
	for _, args := range [][]string{
		{"add", "user:person-1@example.com"},
		{"add", "user:person-1@example.com", "--role", "owner"},
		{"rm", "user:person-1@example.com"},
		{"rm", "user:person-1@example.com", "--role", ""},
	} {
		out, _, err := userCommand(t, args...)
		if err == nil {
			t.Fatalf("%v ran without a usable --role:\n%s", args, out)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("%v: exit %d, want %d", args, ExitCode(err), ExitUserError)
		}
		if !strings.Contains(err.Error(), "--role") {
			t.Errorf("%v: the refusal does not name --role: %v", args, err)
		}
	}
	r.unchanged(t)
}

// TestUserAddRefusesDomain: the operator and admin roles carry the token
// signer's own token-minter role (F44), so a domain: member would hand a whole
// domain the right to mint an operator's identity — which is what F42 found
// localcfg's own member rule lets through for these two lists. Everything that
// is not one person is refused, in any case and with or without surrounding
// whitespace, and nothing is written.
func TestUserAddRefusesDomain(t *testing.T) {
	for _, member := range []string{
		"domain:example.com",
		"Domain:example.com",
		"DOMAIN:Example.com",
		"group:eng@example.com",
		"Group:eng@example.com",
		"serviceAccount:bot@proj-1234.iam.gserviceaccount.com",
		"allUsers",
		"allAuthenticatedUsers",
		"ALLUSERS",
		"user:*",
		"user:person-1@example.com*",
		"user:person-1@*",
		" user:person-1@example.com",
		"user:person-1@example.com ",
		"USER:person-1@example.com",
		"User:person-1@example.com",
		"user:person-1@example.com\u00a0",
		"user:person-1",
	} {
		t.Run(member, func(t *testing.T) {
			r := userRigFor(t, nil, nil)
			out, _, err := userCommand(t, "add", member, "--role", "operator")
			if err == nil {
				t.Fatalf("%q was accepted as a member:\n%s", member, out)
			}
			if ExitCode(err) != ExitUserError {
				t.Errorf("exit %d, want %d", ExitCode(err), ExitUserError)
			}
			if !strings.Contains(err.Error(), "user:") {
				t.Errorf("the refusal does not say what a member must be: %v", err)
			}
			r.unchanged(t)
		})
	}
}

// TestUserRefusesStaleLocalList: this machine's lists are what its next
// `fugaro update` applies, so a change written from a list that predates
// another admin's member would revoke that member in the same apply — the
// second trap F42 found. The outputs are read first, and a config that
// disagrees with them is refused, whichever of the two lists it is.
func TestUserRefusesStaleLocalList(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		localO, localA, remoteO, remoteA []string
		wantList                         string
	}{
		{
			name:   "a member this machine has never seen",
			localO: []string{"user:person-1@example.com"}, localA: []string{"user:person-1@example.com"},
			remoteO: []string{"user:person-1@example.com", "user:person-2@example.com"},
			remoteA: []string{"user:person-1@example.com"},
			// Only the operators differ, so only they may be named.
			wantList: "operators",
		},
		{
			name:   "the installation lists no operator at all",
			localO: []string{"user:person-1@example.com"}, localA: []string{"user:person-1@example.com"},
			remoteO: nil, remoteA: []string{"user:person-1@example.com"},
			wantList: "operators",
		},
		{
			name:   "only the admins differ",
			localO: []string{"user:person-1@example.com"}, localA: []string{"user:person-1@example.com"},
			remoteO:  []string{"user:person-1@example.com"},
			remoteA:  []string{"user:person-1@example.com", "user:person-2@example.com"},
			wantList: "admins",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := userRigFor(t, tc.localO, tc.localA)
			r.installationSets(t, tc.remoteO, tc.remoteA)
			out, _, err := userCommand(t, "add", "user:person-3@example.com", "--role", "operator")
			if err == nil {
				t.Fatalf("a stale list was edited:\n%s", out)
			}
			if !strings.Contains(err.Error(), tc.wantList) {
				t.Errorf("the refusal does not name the %s list: %v", tc.wantList, err)
			}
			other := "operators"
			if tc.wantList == "operators" {
				other = "admins"
			}
			if strings.Contains(err.Error(), other) {
				t.Errorf("the refusal names the %s list although only the %s differs: %v", other, tc.wantList, err)
			}
			if !strings.Contains(err.Error(), "fugaro update") {
				t.Errorf("the refusal does not name the command that settles it: %v", err)
			}
			r.unchanged(t)
			// And the same read refuses rm: removing a member from a stale
			// list drops the members it has never seen just as an add does.
			if _, _, err := userCommand(t, "rm", "user:person-1@example.com", "--role", "operator"); err == nil {
				t.Error("a stale list was edited by rm")
			}
			r.unchanged(t)
			r.terraformReadsOnly(t)
		})
	}
}

// TestAStaleListIsSettledWithoutDroppingAnyone: with no grants node a plain
// update applies this config's lists, so the command named keeps the
// installation's; with one the update reads the node, and names no list.
func TestAStaleListIsSettledWithoutDroppingAnyone(t *testing.T) {
	const root, other = "user:root@example.com", "user:o'brien@example.com"
	outs := infra.InstallationOutputs{Launchers: []string{root, other, "group:eng@example.com"}, Operators: []string{root, "group:eng@example.com"}}
	lc, roster := &localcfg.Config{Name: "aurora"}, false
	reads := func() bool { return roster }
	lc.Terraform.Operators, lc.Terraform.Admins = []string{root}, []string{root}
	keep := selfCommand() + " update --project aurora --operator user:root@example.com --operator " + shellword.Quote(other) +
		" --admin user:root@example.com --admin group:eng@example.com"
	if err := userFresh(lc, outs, " --project aurora", reads); err == nil || !strings.Contains(err.Error(), "`"+keep+"` to keep those (") {
		t.Errorf("want %q named: %v", keep, err)
	}
	// An installation whose operators are its admin group alone still names one,
	// or the update would take the operators of this config.
	group := infra.InstallationOutputs{Launchers: []string{"group:eng@example.com"}, Operators: []string{"group:eng@example.com"}}
	if err := userFresh(lc, group, " --project aurora", reads); err == nil || !strings.Contains(err.Error(), " --operator group:eng@example.com --admin group:eng@example.com`") {
		t.Errorf("the command leaves the operators to this config: %v", err)
	}
	roster = true
	if err := userFresh(lc, outs, " --project aurora", reads); err == nil || strings.Contains(err.Error(), "--operator") || !strings.Contains(err.Error(), "run `"+selfCommand()+" update --project aurora` first") {
		t.Errorf("with a grants node the update alone settles it: %v", err)
	}
}

// TestAStaleListNamesTheUpdateThatIsSafe: "run fugaro update first" is said only
// where that update reads the roster, and the command settles the config named.
func TestAStaleListNamesTheUpdateThatIsSafe(t *testing.T) {
	const root, other = "user:root@example.com", "user:other@example.com"
	for name, tc := range map[string]struct {
		set   func(*gcpfake.RTDB)
		first bool
	}{
		"its own database": {func(*gcpfake.RTDB) {}, true},
		"an outage":        {func(db *gcpfake.RTDB) { db.Close() }, true},
		"one that refuses": {func(db *gcpfake.RTDB) { db.DenyRead(budget.PathMark) }, true},
		"another installation's": {func(db *gcpfake.RTDB) {
			db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "other", "gcp_project": initProject, "version": 1})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			r, db := accessRig(t, []string{root}, []string{root}, []string{root, other}, []string{root})
			tc.set(db)
			// $FUGARO_CONFIG selects the rig's config, which is not the project's
			// default file: --project would settle another.
			_, _, err := userCommand(t, "add", "user:new@example.com", "--role", "operator")
			if err == nil {
				t.Fatal("a stale list was edited")
			}
			update := "`" + selfCommand() + " update --config " + shellword.Quote(r.cfg)
			if got := strings.Contains(err.Error(), "run "+update+"` first"); got != tc.first {
				t.Errorf("the update alone is named: %v, want %v: %v", got, tc.first, err)
			}
			if !tc.first && !strings.Contains(err.Error(), "Run "+update+" --operator ") {
				t.Errorf("the command does not name this config: %v", err)
			}
		})
	}
}

// TestUpdateReadsRosterAsksTheOwnershipQuestion: a config that names no Firebase
// project, or another one's unmarked database, has an update that applies this
// machine's lists.
func TestUpdateReadsRosterAsksTheOwnershipQuestion(t *testing.T) {
	for name, tc := range map[string]struct {
		firebase string
		marked   bool
		want     bool
	}{
		"its own project":            {initProject, true, true},
		"no firebase_project":        {"", true, false},
		"a separate one, marked":     {"proj-other", true, true},
		"a separate one, not marked": {"proj-other", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			db := gcpfake.NewRTDB(t)
			if tc.marked {
				db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
			}
			lc := &localcfg.Config{Name: initProjectName, GCPProject: initProject, Budget: &localcfg.Budget{RTDBURL: db.URL, FirebaseProject: tc.firebase}}
			lc.Endpoints.NoAuth = true
			if got, unread := updateReadsRoster(t.Context(), lc); got != tc.want || unread {
				t.Errorf("updateReadsRoster = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestUserRefusesStaleAdmins: the admins list is checked too, and it is
// the list the refusal names when only it differs.
func TestUserRefusesStaleAdmins(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com"}, []string{"user:person-1@example.com"})
	r.installationSets(t, []string{"user:person-1@example.com"}, []string{"user:person-1@example.com", "user:person-2@example.com"})
	out, _, err := userCommand(t, "add", "user:person-3@example.com", "--role", "admin")
	if err == nil {
		t.Fatalf("a stale admins list was edited:\n%s", out)
	}
	if !strings.Contains(err.Error(), "admins") || strings.Contains(err.Error(), "operators") {
		t.Errorf("the refusal does not name the admins list and only it: %v", err)
	}
	r.unchanged(t)
}

// TestUserRmRemoves: a removal takes one member off one list, and removing a
// member who is not there writes nothing and says so.
func TestUserRmRemoves(t *testing.T) {
	r := userRigFor(t,
		[]string{"user:person-1@example.com", "user:person-2@example.com"},
		[]string{"user:person-1@example.com"})
	out, _, err := userCommand(t, "rm", "user:person-2@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	operators, admins := r.lists(t)
	if len(operators) != 1 || operators[0] != "user:person-1@example.com" {
		t.Errorf("operators = %v, want the first member alone", operators)
	}
	if len(admins) != 1 || admins[0] != "user:person-1@example.com" {
		t.Errorf("the admins list was changed: %v", admins)
	}
	if !strings.Contains(out, "no longer an operator") {
		t.Errorf("the command does not say what it did:\n%s", out)
	}
	r.terraformReadsOnly(t)
	r.noCloudWrites(t)

	// Removing a member who is not on the list writes nothing and says so. A
	// rig of its own, because the removal above left this machine's list one
	// member shorter than the installation's — the state the next write
	// refuses (TestUserRefusesStaleLocalList).
	absent := userRigFor(t, []string{"user:person-1@example.com"}, nil)
	out, _, err = userCommand(t, "rm", "user:person-2@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "not an operator") || !strings.Contains(out, "nothing was written") {
		t.Errorf("removing an absent member does not say nothing was written:\n%s", out)
	}
	absent.unchanged(t)
	absent.noCloudWrites(t)
}

// TestUserRmRemovesAdmin: a removal from the admins list, the other half
// of the pair TestUserAddWritesAdmin covers.
func TestUserRmRemovesAdmin(t *testing.T) {
	r := userRigFor(t,
		[]string{"user:person-1@example.com"},
		[]string{"user:person-1@example.com", "user:person-2@example.com"})
	out, _, err := userCommand(t, "rm", "user:person-2@example.com", "--role", "admin")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	operators, admins := r.lists(t)
	if strings.Join(admins, ",") != "user:person-1@example.com" {
		t.Errorf("admins = %v, want the first member alone", admins)
	}
	if strings.Join(operators, ",") != "user:person-1@example.com" {
		t.Errorf("the operators list was changed: %v", operators)
	}
	if !strings.Contains(out, "no longer an admin") {
		t.Errorf("the command does not say what it did:\n%s", out)
	}
	r.terraformReadsOnly(t)
	r.noCloudWrites(t)
}

// TestUserRmRefusesTheLastAdmin: an installation with no admin at all
// has nobody this machine can be told to settle it — an update, an add, a
// budget — and the next fugaro update would apply the empty list over the one
// the installation holds, dropping every admin binding. A project Owner can
// restore it from outside, so this is a refusal with what to do first in it
// rather than a break-glass. The operators list may be emptied: a run nobody
// can start is not the same as an installation nobody can put right here.
func TestUserRmRefusesTheLastAdmin(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com"}, []string{"user:person-1@example.com"})
	out, _, err := userCommand(t, "rm", "user:person-1@example.com", "--role", "admin")
	if err == nil {
		t.Fatalf("the last admin was removed:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d", ExitCode(err), ExitUserError)
	}
	if !strings.Contains(err.Error(), "no admin") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("the refusal does not say what it would leave and that nothing was written: %v", err)
	}
	r.unchanged(t)

	l := userRigFor(t, []string{"user:person-1@example.com"}, []string{"user:person-1@example.com"})
	if out, _, err := userCommand(t, "rm", "user:person-1@example.com", "--role", "operator"); err != nil {
		t.Errorf("the last operator was not removable: %v\n%s", err, out)
	}
	if operators, _ := l.lists(t); len(operators) != 0 {
		t.Errorf("operators = %v, want none", operators)
	}
}

// userRigMe is who the rig's local config says the caller is — initConfig's
// own `user: test@example.com` — written as the member text the two lists
// hold, which is the member roles.go's meMember writes.
const userRigMe = "user:test@example.com"

// TestUserRmRefusesRemovingYourselfWithTwoAdmins: the person running the
// command cannot take their own member off the admins list, even when the
// list holds somebody else and removing them would leave it populated. The
// admins list is who can be told to settle the installation, and settling
// it is not a thing a person hands off to themselves: another admin has to
// remove them, or a project Owner from outside the list.
func TestUserRmRefusesRemovingYourselfWithTwoAdmins(t *testing.T) {
	r := userRigFor(t, nil, []string{userRigMe, "user:person-2@example.com"})
	out, _, err := userCommand(t, "rm", userRigMe, "--role", "admin")
	if err == nil {
		t.Fatalf("the caller removed themselves from the admins:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d", ExitCode(err), ExitUserError)
	}
	for _, want := range []string{"remove yourself", "another admin", "project Owner", "nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	r.unchanged(t)
}

// TestUserRmRefusesRemovingYourselfAsLastAdmin: both refusals apply to the
// only admin removing themselves, and the self-removal is the one shown —
// it is the one with the way out in it (somebody else does it), and the count
// of admins is a consequence of the member being the caller, not the reason.
func TestUserRmRefusesRemovingYourselfAsLastAdmin(t *testing.T) {
	r := userRigFor(t, nil, []string{userRigMe})
	out, _, err := userCommand(t, "rm", userRigMe, "--role", "admin")
	if err == nil {
		t.Fatalf("the only admin removed themselves:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d", ExitCode(err), ExitUserError)
	}
	if !strings.Contains(err.Error(), "remove yourself") {
		t.Errorf("the refusal is not the self-removal one: %v", err)
	}
	if strings.Contains(err.Error(), "no admin at all") {
		t.Errorf("the last-admin refusal was the one shown: %v", err)
	}
	r.unchanged(t)
}

// TestUserRmAllowsRemovingAnotherAdmin: removing somebody else is what the
// command is for, and the refusal is the caller's own member alone.
func TestUserRmAllowsRemovingAnotherAdmin(t *testing.T) {
	r := userRigFor(t, nil, []string{userRigMe, "user:person-2@example.com"})
	out, _, err := userCommand(t, "rm", "user:person-2@example.com", "--role", "admin")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, admins := r.lists(t); strings.Join(admins, ",") != userRigMe {
		t.Errorf("admins = %v, want the caller alone", admins)
	}
	if !strings.Contains(out, "no longer an admin") {
		t.Errorf("the command does not say what it did:\n%s", out)
	}
	r.noCloudWrites(t)
}

// TestUserRmSelfMatchIsNormalised: the caller is placed by the same
// normalisation every role check places them with — meMember turns the local
// config's own `user:` into the `user:<address>` the lists hold — so the two
// spellings are one person and the refusal turns on the identity.
func TestUserRmSelfMatchIsNormalised(t *testing.T) {
	if got := meMember("test@example.com"); got != userRigMe {
		t.Fatalf("meMember(%q) = %q, want %q", "test@example.com", got, userRigMe)
	}
	// The same member text is removable from the operators: the refusal is
	// the admins list's, and the identity it turns on is placed on both.
	r := userRigFor(t, []string{userRigMe, "user:person-2@example.com"}, []string{userRigMe, "user:person-2@example.com"})
	out, _, err := userCommand(t, "rm", userRigMe, "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if operators, _ := r.lists(t); strings.Join(operators, ",") != "user:person-2@example.com" {
		t.Errorf("operators = %v, want the caller's member gone", operators)
	}
}

// TestUserRmSelfRefusalWritesNothing: the refusal is made before anything is
// written — the config is byte for byte what it was, both members are still
// listed, no cloud call changes anything and Terraform is read, never applied.
func TestUserRmSelfRefusalWritesNothing(t *testing.T) {
	r := userRigFor(t, nil, []string{userRigMe, "user:person-2@example.com"})
	out, _, err := userCommand(t, "rm", userRigMe, "--role", "admin")
	if err == nil {
		t.Fatalf("the caller removed themselves from the admins:\n%s", out)
	}
	r.unchanged(t)
	if _, admins := r.lists(t); strings.Join(admins, ",") != userRigMe+",user:person-2@example.com" {
		t.Errorf("admins = %v, want both members", admins)
	}
	r.terraformReadsOnly(t)
	r.noCloudWrites(t)
}

// setUser rewrites who the rig's local config says the caller is — its `user:`
// line, which localcfg.Me answers with before it looks at git config user.email
// — and takes the new file as the state a refusal must leave alone.
func (r *userRig) setUser(t *testing.T, user string) {
	t.Helper()
	var out []string
	for _, line := range strings.Split(string(r.configNow(t)), "\n") {
		if strings.HasPrefix(line, "user: ") {
			line = "user: " + user
		}
		out = append(out, line)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Join(out, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	r.before = r.configNow(t)
}

// TestUserRmSelfMatchIgnoresEmailCase: an address's case is not part of who it
// is, and the two spellings the guard compares are written by different hands —
// the config's `user:` (or git config user.email) keeps whatever case its owner
// typed, while the member read back from the installation's own outputs is
// lower-cased. So a caller spelled Person-1@Example.test is the admin the
// list holds as user:person-1@example.test, and removing that member is the
// self-removal the guard refuses rather than a removal that goes through.
func TestUserRmSelfMatchIgnoresEmailCase(t *testing.T) {
	r := userRigFor(t, nil, []string{"user:person-1@example.test", "user:person-2@example.test"})
	r.setUser(t, "Person-1@Example.test")
	out, _, err := userCommand(t, "rm", "user:person-1@example.test", "--role", "admin")
	if err == nil {
		t.Fatalf("the caller removed themselves from the admins:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d", ExitCode(err), ExitUserError)
	}
	if !strings.Contains(err.Error(), "remove yourself") {
		t.Errorf("the refusal is not the self-removal one: %v", err)
	}
	r.unchanged(t)
}

// dropUser rewrites the rig's local config without its user line, which is the
// state a caller whose identity cannot be read is in.
func (r *userRig) dropUser(t *testing.T) {
	t.Helper()
	var kept []string
	for _, line := range strings.Split(string(r.configNow(t)), "\n") {
		if strings.HasPrefix(line, "user:") {
			continue
		}
		kept = append(kept, line)
	}
	if err := os.WriteFile(r.cfg, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestUserRmRefusesWhenCallerIdentityUnreadable: the self-removal guard turns
// on who is running the command, and a caller the local config cannot tell —
// no user, git config user.email answering nothing — is refused rather than
// read as "not the caller". The empty member meMember answers is on no list, so
// reading lc.Me's error that way is what would let an admin remove
// themselves from the list that is who can be told to settle the installation,
// which is the one thing the guard exists to stop.
func TestUserRmRefusesWhenCallerIdentityUnreadable(t *testing.T) {
	r := userRigFor(t, nil, []string{userRigMe, "user:person-2@example.com"})
	// After the rig, whose fake terraform is built by `go build`: a GIT_DIR of
	// this test's would fail its VCS stamping.
	testutil.IsolateGit(t)
	t.Setenv("GIT_DIR", t.TempDir())
	r.dropUser(t)
	before := string(r.configNow(t))
	out, _, err := userCommand(t, "rm", userRigMe, "--role", "admin")
	if err == nil {
		t.Fatalf("an admin removed themselves with the identity unread:\n%s", out)
	}
	for _, want := range []string{"cannot tell whether", "set user in the local config", "git config user.email", "nothing was written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if now := string(r.configNow(t)); now != before {
		t.Errorf("the refused command wrote the config:\n%s", now)
	}
	if _, admins := r.lists(t); strings.Join(admins, ",") != userRigMe+",user:person-2@example.com" {
		t.Errorf("admins = %v, want both members", admins)
	}
	r.noCloudWrites(t)
}

// TestUserLsListsBoth: the listing is this machine's own config, both lists,
// with the addresses escaped the way this program prints a value it did not
// write.
func TestUserLsListsBoth(t *testing.T) {
	r := userRigFor(t,
		[]string{"user:person-1@example.com"},
		[]string{"user:person-2@example.com"})
	out, _, err := userCommand(t, "ls")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"user:person-1@example.com", "user:person-2@example.com", "operators", "admins", initProjectName} {
		if !strings.Contains(out, want) {
			t.Errorf("the listing does not hold %q:\n%s", want, out)
		}
	}
	if p1, p2 := strings.Index(out, "user:person-1@example.com"), strings.Index(out, "user:person-2@example.com"); p1 > p2 {
		t.Errorf("the listing is not the operators and then the admins:\n%s", out)
	}
	js, _, err := userCommand(t, "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc userLsDoc
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatalf("the --json document: %v\n%s", err, js)
	}
	if doc.Project != initProjectName || doc.GCPProject != initProject {
		t.Errorf("the document names %q/%q, want %q/%q", doc.Project, doc.GCPProject, initProjectName, initProject)
	}
	if doc.Version != userListDocVersion {
		t.Errorf("the document is version %d, and the shape it publishes is %d", doc.Version, userListDocVersion)
	}
	if strings.Join(doc.RunOperators, ",") != "user:person-1@example.com" || strings.Join(doc.Admins, ",") != "user:person-2@example.com" {
		t.Errorf("the document lists %v / %v", doc.RunOperators, doc.Admins)
	}
	// The two keys the roles were spelled with before this release are gone,
	// and neither is reused: `launchers` names nothing any more, and `operators`
	// is the key version 1 held the ADMINS under, so the run-starters' list is
	// published as `run_operators` rather than under a name a version-1 reader
	// already reads (CLAUDE.md, "a field never changes meaning").
	if strings.Contains(js, `"launchers"`) || strings.Contains(js, `"operators"`) {
		t.Errorf("the document carries a key version 1 carried:\n%s", js)
	}
	if !strings.Contains(js, `"run_operators"`) || !strings.Contains(js, `"admins"`) {
		t.Errorf("the document does not carry the names it publishes the two lists under:\n%s", js)
	}
	// Neither form reads the cloud or runs Terraform: ls is the two lists the
	// config holds, and nothing else.
	if calls := r.calls(t); len(calls) != 0 {
		t.Errorf("ls ran terraform: %v", calls)
	}
	r.noCloudWrites(t)
	// And an agent's session may read them: the refusal is for the two
	// writing subcommands.
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := userCommand(t, "ls"); err != nil {
		t.Errorf("ls refused in a coding agent's session: %v", err)
	}
}

// TestUserLsRefusesHTTP2Debug: ls is open to a coding agent, and its
// selection can read the runs bucket with the person's credentials, so
// GODEBUG=http2debug is refused before anything is read.
func TestUserLsRefusesHTTP2Debug(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com"}, []string{"user:person-2@example.com"})
	t.Setenv("GODEBUG", "http2debug=2")
	out, _, err := userCommand(t, "ls")
	if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "http2debug") {
		t.Fatalf("ls under GODEBUG=http2debug: %v\n%s", err, out)
	}
	if strings.Contains(out, "person-1") {
		t.Errorf("ls listed members before refusing:\n%s", out)
	}
	r.noCloudWrites(t)
}

// TestUserRefusedInAgentSession: add and rm are run by a person at their own
// terminal (allow_delete.go's rule), so a coding agent's session is refused
// before anything is read and nothing is written.
func TestUserRefusedInAgentSession(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com"}, nil)
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{
		{"add", "user:person-2@example.com", "--role", "operator"},
		{"rm", "user:person-1@example.com", "--role", "operator"},
	} {
		out, _, err := userCommand(t, args...)
		if err == nil {
			t.Fatalf("%v ran in a coding agent's session:\n%s", args, out)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("%v: exit %d, want %d", args, ExitCode(err), ExitUserError)
		}
		if !strings.Contains(err.Error(), initflow.AgentRefusal("CLAUDECODE")) {
			t.Errorf("%v: the refusal is not the one allow-delete prints: %v", args, err)
		}
	}
	r.unchanged(t)
	if calls := r.calls(t); len(calls) != 0 {
		t.Errorf("a refused command read the installation: %v", calls)
	}
}

// TestUserInviteHasNoSecret: the invite is text for a person to paste. It
// carries the project's name, the install line and where the project is
// named; it carries no credential of any kind — no token, key or secret is
// minted, read or printed, and no email is sent.
func TestUserInviteHasNoSecret(t *testing.T) {
	userRigFor(t, nil, nil)
	out, _, err := userCommand(t, "add", "user:person-1@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The invite itself is the text a person pastes, and the words are looked
	// for in it alone: the lines above it name this test's own temporary
	// directory, which carries the test's name.
	at := strings.Index(out, "invite for")
	if at < 0 {
		t.Fatalf("no invite was printed:\n%s", out)
	}
	invite := out[at:]
	for _, material := range []string{"secret", "token", "key", "password", "credential", "oauth", "private", "BEGIN "} {
		if strings.Contains(strings.ToLower(invite), material) {
			t.Errorf("the invite carries %q:\n%s", material, invite)
		}
	}
	for _, material := range []string{"-----BEGIN", "password", "oauth", "token"} {
		if strings.Contains(strings.ToLower(out), material) {
			t.Errorf("the command printed %q:\n%s", material, out)
		}
	}
	for _, want := range []string{
		initProjectName,
		"install: brew install dimipaun/tap/fugaro",
		"the repository's fugaro.yaml names the project; no setup is needed",
		"fugaro update",
		"no email is sent",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the invite does not hold %q:\n%s", want, out)
		}
	}
}

// TestUserInstallLineMatchesREADME: the invite hands a person the command that
// installs fugaro, and the README hands a person the same one. Nothing else
// ties the two copies together (reconciliation item 21 counts them as a drift
// risk), so this does.
func TestUserInstallLineMatchesREADME(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), userInstallLine) {
		t.Errorf("README.md does not carry the invite's install line %q: the invite is a person's first instruction and the README is where they check it", userInstallLine)
	}
}

// TestUserAddIsIdempotent: adding a member the list already holds changes
// nothing — the list is not reordered and no repeat is written — and says so.
func TestUserAddIsIdempotent(t *testing.T) {
	r := userRigFor(t, []string{"user:person-1@example.com", "user:person-2@example.com"}, nil)
	out, _, err := userCommand(t, "add", "user:person-1@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "already an operator") || !strings.Contains(out, "nothing was written") {
		t.Errorf("adding a member who is already listed does not say nothing was written:\n%s", out)
	}
	r.unchanged(t)
	r.noCloudWrites(t)
}

// TestUserRefusesASelectionWithNoFile: the lists live in this machine's own
// project config, and a selection that fell back to the shared one has none
// (a shared config carries no terraform block at all): there is nowhere to
// write, and an empty two lists would be a lie.
func TestUserRefusesASelectionWithNoFile(t *testing.T) {
	lc := &localcfg.Config{Name: initProjectName}
	err := userLocalConfig(localcfg.Selection{Name: initProjectName, From: "shared config"}, lc)
	if err == nil {
		t.Fatal("a selection with no file was answered for")
	}
	if !strings.Contains(err.Error(), "fugaro setup") {
		t.Errorf("the refusal does not name the door that writes one: %v", err)
	}
}

// TestUserAddWritesWithAHeldDefaultProfile: `fugaro user add` reads the
// installation's own outputs before it writes, and that read composes the same
// installation spec the converge does — so it is one of the doors the held
// default profile would otherwise close.
//
// The state is the rig the roles step's own test uses: the installation holds
// the job `fugaro update` wrote for its default profile and this machine's file
// can no longer compose it. The lists this command edits are the local config's
// and no job is planned here, so the hold has nothing to do with what it writes:
// a door that refused would leave an operator unable to name the person who is
// to read the grants the converge goes on applying.
//
// Mutation (run, restore): compose the spec with infra.Installation(lc,
// infra.InstallOptions{}) — userOutputs' own composition before this — and this
// test is red with installOptions' two-GitHub-Apps sentence, which asks for a
// hand edit of fugaro.yaml.
func TestUserAddWritesWithAHeldDefaultProfile(t *testing.T) {
	noAgentSession(t)
	r, _ := heldDefaultProfileRig(t)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "user", "add", "user:ops2@example.com", "--role", "operator")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("the installation's outputs could not be read, so the member was not written: %v\n%s", err, all)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the local config the command wrote does not load: %v\n%s", err, all)
	}
	if !slices.Contains(lc.Terraform.Operators, "user:ops2@example.com") {
		t.Errorf("the file's operators are %v, want the member this command was asked to add:\n%s", lc.Terraform.Operators, all)
	}
	if !strings.Contains(all, "user:ops2@example.com") || !strings.Contains(all, "is in this config") {
		t.Errorf("the command does not say what it did:\n%s", all)
	}
}

// The linked-member refusals (WU10, D2813, R11, R12). This machine's own
// installation-level doors -- add, rm, grant, revoke and offboard, and the
// `--operator/--admin` fold of `fugaro setup|update` -- are the doors of a
// project that is nobody's member. What "linked" is read from, and why this
// side reads the member's own copy of the workspace's list rather than
// Authority.Holds, is stated at user.go's installationMemberLinked.
//
// The mirror is the wu8FakeMemberOps of WU8's own test: C2's MemberOps is a
// contract and the seam (installationMemberOps) is where a test hands its own
// in, so nothing here reaches a cloud, and a case can say WHICH member and
// whether the list was read at all.

// wu10List is this machine's two lists in every case below: one member, on
// both, so a refusal that wrote would be visible in a list the member is
// already on.
var wu10List = []string{"user:person-1@example.com"}

// wu10Seams stands in for the two seams a linked-member case needs: how the
// binary names itself in the sentence (selfCommand, which the released CLI
// resolves from argv) and the member writer the mirror is read through. Both
// are restored when the test ends.
func wu10Seams(t *testing.T, ops workspace.MemberOps) {
	t.Helper()
	oldSelf, oldOps := selfCommand, installationMemberOps
	selfCommand = func() string { return "fugaro" }
	installationMemberOps = func(*localcfg.Config) workspace.MemberOps { return ops }
	t.Cleanup(func() {
		selfCommand, installationMemberOps = oldSelf, oldOps
	})
}

// wu10MemberRig is this machine as a MEMBER of workspace-alpha: the membership
// half `fugaro workspace project link` writes on the member owner's own machine
// (the workspace key and the four values of its pin), which is what makes the
// installation-level commands ask whether the workspace holds this project.
func wu10MemberRig(t *testing.T, ops workspace.MemberOps) *userRig {
	t.Helper()
	r := userRigFor(t, wu10List, wu10List)
	r.appendConfig(t, wu18Pin("workspace-alpha", "ws-project-alpha"))
	// The file is what a refused command must leave alone, and it has just
	// changed: userRigFor took its copy before the pin was appended.
	r.before = r.configNow(t)
	wu10Seams(t, ops)
	return r
}

// wu10LinkedMirror is the entry every linked-member case mirrors into the
// member's own database: a person the workspace admitted.
func wu10LinkedMirror(t *testing.T) []workspace.MirrorEntry {
	t.Helper()
	return []workspace.MirrorEntry{{Address: "person-1@example.com", Kind: workspace.KindHuman}}
}

// TestUserCommandsRefuseOnALinkedMember: on a linked member (R11: the
// membership half in this machine's config and the workspace's member list in
// this project's own database) every installation-level door refuses with a
// user error, names the workspace command that replaces it, and writes nothing
// -- not the file, and not a grant (D2813, R11, R12).
func TestUserCommandsRefuseOnALinkedMember(t *testing.T) {
	for _, tc := range []struct {
		name string
		door string
		args []string
	}{
		{"add", "fugaro workspace user add", []string{"add", "user:person-2@example.com", "--role", "operator"}},
		{"rm", "fugaro workspace user rm", []string{"rm", "user:person-1@example.com", "--role", "operator"}},
		{"grant", "fugaro workspace user grant", []string{"grant", "user:person-2@example.com", "--role", "operator", "--scope", "project"}},
		{"revoke", "fugaro workspace user revoke", []string{"revoke", "user:person-1@example.com", "--role", "operator", "--scope", "project"}},
		{"offboard", "fugaro workspace user rm", []string{"offboard", "person-1@example.com"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := wu10MemberRig(t, wu8Rig(t, wu10LinkedMirror(t)))
			out, errOut, err := userCommand(t, tc.args...)
			all := out + errOut
			if err == nil {
				t.Fatalf("fugaro user %s wrote on a linked member:\n%s", tc.name, all)
			}
			if code := exitCode(t, err); code != ExitUserError {
				t.Errorf("the refusal exits %d, want %d (a user error, not a remote failure)", code, ExitUserError)
			}
			text := ErrorText(err)
			for _, w := range []string{
				tc.door,
				"linked member of workspace workspace-alpha",
				"D2813",
				// D2822's lockout, named: this member's own unlink drops the
				// authority and leaves the mirror, so the door keeps refusing
				// until the workspace detaches the project -- and a refusal that
				// named only a workspace door that refuses in turn would leave
				// the person with no door at all.
				"fugaro workspace project rm",
				"D2822",
			} {
				if !strings.Contains(text, w) {
					t.Errorf("the refusal does not say %q:\n%s", w, text)
				}
			}
			// The refusal is a refusal and not a description of work half done:
			// the two lists are byte for byte what they were.
			r.unchanged(t)
		})
	}
}

// TestUserCommandsRefuseWhenTheMirrorIsUnreadable: the read that decides
// whether this project is a linked member is what the doors above are refused
// on, so a member whose own database will not answer is refused too — a remote
// failure naming the member list that could not be read, and no door left open
// (WU10, D2813, R11). Failing open here would hand a linked member's
// `user add|rm|grant|revoke|offboard` back for the length of a database hiccup,
// which is exactly the door the member's own copy of the list exists to close.
func TestUserCommandsRefuseWhenTheMirrorIsUnreadable(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"add", []string{"add", "user:person-2@example.com", "--role", "operator"}},
		{"rm", []string{"rm", "user:person-1@example.com", "--role", "operator"}},
		{"grant", []string{"grant", "user:person-2@example.com", "--role", "operator", "--scope", "project"}},
		{"revoke", []string{"revoke", "user:person-1@example.com", "--role", "operator", "--scope", "project"}},
		{"offboard", []string{"offboard", "person-1@example.com"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := wu8Rig(t, wu10LinkedMirror(t))
			ops.mirrorErr = rtdb.ErrPermission
			r := wu10MemberRig(t, ops)
			out, errOut, err := userCommand(t, tc.args...)
			all := out + errOut
			if err == nil {
				t.Fatalf("fugaro user %s ran with the member's list unreadable:\n%s", tc.name, all)
			}
			if code := exitCode(t, err); code != ExitRemoteError {
				t.Errorf("the refusal exits %d, want %d: the read failed, and that is not the person's to fix", code, ExitRemoteError)
			}
			for _, w := range []string{workspace.PathMemberMirror, "could not be read"} {
				if !strings.Contains(ErrorText(err), w) {
					t.Errorf("the refusal does not say %q:\n%s", w, ErrorText(err))
				}
			}
			r.unchanged(t)
		})
	}
}

// TestMemberRosterHintsNameTheWorkspaceDoor: the two hints a MEMBER's roster
// can reach — the refusal that would leave it with no project admin, and the
// refusal of a write that member's own database did not allow — name the
// workspace command that writes the member's record, and name no
// installation-level door: `fugaro update --budget-admin` and
// `fugaro update --admin` are doors a linked member refuses, so pointing at one
// there would point at a refusal (WU10, D2813, R12). Both sentences are read
// through `fugaro workspace user`, whose own tests (WU8's) judge what it writes
// and not what it says.
func TestMemberRosterHintsNameTheWorkspaceDoor(t *testing.T) {
	// The member's roster with one project admin, the caller being them: the
	// revoke is judged over the document that would be written (F17.2).
	t.Run("the roster's last project admin", func(t *testing.T) {
		ops := wu8Rig(t, []workspace.MirrorEntry{wu8Person(wu8Alice)},
			wu8Stored(t, wu8Alice, accesslib.RoleAdmin, "project"))
		all, err := wu8Run(t, ops, wu8As(t, wu8Alice), "revoke", wu8Alice, wu8Member, "admin")
		if err == nil {
			t.Fatalf("the member's last project admin revoked their own pair:\n%s", all)
		}
		memberRosterHint(t, all, "would hold no admin at project scope")
	})
	t.Run("a write the member's database refused", func(t *testing.T) {
		ops := wu8Rig(t, []workspace.MirrorEntry{wu8Person(wu8Alice)})
		ops.writeErr = rtdb.ErrPermission
		all, err := wu8Run(t, ops, wu8Caller, "grant", wu8Alice, wu8Member, "operator")
		if err == nil {
			t.Fatalf("a write the member's database refused was reported as landed:\n%s", all)
		}
		memberRosterHint(t, all, "roles/firebasedatabase.admin")
	})
}

// memberRosterHint is what both of those sentences owe the person reading them:
// the rule they met (also), the workspace door, and no installation-level door
// as the remedy.
func memberRosterHint(t *testing.T, all, also string) {
	t.Helper()
	for _, w := range []string{also, installationMemberDoor("grant")} {
		if !strings.Contains(all, w) {
			t.Errorf("the refusal does not say %q:\n%s", w, all)
		}
	}
	for _, w := range []string{"--budget-admin", "update --admin"} {
		if strings.Contains(all, w) {
			t.Errorf("the refusal hands the person the installation-level door %q:\n%s", w, all)
		}
	}
}

// TestUserCommandsUnchangedOnAnUnlinkedMember: a member the workspace has not
// mirrored into is not a linked one, and its installation-level doors are
// exactly what they were (D2819's opt-in, R11). The mirror is still READ -- the
// answer is "no list there" and not "do not ask" -- and the write lands.
func TestUserCommandsUnchangedOnAnUnlinkedMember(t *testing.T) {
	ops := wu8Unlinked(t)
	r := wu10MemberRig(t, ops)
	out, _, err := userCommand(t, "add", "user:person-2@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("a member that is not linked refused its own door: %v\n%s", err, out)
	}
	operators, _ := r.lists(t)
	if !slices.Contains(operators, "user:person-2@example.com") {
		t.Errorf("the member was not written: operators are %v", operators)
	}
	if strings.Contains(out, "workspace user") {
		t.Errorf("the command pointed at the workspace on a member that is not linked:\n%s", out)
	}
	if len(ops.mirrorReads) == 0 {
		t.Errorf("the member's list was not read: whether a member is linked is what the read answers")
	}
}

// TestUserCommandsUnchangedOutsideWorkspace: a project whose config carries no
// membership half is not a member at all, so the doors are unchanged AND the
// member list is never read -- no cloud call, and no seam consulted, for a
// project the workspace has nothing to do with.
func TestUserCommandsUnchangedOutsideWorkspace(t *testing.T) {
	r := userRigFor(t, wu10List, wu10List)
	ops := wu8Unlinked(t)
	wu10Seams(t, ops)
	out, _, err := userCommand(t, "add", "user:person-2@example.com", "--role", "operator")
	if err != nil {
		t.Fatalf("a project that is no workspace member refused its own door: %v\n%s", err, out)
	}
	operators, _ := r.lists(t)
	if !slices.Contains(operators, "user:person-2@example.com") {
		t.Errorf("the member was not written: operators are %v", operators)
	}
	if reads := ops.mirrorReads; len(reads) != 0 {
		t.Errorf("a project outside a workspace read a member list: %v", reads)
	}
}

// TestOperatorFlagFoldRefusedOnALinkedMember: `fugaro update --operator` (the
// fold the roles step makes into the roster, R12) refuses on a linked member
// before anything is read, with a user error naming `fugaro workspace user
// grant`; and on a member that is not linked the same run is not refused for
// that reason, which is the "nothing changes" half of the task.
func TestOperatorFlagFoldRefusedOnALinkedMember(t *testing.T) {
	t.Run("linked", func(t *testing.T) {
		r, _ := accessRig(t, wu10List, wu10List, wu10List, wu10List)
		r.appendConfig(t, wu18Pin("workspace-alpha", "ws-project-alpha"))
		wu10Seams(t, wu8Rig(t, wu10LinkedMirror(t)))
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, "", "update", "--operator", "user:person-2@example.com")
		all := accessOut(out, errOut, err)
		if err == nil {
			t.Fatalf("a linked member folded --operator into its own roster:\n%s", all)
		}
		if code := exitCode(t, err); code != ExitUserError {
			t.Errorf("the refusal exits %d, want %d (a user error)", code, ExitUserError)
		}
		for _, w := range []string{"fugaro workspace user grant", "linked member of workspace workspace-alpha"} {
			if !strings.Contains(ErrorText(err), w) {
				t.Errorf("the refusal does not say %q:\n%s", w, all)
			}
		}
	})
	t.Run("not linked", func(t *testing.T) {
		r, _ := accessRig(t, wu10List, wu10List, wu10List, wu10List)
		r.appendConfig(t, wu18Pin("workspace-alpha", "ws-project-alpha"))
		wu10Seams(t, wu8Unlinked(t))
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, "", "update", "--operator", "user:person-2@example.com")
		all := accessOut(out, errOut, err)
		if err != nil && strings.Contains(ErrorText(err), "linked member") {
			t.Errorf("a member that is not linked refused the fold as a linked one:\n%s", all)
		}
	})
}

// TestWorkspaceUserRmStillOffboards: WU10 refuses the installation-level doors
// on a linked member, and `fugaro workspace user rm` is untouched by that -- it
// still offboards through WU9's core, dropping the person's grants from every
// member the workspace holds (D2802, D2813, WU9).
func TestWorkspaceUserRmStillOffboards(t *testing.T) {
	w := wu7Admin(t, workspace.Roster{
		People: []workspace.Person{
			{Address: "ada@example.com", Kind: workspace.KindHuman},
			{Address: "founder@example.com", Kind: workspace.KindHuman},
		},
		Admins:  []string{"founder@example.com"},
		Domains: []string{"example.com"},
	})
	w.linked = []workspace.MemberTarget{{Project: "aurora"}}
	w.members.grants["aurora"] = []accesslib.Grant{
		{User: "user:ada@example.com", Role: accesslib.RoleOperator, Scope: accesslib.Scope{Kind: accesslib.ScopeProject}},
	}
	w.must("workspace", "user", "rm", "ada@example.com", "--workspace", "workspace-alpha")
	if got := strings.Join(w.members.offboarded, "|"); got != "aurora ada@example.com" {
		t.Errorf("the members offboarded are %q, want the person taken off aurora", got)
	}
	for _, g := range w.members.grantsOf("aurora") {
		if g.User == "user:ada@example.com" {
			t.Errorf("aurora still holds a grant for ada@example.com: %+v", g)
		}
	}
	if w.hasPerson("ada@example.com") {
		t.Error("the workspace roster still names the person taken off it")
	}
}
