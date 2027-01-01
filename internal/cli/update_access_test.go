package cli

//fugaro:labels update

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// update_access_test.go is the roles step of the converge (update_access.go,
// RS3): what `fugaro update` makes of an installation whose roles are still the
// version-1 member lists, what it does with the member forms a grant cannot
// hold, and where the lists its own apply carries are read.

// accessRig is an installation at the previous shape: a version-1 local config
// carrying the two lists under the old keys, and the installation's own outputs
// carrying them under Terraform's names (which never change, D1589) — the two
// agreeing unless a test wants them not to. The grants node is absent.
func accessRig(t *testing.T, localOperators, localAdmins, installedOperators, installedAdmins []string) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := updateBudgetRig(t)
	r.appendConfig(t, "terraform:\n  launchers: "+yamlList(localOperators)+"\n  operators: "+yamlList(localAdmins)+"\n")
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": installedOperators, "operators": installedAdmins})}
	// The installation's state, so its outputs can be read at all: terraform
	// state rm leaves the outputs behind, so the outputs alone do not say the
	// installation is there (installationOutputs).
	r.script["show -json"] = map[string]any{"stdout": userStateJSON}
	r.save(t)
	return r, db
}

// accessOut is a run's whole account: its two streams, and the error's own
// text when there is one. ErrorText of a nil error is not an empty string, it
// is a panic, and three of the runs below are the ones that must not fail.
func accessOut(out, errOut string, err error) string {
	if err == nil {
		return out + errOut
	}
	return out + errOut + ErrorText(err)
}

// accessNode is the grants node as the fake database holds it, Found included:
// a node no writer made is what Found false says, and a node the migration
// derived no grant for is not written at all.
func accessNode(t *testing.T, db *gcpfake.RTDB) accesslib.Node {
	t.Helper()
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	node, err := accesslib.Read(t.Context(), cl)
	if err != nil {
		t.Fatal(err)
	}
	return node
}

// accessGrants is the grants node as the fake database holds it.
func accessGrants(t *testing.T, db *gcpfake.RTDB) []accesslib.Grant {
	t.Helper()
	return accessNode(t, db).Grants
}

// grantLines renders grants the way the migration's own sentence does, sorted,
// so a roster can be compared as the one line an operator reads.
func grantLines(grants []accesslib.Grant) []string {
	out := make([]string, 0, len(grants))
	for _, g := range grants {
		out = append(out, g.User+" ("+string(g.Role)+")")
	}
	slices.Sort(out)
	return out
}

// TestUpdateMigratesListsToAccessNode: one `fugaro update` of an installation
// at the previous shape — the two member lists in the version-1 local config
// and in the installation's own outputs, and no grants node — writes the node
// holding the roles and retires the old keys (D1581). The roster the node is
// written from is the INSTALLATION's, and a copy on this machine that disagrees
// with it is said out loud rather than obeyed (accessStale): the migration is
// the one step `fugaro update` may not refuse, because the refusal's own way
// out is the command being refused, and the installation's roster is what the
// apply carries either way.
func TestUpdateMigratesListsToAccessNode(t *testing.T) {
	screenOnly(t)
	operators := []string{"user:ops@example.com"}
	admins := []string{"user:root@example.com"}
	for _, tc := range []struct {
		name  string
		local []string
		stale bool
	}{
		{"this machine's copy agrees", operators, false},
		{"this machine's copy disagrees", []string{"user:gone@example.com"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, db := accessRig(t, tc.local, admins, operators, admins)
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "update")
			all := accessOut(out, errOut, err)
			if err != nil {
				t.Fatalf("one fugaro update did not converge an installation at the previous shape: %v\n%s", err, all)
			}
			want := []string{"user:ops@example.com (operator)", "user:root@example.com (admin)"}
			if got := grantLines(accessGrants(t, db)); !slices.Equal(got, want) {
				t.Errorf("the grants node holds %v, want %v:\n%s", got, want, all)
			}
			if !strings.Contains(out, "migrated the member lists into the grants node") {
				t.Errorf("the run does not say it migrated the roles, which is a rewrite of who may do what:\n%s", all)
			}
			if got := strings.Contains(out, "is not what the installation outputs list"); got != tc.stale {
				t.Errorf("the drift warning is %v, want %v:\n%s", got, tc.stale, all)
			}
			// The old keys retire, and the lists follow the node: the machine's
			// own copy of the launcher list is not what lands here.
			lc, err := localcfg.Load(r.cfg)
			if err != nil {
				t.Fatalf("the local config the run wrote does not load: %v\n%s", err, all)
			}
			if lc.Version != localcfg.ConfigVersion {
				t.Errorf("the local config is version %d, want %d: the version-1 keys are what the migration retires", lc.Version, localcfg.ConfigVersion)
			}
			// The operator list is every project-scope grant: an admin operates
			// too (the module's launchers_only, iam.tf:274).
			if got, want := lc.Terraform.Operators, []string{"user:ops@example.com", "user:root@example.com"}; !slices.Equal(got, want) {
				t.Errorf("the local config's operators are %v, want %v:\n%s", got, want, all)
			}
			if got := lc.Terraform.Admins; !slices.Equal(got, admins) {
				t.Errorf("the local config's admins are %v, want %v:\n%s", got, admins, all)
			}
			if b, err := os.ReadFile(r.cfg); err == nil && strings.Contains(string(b), "launchers:") {
				t.Errorf("the retired key is still in the local config:\n%s", b)
			}
			// The installation's own variables keep their names and take the
			// roles' lists (D1589): a pure rename of the file, not of the module.
			v := r.tfvars(t)
			if got, want := members(v["launchers"]), []string{"user:ops@example.com", "user:root@example.com"}; !slices.Equal(got, want) {
				t.Errorf("the plan's launchers are %v, want %v:\n%s", got, want, all)
			}
			if got := members(v["operators"]); !slices.Equal(got, admins) {
				t.Errorf("the plan's operators are %v, want %v:\n%s", got, admins, all)
			}
		})
	}
}

// TestUpdateKeepsTheInstallationSpellingOfAMixedCaseDomain: the grants node
// holds a member canonically (accesslib.Member folds the domain, and the node's
// reader refuses any other spelling) while the IAM lists are Terraform's keys,
// so a converge that applied the node's spelling would destroy the grant the
// installation holds and create another in its place — a replace tf.Guard
// refuses, which is `fugaro update` stopping until someone names the address to
// --allow-delete, for a difference nobody made. The lists this run applies are
// spelled the way the installation already spells the person, and the node's
// spelling is only what a member no list here names takes.
//
// The announcement reads the same lists, so the respelled member would also be
// a member the review screen does not list: the plan granting them would name
// itself in the step's banner and a managed project's gate would refuse it.
//
// Mutation (the node's spelling handed to the lists, as it was): the plan's
// launchers and the local config carry `user:A@example.com`, and the banner
// fires.
func TestUpdateKeepsTheInstallationSpellingOfAMixedCaseDomain(t *testing.T) {
	spelled := "user:A@Example.com"
	r, db := accessRig(t, []string{spelled}, nil, []string{spelled}, nil)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("one fugaro update did not converge an installation whose member is spelled with a mixed-case domain: %v\n%s", err, all)
	}
	// The node holds the canonical member: the fold is what makes one person
	// one grant, whatever a list spells them.
	if got, want := grantLines(accessGrants(t, db)), []string{"user:A@example.com (operator)"}; !slices.Equal(got, want) {
		t.Errorf("the grants node holds %v, want %v:\n%s", got, want, all)
	}
	if got, want := members(r.tfvars(t)["launchers"]), []string{spelled}; !slices.Equal(got, want) {
		t.Errorf("the plan's launchers are %v, want the spelling the installation holds (%v): a member respelled is one grant destroyed and another created, which the plan's own guard refuses\n%s", got, want, all)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the local config the run wrote does not load: %v\n%s", err, all)
	}
	if got, want := lc.Terraform.Operators, []string{spelled}; !slices.Equal(got, want) {
		t.Errorf("the local config's operators are %v, want %v:\n%s", got, want, all)
	}
	if strings.Contains(all, "which the review did not announce") {
		t.Errorf("the member the installation has always held is named as one the review did not announce, so the screen drops a member the plan grants:\n%s", all)
	}
}

// TestAnAgentSessionWritesNoGrantsNode: the roles step runs before the loop's
// first confirmation (init_stages.go's converge calls syncAccess), so a
// migration written there would be a cloud write of a converge that no
// confirmation stands in front of — and a coding agent's session writes nothing.
// On an installation that is not managed the run stops at the door (T3,
// D1541) before the step is reached at all, so the node is left absent, the
// run answers with the door's refusal instead of the migration's line, and the
// installation is left for the person's next `fugaro update`. A project the
// managed gate admits is the one session that applies, and there the migration
// lands (TestAManagedSessionMigratesTheNode).
//
// Mutation (the migration's write in the step, as it was): the node is there
// when the session stops, and this fails.
func TestAnAgentSessionWritesNoGrantsNode(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	admins := []string{"user:root@example.com"}
	r, db := accessRig(t, operators, admins, operators, admins)
	// The rig's own default is a managed installation (newInitRig), and this
	// test is the other side of the boundary: the project's own half of the
	// fact is taken back out, so the run is one the door refuses.
	r.removeManagedInstallation(t)
	t.Setenv(agentMarkers[0], "1")
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if got := db.Value(accesslib.PathNode); got != nil {
		t.Errorf("a coding agent's session migrated the roles into the grants node: %v\n%s", got, all)
	}
	if err == nil {
		t.Fatalf("the roles step wrote nothing and still reported a converged run:\n%s", all)
	}
	if !strings.Contains(all, initProject+" is not managed") || !strings.Contains(all, managedFlagCommand()) {
		t.Errorf("the refusal is not the door's own:\n%s", all)
	}
	if strings.Contains(all, "migrated the member lists into the grants node") {
		t.Errorf("the run says it migrated a node it never wrote:\n%s", all)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("terraform applied %d time(s) in an agent session: %q", n, r.calls(t))
	}
}

// TestAManagedSessionMigratesTheNode: the managed gate stands in for the
// confirmations of the run it admits (D1016), so a coding agent's session on a
// managed project IS the run that converges the installation — the installation
// stage applies, and the roles step's migration lands with it, exactly as the
// steps beside it do (update.go's writeAdminList, update_managed.go's
// gateLeavesTheIAMCall). The world is the first `fugaro update` after this
// release against a managed installation whose node is still absent, which is
// where a refusal of the session would leave the roles unmigrated until a
// person ran the door by hand, and would stop the installation stage — and
// every stage after it — over a write the gate admitted.
//
// Mutation (the refusal this landing used to carry, refuseAgentAccess): the
// node is left absent, the installation stage is left for the user, and this
// fails.
func TestAManagedSessionMigratesTheNode(t *testing.T) {
	screenOnly(t)
	operators := []string{"user:ops@example.com"}
	admins := []string{"user:root@example.com"}
	r, db := accessRig(t, operators, admins, operators, admins)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	// The installation has work to do, so the gate has a plan to admit and the
	// step applies: the run's own confirmation is the one the gate stands in
	// for, and an apply is what puts the local config's write out of the
	// confirmations of a run that applied nothing (writeLocalConfig).
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	t.Setenv(agentMarkers[0], "1")
	got, _ := updateRun(t, r, "update")
	want := []string{"user:ops@example.com (operator)", "user:root@example.com (admin)"}
	if have := grantLines(accessGrants(t, db)); !slices.Equal(have, want) {
		t.Errorf("a managed session's migration did not land: the grants node holds %v, want %v:\n%s", have, want, got)
	}
	if !strings.Contains(got, "migrated the member lists into the grants node") {
		t.Errorf("the run does not say it migrated the roles, which is what the next converge derives from:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n == 0 {
		t.Errorf("the gate admitted the plan and the installation applied nothing:\n%s", got)
	}
	// A stage that applied prints no left-for-you, and the refusal this landing
	// used to carry is the session's own: it would show exactly here, on the
	// installation stage, in a run the gate admitted.
	if strings.Contains(got, "left for you ("+initflow.Installation+", ") {
		t.Errorf("the installation stage was left for the user on a managed project the gate admitted:\n%s", got)
	}
}

// TestADeclinedRunMigratesNoNode: the migration is the other write the roles
// step computes and the installation root lands (landSeed), and it belongs to
// the run's apply for the same reason the flags' fold does — a run whose
// confirmation is declined has changed nothing, so an installation at the
// previous shape whose plan the user declined keeps its roles in the file and
// its node absent, and the next `fugaro update` migrates it.
//
// Mutation (the migration's write in the step, as it was): the node is written
// before the confirmation and this fails.
func TestADeclinedRunMigratesNoNode(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	admins := []string{"user:root@example.com"}
	r, db := accessRig(t, operators, admins, operators, admins)
	// The plan has changes, so the run reaches its confirmation instead of
	// reporting an installation that already matches.
	updating(t, r)
	// --ask: a managed project's gate answers the ordinary steps for a session nobody is at (#4170); the declined confirmation this pins is the owner's asked one, with no terminal to answer it.
	out, errOut, err := executeStdin(t, "", "update", "--ask")
	all := accessOut(out, errOut, err)
	if err == nil || !(strings.Contains(all, "real terminal") || strings.Contains(all, "no terminal on its input")) {
		t.Fatalf("a run whose confirmation was not given did not stop: %v\n%s", err, all)
	}
	if calls := subcommands(r.calls(t)); slices.Contains(calls, "apply") {
		t.Errorf("a declined run applied the installation: %q\n%s", calls, all)
	}
	if got := db.Value(accesslib.PathNode); got != nil {
		t.Errorf("a declined run migrated the installation's roles into the grants node: %v\n%s", got, all)
	}
	if strings.Contains(all, "migrated the member lists into the grants node") {
		t.Errorf("the run says it migrated a node it never wrote:\n%s", all)
	}
}

// TestANamedListIsKeptOnAnEmptiedRoster: the last grant was revoked, so the node
// is absent and marked. A list named then is the whole roster, and it is written:
// otherwise this run grants the IAM and the next plain update takes it away.
func TestANamedListIsKeptOnAnEmptiedRoster(t *testing.T) {
	noAgentSession(t)
	r, db := accessRig(t, nil, nil, nil, nil)
	db.Set(accesslib.PathMigrated, true)
	fakeTerminal(t)
	for _, args := range [][]string{{"update", "--admin", "user:new@example.com"}, {"update"}} {
		out, errOut, err := executeStdin(t, "", args...)
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("fugaro %v: %v\n%s", args, err, all)
		}
		if named := len(args) > 1; strings.Contains(all, "recorded this run's --operator/--admin lists") != named {
			t.Errorf("fugaro %v: says the lists were recorded: %v, want %v", args, !named, named)
		}
		if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:new@example.com (admin)"}) {
			t.Errorf("after fugaro %v the node holds %v, want the admin the first run named", args, got)
		}
		if got := members(r.tfvars(t)["operators"]); !slices.Equal(got, []string{"user:new@example.com"}) {
			t.Errorf("after fugaro %v the plan's admins are %v, want the admin the first run named", args, got)
		}
	}
}

// TestARevokedMemberNamedAgainIsKept: the last converge applied these very
// lists, so the installation root is not planned at all, and the member the node
// lost since is written back to it all the same.
func TestARevokedMemberNamedAgainIsKept(t *testing.T) {
	ops, root := projectGrant("user:ops@example.com", accesslib.RoleOperator), projectGrant("user:root@example.com", accesslib.RoleAdmin)
	for name, c := range map[string]struct {
		had, left []accesslib.Grant
		args      []string
	}{
		"the only grant": {had: []accesslib.Grant{root}, args: []string{"--admin", root.User}},
		"one of two":     {had: []accesslib.Grant{ops, root}, left: []accesslib.Grant{root}, args: []string{"--operator", ops.User, "--operator", root.User}},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			r, db := accessRig(t, nil, nil, nil, nil)
			r.installationState(t)
			db.Set(accesslib.PathNode, accessNodeDoc(c.had...))
			fakeTerminal(t)
			run := func(args ...string) {
				t.Helper()
				if out, errOut, err := executeStdin(t, "", append([]string{"update"}, args...)...); err != nil {
					t.Fatalf("fugaro update %v: %v\n%s", args, err, accessOut(out, errOut, err))
				}
			}
			run()
			run()
			if c.left == nil {
				db.Set(accesslib.PathNode, nil)
				db.Set(accesslib.PathMigrated, true)
			} else {
				db.Set(accesslib.PathNode, accessNodeDoc(c.left...))
			}
			plans := len(r.ran(t, "plan"))
			run(c.args...)
			if got := len(r.ran(t, "plan")); got != plans {
				t.Fatalf("the root was planned (%d plans, had %d), so this is not the skipped root the test is about", got, plans)
			}
			if got, want := grantLines(accessGrants(t, db)), grantLines(c.had); !slices.Equal(got, want) {
				t.Errorf("the node holds %v, want %v: the member named again was not recorded", got, want)
			}
		})
	}
}

// TestAnUnwritableEmptiedRosterStopsTheRun: the same run without the database
// write applies nothing, as it does where the node is present.
func TestAnUnwritableEmptiedRosterStopsTheRun(t *testing.T) {
	noAgentSession(t)
	r, db := accessRig(t, nil, nil, nil, nil)
	updating(t, r)
	db.Set(accesslib.PathMigrated, true)
	db.Deny(accesslib.PathNode)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--admin", "user:new@example.com")
	all := accessOut(out, errOut, err)
	if err == nil || !strings.Contains(ErrorText(err), "the grants node cannot be written with your credentials") {
		t.Fatalf("a list that could not be recorded did not stop the run: %v\n%s", err, all)
	}
	if calls := subcommands(r.calls(t)); slices.Contains(calls, "apply") {
		t.Errorf("the run applied a role it could not record: %q", calls)
	}
}

// TestANamedListIsNotTheRosterOfAnUnmigratedInstallation: an absent node with no
// marker is an installation whose members are in no node yet. One written from
// the flag alone would revoke all of them on the next update.
func TestANamedListIsNotTheRosterOfAnUnmigratedInstallation(t *testing.T) {
	_, db := accessRig(t, nil, nil, nil, nil)
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	e := &initEngine{accessDB: cl, r: &initRun{o: &initOptions{admins: []string{"user:new@example.com"}, adminsChanged: true}}}
	if err := e.landFlagLists(t.Context()); err != nil {
		t.Fatal(err)
	}
	if v := db.Value(accesslib.PathNode); v != nil {
		t.Errorf("the flag was written as the whole roster of an unmigrated installation: %v", v)
	}
	db.DenyRead(accesslib.PathMigrated)
	if err := e.landFlagLists(t.Context()); err == nil {
		t.Error("a marker that cannot be read was taken for an answer")
	}
}

// TestAShortListWithNoBackendSaysWhomItDrops: with no node the flags replace the
// file's lists directly, and the names it prints are escaped.
func TestAShortListWithNoBackendSaysWhomItDrops(t *testing.T) {
	noAgentSession(t)
	var out strings.Builder
	e := &initEngine{
		old: []byte("version: 1\n"),
		lc:  &localcfg.Config{Terraform: localcfg.Terraform{Admins: []string{"group:eng\x1b[31m@example.com"}}},
		r:   &initRun{w: &out, o: &initOptions{admins: []string{"user:new@example.com"}, adminsChanged: true}},
	}
	if err := e.syncAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "leave out group:eng") || !strings.Contains(got, "as admin") || strings.Contains(got, "\x1b") {
		t.Errorf("the run does not name the dropped group, escaped: %q", got)
	}
}

// TestAShortListNamesThoseThisMachineDoesNotKnow: someone granted elsewhere is
// only in the node, a group added elsewhere only in the installation's outputs,
// and someone revoked elsewhere is only on this machine. The last was not left
// out by this run, and is not said to be.
func TestAShortListNamesThoseThisMachineDoesNotKnow(t *testing.T) {
	noAgentSession(t)
	const group = "group:new@example.com"
	_, db := accessRig(t, nil, []string{"user:root@example.com", "user:revoked@example.com"}, nil, []string{"user:root@example.com", group})
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:root@example.com", accesslib.RoleAdmin), projectGrant("user:granted@example.com", accesslib.RoleAdmin)))
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--admin", "user:root@example.com")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatal(all)
	}
	for _, w := range []string{
		"leave out " + group + ", user:granted@example.com as admin",
		"the roster lacks user:revoked@example.com as admin",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("the run does not say %q:\n%s", w, all)
		}
	}
	if strings.Contains(all, "leave out user:revoked") || strings.Contains(all, "lacks user:granted") {
		t.Errorf("the run gives the wrong cause:\n%s", all)
	}
}

// TestAFirstNamedPersonRevokedMidRunStaysRevoked: the run that records a
// group-only installation's marker lands its flag too, and a revoke before the
// root's next entry stands.
func TestAFirstNamedPersonRevokedMidRunStaysRevoked(t *testing.T) {
	const group, person = "group:eng@example.com", "user:new@example.com"
	r, db := accessRig(t, []string{group}, []string{group}, []string{group}, []string{group})
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, admins: []string{person, group}, adminsChanged: true})
	for _, step := range []func(context.Context) error{e.syncAccess, e.landFlagLists} {
		if err := step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{person + " (admin)"}) {
		t.Fatalf("the node holds %v, want the person named", got)
	}
	db.Set(accesslib.PathNode, nil)
	if _, admins, _, ok, err := e.deriveAccessAgain(t.Context()); err != nil || !ok || !slices.Equal(admins, []string{group}) {
		t.Errorf("the next entry applies %v (%v, %v), want the group alone", admins, ok, err)
	}
}

// TestARunWithNoRosterKeepsItsLists: a run that derived from no node, because
// the outputs could not be read, does not start to when the marker appears.
func TestARunWithNoRosterKeepsItsLists(t *testing.T) {
	r, db := accessRig(t, nil, nil, nil, nil)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	e.accessDB = cl
	db.Set(accesslib.PathMigrated, true)
	if _, _, _, ok, err := e.deriveAccessAgain(t.Context()); ok || err != nil {
		t.Errorf("the run took an empty roster for its lists: %v, %v", ok, err)
	}
}

// TestAGrantMadeBeforeTheListLandsIsNamed: the flags replace whoever was granted
// after the root read the node, and the run says so.
func TestAGrantMadeBeforeTheListLandsIsNamed(t *testing.T) {
	root := projectGrant("user:root@example.com", accesslib.RoleAdmin)
	r, db := accessRig(t, nil, []string{root.User}, nil, []string{root.User})
	db.Set(accesslib.PathNode, accessNodeDoc(root))
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, admins: []string{root.User}, adminsChanged: true})
	out := &syncBuf{}
	e.r.w = out
	if err := e.syncAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.Set(accesslib.PathNode, accessNodeDoc(root, projectGrant("user:late@example.com", accesslib.RoleAdmin), projectGrant("user:ops@example.com", accesslib.RoleOperator)))
	if err := e.landFlagLists(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "leave out user:late@example.com as admin") || strings.Contains(got, "user:ops@example.com") {
		t.Errorf("the run does not name exactly the person its list replaced:\n%s", got)
	}
}

// TestAListWithNoRosterNamesInstalledGroups: with no roster to derive from the
// outputs are read all the same, for the group only the installation holds.
func TestAListWithNoRosterNamesInstalledGroups(t *testing.T) {
	const group = "group:eng@example.com"
	for name, unset := range map[string]func(*initEngine){
		"plan only":   func(e *initEngine) { e.r.o.planOnly = true },
		"no backend":  func(e *initEngine) { e.lc.Budget = nil },
		"not adopted": nil,
	} {
		t.Run(name, func(t *testing.T) {
			r, db := accessRig(t, nil, nil, nil, []string{group})
			e := rigEngine(t, r, &initOptions{door: updateDoor.name, admins: []string{"user:new@example.com"}, adminsChanged: true})
			if unset != nil {
				unset(e)
			} else {
				e.lc.Budget.FirebaseProject = "aurora-fb"
				db.Set(budget.PathMark, nil)
				db.Set(budget.PathProject, nil)
			}
			out := &syncBuf{}
			e.r.w = out
			if err := e.syncAccess(t.Context()); err != nil {
				t.Fatal(err)
			}
			if unset == nil && e.accessDB != nil {
				t.Fatal("the database was adopted")
			}
			if got := out.String(); !strings.Contains(got, "leave out "+group+" as admin") {
				t.Errorf("the run does not name the installed group:\n%s", got)
			}
		})
	}
}

// TestARetryAppliesTheRosterOfNow: a member revoked while the installation step
// waits for Google is not in the plan the retry applies.
func TestARetryAppliesTheRosterOfNow(t *testing.T) {
	noAgentSession(t)
	noPropagationWaits(t)
	fakeTerminal(t)
	root, ops := projectGrant("user:root@example.com", accesslib.RoleAdmin), projectGrant("user:ops@example.com", accesslib.RoleOperator)
	both := []string{ops.User, root.User}
	r, db := accessRig(t, both, []string{root.User}, both, []string{root.User})
	db.Set(accesslib.PathNode, accessNodeDoc(root, ops))
	happyInstallation(t, r)
	installationStateRead(r)
	r.script["apply@installation"] = []any{map[string]any{"exit": 1, "stderr": theReported404s}, map[string]any{"exit": 1, "stderr": "Error: stop here"}}
	r.save(t)
	propagationSleep = func(context.Context, time.Duration) error {
		db.Set(accesslib.PathNode, accessNodeDoc(root))
		return nil
	}
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err == nil || !strings.Contains(all, "retrying the installation step") {
		t.Fatalf("the step was not retried: %v\n%s", err, all)
	}
	v := r.tfvars(t)
	if got := members(v["launchers"]); !slices.Equal(got, []string{root.User}) {
		t.Errorf("the retry applied the launchers %v, want the revoked member gone", got)
	}
	if got := members(v["launcher_accounts"]); !slices.Equal(got, []string{"root@example.com"}) {
		t.Errorf("the retry applied the launcher accounts %v, want the revoked member gone", got)
	}
}

// TestARevokeDuringAWaitReachesTheFirebaseRoot: the people of the Firebase root
// are the roster's when that root is planned, whichever step the revoke came in,
// and the config records them.
func TestARevokeDuringAWaitReachesTheFirebaseRoot(t *testing.T) {
	root, ops := projectGrant("user:root@example.com", accesslib.RoleAdmin), projectGrant("user:ops@example.com", accesslib.RoleOperator)
	for _, step := range []string{"installation", "firebase"} {
		t.Run(step, func(t *testing.T) {
			noAgentSession(t)
			noPropagationWaits(t)
			fakeTerminal(t)
			r := newFBRigFor(t, initProject)
			r.historyImage()
			db, both := r.db, []string{ops.User, root.User}
			db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
			db.Set(budget.PathProject, initProjectName)
			db.Set(accesslib.PathNode, accessNodeDoc(root, ops))
			r.appendConfig(t, "budget: { mode: observe, rtdb_url: "+db.URL+", firebase_project: "+initProject+" }\nterraform:\n  launchers: "+yamlList(both)+"\n  operators: "+yamlList([]string{root.User})+"\n")
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": both, "operators": []string{root.User}, "history_service_account": historyAccount})}
			r.script["show -json"] = map[string]any{"stdout": userStateJSON}
			r.script["show -json@firebase"] = map[string]any{"stdout": emptyStateDoc}
			happyInstallation(t, r.initRig)
			installationStateRead(r.initRig)
			r.script["plan@"+step] = map[string]any{"exit": 2}
			r.script["show@"+step] = map[string]any{"stdout": planJSON(t, credentialsServiceChanges()...)}
			r.script["apply@"+step] = []any{map[string]any{"exit": 1, "stderr": theReported404s}, map[string]any{"exit": 0}}
			r.save(t)
			propagationSleep = func(context.Context, time.Duration) error {
				db.Set(accesslib.PathNode, accessNodeDoc(root))
				return nil
			}
			out, errOut, err := executeStdin(t, names(4), "update", "--firebase-project", initProject)
			all := accessOut(out, errOut, err)
			if !strings.Contains(all, "retrying the ") {
				t.Fatalf("no step was retried: %v\n%s", err, all)
			}
			if got := strs(r.fbVars(t)["launchers"]); !slices.Equal(got, []string{root.User}) {
				t.Errorf("the Firebase root is planned with %v, want the revoked member gone", got)
			}
		})
	}
}

// TestTheConfigRecordsTheRosterOfTheRetry: a person this run named, revoked while
// the step waited, is in neither the plan nor the file.
func TestTheConfigRecordsTheRosterOfTheRetry(t *testing.T) {
	noAgentSession(t)
	noPropagationWaits(t)
	fakeTerminal(t)
	root, late := projectGrant("user:root@example.com", accesslib.RoleAdmin), projectGrant("user:late@example.com", accesslib.RoleAdmin)
	r, db := accessRig(t, nil, []string{root.User}, []string{root.User}, []string{root.User})
	db.Set(accesslib.PathNode, accessNodeDoc(root))
	happyInstallation(t, r)
	installationStateRead(r)
	r.script["apply@installation"] = []any{map[string]any{"exit": 1, "stderr": theReported404s}, map[string]any{"exit": 0}}
	r.save(t)
	propagationSleep = func(context.Context, time.Duration) error {
		db.Set(accesslib.PathNode, accessNodeDoc(root))
		return nil
	}
	out, errOut, err := executeStdin(t, askYes, "update", "--admin", root.User, "--admin", late.User)
	all := accessOut(out, errOut, err)
	if !strings.Contains(all, "retrying the installation step") {
		t.Fatalf("the step was not retried: %v\n%s", err, all)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lc.Terraform.Admins, []string{root.User}) {
		t.Errorf("the config records the admins %v, want the revoked one gone\n%s", lc.Terraform.Admins, all)
	}
}

// TestARosterUnreadOnARetryStopsTheRun: the lists of before the wait may name
// someone revoked since, so they are not applied instead.
func TestARosterUnreadOnARetryStopsTheRun(t *testing.T) {
	noAgentSession(t)
	noPropagationWaits(t)
	fakeTerminal(t)
	root := projectGrant("user:root@example.com", accesslib.RoleAdmin)
	r, db := accessRig(t, nil, []string{root.User}, []string{root.User}, []string{root.User})
	db.Set(accesslib.PathNode, accessNodeDoc(root))
	happyInstallation(t, r)
	installationStateRead(r)
	r.script["apply@installation"] = []any{map[string]any{"exit": 1, "stderr": theReported404s}, map[string]any{"exit": 0}}
	r.save(t)
	propagationSleep = func(context.Context, time.Duration) error {
		db.DenyRead(accesslib.PathNode)
		return nil
	}
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the run went on without the roster:\n%s", out+errOut)
	}
	if n := len(rootSubs(t, r, "installation", "apply")); n != 1 {
		t.Errorf("the installation root was applied %d times, want the first alone", n)
	}
}

// TestARetryIsAllowedOnlyTheRemovalsOfItsOwnRoster: the bucket hardening may
// delete a launcher's old grant, and a member revoked during the wait is none.
func TestARetryIsAllowedOnlyTheRemovalsOfItsOwnRoster(t *testing.T) {
	root, ops := projectGrant("user:root@example.com", accesslib.RoleAdmin), projectGrant("user:ops@example.com", accesslib.RoleOperator)
	for name, revoked := range map[string]bool{"still a launcher": false, "revoked": true} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			noPropagationWaits(t)
			fakeTerminal(t)
			both := []string{ops.User, root.User}
			r, db := accessRig(t, both, []string{root.User}, both, []string{root.User})
			db.Set(accesslib.PathNode, accessNodeDoc(root, ops))
			happyInstallation(t, r)
			installationStateRead(r)
			grant := func(name, action string) planChange {
				side := map[string]any{"role": "roles/storage.objectAdmin", "member": ops.User}
				return planChange{"address": `module.installation.google_storage_bucket_iam_member.` + name + `["` + ops.User + `"]`,
					"type": "google_storage_bucket_iam_member", "change": map[string]any{"actions": []string{action}, "before": side, "after": side}}
			}
			r.script["show@installation"] = []any{
				map[string]any{"stdout": planJSON(t, credentialsServiceChanges()...)},
				map[string]any{"stdout": planJSON(t, grant("runs", "delete"), grant("runs_reader", "create"), grant("runs_launcher", "create"))},
			}
			r.script["apply@installation"] = []any{map[string]any{"exit": 1, "stderr": theReported404s}, map[string]any{"exit": 0}}
			r.save(t)
			propagationSleep = func(context.Context, time.Duration) error {
				if revoked {
					db.Set(accesslib.PathNode, accessNodeDoc(root))
				}
				return nil
			}
			out, errOut, err := executeStdin(t, askYes, "update", "--admin", root.User)
			all := accessOut(out, errOut, err)
			if !strings.Contains(all, "retrying the installation step") {
				t.Fatalf("the step was not retried: %v\n%s", err, all)
			}
			if applied := len(rootSubs(t, r, "installation", "apply")) > 1; applied == revoked {
				t.Errorf("the retry's plan was applied: %v\n%s", applied, all)
			}
		})
	}
}

// TestAConflictingWriteRemembersWhatItReplaced: the node compared with is the
// one written over, not the one first read.
func TestAConflictingWriteRemembersWhatItReplaced(t *testing.T) {
	root := projectGrant("user:root@example.com", accesslib.RoleAdmin)
	r, db := accessRig(t, nil, []string{root.User}, nil, []string{root.User})
	db.Set(accesslib.PathNode, accessNodeDoc(root))
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, admins: []string{root.User}, adminsChanged: true})
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := accesslib.Read(t.Context(), cl)
	if err != nil {
		t.Fatal(err)
	}
	stale.Grants = nil // the write is needed, and its ETag is out of date
	late := projectGrant("user:late@example.com", accesslib.RoleAdmin)
	db.Set(accesslib.PathNode, accessNodeDoc(root, late))
	if _, err := e.foldFlagLists(t.Context(), cl, stale); err != nil {
		t.Fatal(err)
	}
	if e.accessRoster == nil || !slices.Contains(projectMembers(*e.accessRoster, accesslib.RoleAdmin), late.User) {
		t.Errorf("the run remembers %v, want the node it wrote over", e.accessRoster)
	}
}

// TestAnOperatorRaisedBeforeTheListLandsLosesBothRoles: and is named at both.
func TestAnOperatorRaisedBeforeTheListLandsLosesBothRoles(t *testing.T) {
	root, ops := projectGrant("user:root@example.com", accesslib.RoleAdmin), projectGrant("user:ops@example.com", accesslib.RoleOperator)
	r, db := accessRig(t, []string{ops.User}, []string{root.User}, []string{ops.User, root.User}, []string{root.User})
	db.Set(accesslib.PathNode, accessNodeDoc(root, ops))
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, admins: []string{root.User}, adminsChanged: true})
	out := &syncBuf{}
	e.r.w = out
	if err := e.syncAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.Set(accesslib.PathNode, accessNodeDoc(root, projectGrant(ops.User, accesslib.RoleAdmin)))
	if err := e.landFlagLists(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"admin", "operator"} {
		if want := "leave out " + ops.User + " as " + role; !strings.Contains(out.String(), want) {
			t.Errorf("the run does not say %q:\n%s", want, out.String())
		}
	}
}

// TestAPreviewNamesOnlyThoseTheUpdateDrops: before the migration the update
// starts from the installation's lists, not this machine's stale ones.
func TestAPreviewNamesOnlyThoseTheUpdateDrops(t *testing.T) {
	const root, ops, old = "user:root@example.com", "user:ops@example.com", "user:old@example.com"
	r, _ := accessRig(t, nil, []string{root}, []string{old, ops, root}, []string{old, root})
	e := rigEngine(t, r, &initOptions{door: updateDoor.name, planOnly: true, admins: []string{root}, adminsChanged: true})
	out := &syncBuf{}
	e.r.w = out
	if err := e.syncAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, ops) || !strings.Contains(got, "leave out "+old+" as admin") || !strings.Contains(got, "leave out "+old+" as operator") {
		t.Errorf("the preview does not name exactly the admin its list drops:\n%s", got)
	}
}

// TestAPlainUpdateCarriesTheInstalledGroups: groups and service accounts come
// from what the installation holds and not from this machine's copy, so a stale
// one neither drops a group another admin added nor brings back one they
// removed. A named list still takes one away, at both roles.
func TestAPlainUpdateCarriesTheInstalledGroups(t *testing.T) {
	const eng, robot, gone, root = "group:eng@example.com", "serviceAccount:auto@proj-1234.iam.gserviceaccount.com", "group:gone@example.com", "user:root@example.com"
	for name, c := range map[string]struct {
		localOps, localAdmins   []string
		installedOps, installed []string
		noNode, noList          bool
		args                    []string
		launchers, admins       []string
		says, not               string
	}{
		"a group this machine does not list": {
			localAdmins:  []string{root},
			installedOps: []string{robot, eng, root}, installed: []string{eng, root},
			launchers: []string{eng, robot, root}, admins: []string{eng, root}, not: "lose that role",
		},
		"a group removed elsewhere": {
			localAdmins:  []string{gone, root},
			installedOps: []string{root}, installed: []string{root},
			launchers: []string{root}, admins: []string{root}, says: "the roster lacks " + gone + " as admin", not: "leave out",
		},
		"a named list without the group": {
			localAdmins:  []string{root},
			installedOps: []string{eng, root}, installed: []string{eng, root},
			args:      []string{"--admin", root},
			launchers: []string{root}, admins: []string{root}, says: "leave out " + eng + " as admin",
		},
		"a named list for the other role": {
			localAdmins:  []string{root},
			installedOps: []string{eng, robot, root}, installed: []string{eng, root},
			args:      []string{"--operator", root},
			launchers: []string{eng, root}, admins: []string{eng, root}, says: "leave out " + robot + " as operator",
		},
		"no person holds a role": {
			installedOps: []string{eng, robot}, installed: []string{eng}, noNode: true,
			launchers: []string{eng, robot}, admins: []string{eng}, not: "lose that role",
		},
		"outputs without the lists": {
			localAdmins: []string{eng, root}, noList: true,
			launchers: []string{eng, root}, admins: []string{eng, root}, not: "lose that role",
		},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			r, db := accessRig(t, c.localOps, c.localAdmins, c.installedOps, c.installed)
			if c.noList {
				r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": nil, "operators": nil})}
				r.save(t)
			}
			if !c.noNode {
				db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(root, accesslib.RoleAdmin)))
			}
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", append([]string{"update"}, c.args...)...)
			all := accessOut(out, errOut, err)
			if err != nil {
				t.Fatal(all)
			}
			v := r.tfvars(t)
			if got := members(v["launchers"]); !slices.Equal(got, c.launchers) {
				t.Errorf("the plan's launchers are %v, want %v", got, c.launchers)
			}
			if got := members(v["operators"]); !slices.Equal(got, c.admins) {
				t.Errorf("the plan's operators are %v, want %v", got, c.admins)
			}
			if !strings.Contains(all, c.says) || c.not != "" && strings.Contains(all, c.not) {
				t.Errorf("the run says the wrong thing (want %q, not %q):\n%s", c.says, c.not, all)
			}
		})
	}
}

// TestUnreadOutputsCarryThisMachinesGroups: a run that cannot read what the
// installation holds goes on with this machine's own groups, and says so.
func TestUnreadOutputsCarryThisMachinesGroups(t *testing.T) {
	r, _ := accessRig(t, nil, []string{"group:eng@example.com"}, nil, nil)
	r.script["output"] = map[string]any{"exit": 1, "stderr": "no outputs"}
	r.save(t)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	out := &syncBuf{}
	e.r.w = out
	e.readInstalled(t.Context())
	e.deriveAccess(t.Context(), accesslib.Node{})
	if got := e.accessLists(t.Context())[1].source; got != "from the local config" {
		t.Errorf("with no roster the admins come %q", got)
	}
	e.accessRoster = &accesslib.Node{}
	if got := e.accessLists(t.Context())[1].source; got != "from the roster, and this machine's groups" {
		t.Errorf("with a roster the admins come %q", got)
	}
	if !slices.Equal(e.spec.Operators, []string{"group:eng@example.com"}) {
		t.Errorf("the run applies %v, want this machine's group", e.spec.Operators)
	}
	if !strings.Contains(out.String(), "no outputs") || !strings.Contains(out.String(), "are this machine's") {
		t.Errorf("the run does not say why, and whose groups it applies: %q", out.String())
	}
	out = &syncBuf{}
	e.r.w, e.r.o.operatorsChanged, e.r.o.adminsChanged = out, true, true
	e.readInstalled(t.Context())
	if !strings.Contains(out.String(), "no outputs") || strings.Contains(out.String(), "are this machine's") {
		t.Errorf("with both lists named the flags decide: %q", out.String())
	}
}

// TestAListNotAppliedSaysSo: a named list whose run applies nothing is in the
// config alone, which no later update reads it from.
func TestAListNotAppliedSaysSo(t *testing.T) {
	const eng, root, job = "group:eng@example.com", "user:root@example.com", "fugaro-p-acme-standard-github-0123456789ab"
	for name, c := range map[string]struct {
		args     []string
		deferred bool
		says     int
		text     string
	}{
		"deferred":              {args: []string{"update", "--admin", root}, deferred: true, says: 2},
		"a deferred preview":    {args: []string{"update", "--plan-only", "--admin", root}, deferred: true},
		"deferred, no list":     {args: []string{"update", "--alert-email", "ops@example.com"}, deferred: true},
		"applied":               {args: []string{"update", "--admin", root}},
		"the config alone":      {args: []string{"update", "--config-only", "--admin", root}, says: 1, text: "--config-only applies no"},
		"the config, installed": {args: []string{"update", "--config-only", "--admin", root, "--admin", eng}, text: "--config-only applies no"},
		"the config, no list":   {args: []string{"update", "--config-only"}},
		"a plan is not a loss":  {args: []string{"update", "--plan-only", "--admin", root}},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			both := []string{eng, root}
			r, db := accessRig(t, nil, both, both, both)
			db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(root, accesslib.RoleAdmin)))
			if c.deferred {
				mod := `module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"]`
				happyInstallation(t, r, planChange{"address": mod + ".google_cloud_run_v2_job.this", "type": "google_cloud_run_v2_job",
					"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{"name": job}, "after": map[string]any{}}})
				r.run.Project, r.run.Region = initProject, "us-east5"
				r.run.SetJob(job, nil, "")
				r.run.Start(job)
			}
			fakeTerminal(t)
			before := r.configNow(t)
			out, errOut, err := executeStdin(t, "", c.args...)
			all := accessOut(out, errOut, err)
			if err != nil {
				t.Fatal(all)
			}
			if slices.Contains(c.args, "--plan-only") && !bytes.Equal(before, r.configNow(t)) {
				t.Errorf("a preview wrote the config:\n%s", r.configNow(t))
			}
			if c.deferred && !strings.Contains(all, "nothing was applied") {
				t.Fatalf("the run was not deferred:\n%s", all)
			}
			if got := strings.Count(all, cmp.Or(c.text, "name them again")); (got > 0) != (c.says > 0) || got < c.says {
				t.Errorf("says it %d times, want %d (the warning, and the To do of a full run):\n%s", got, c.says, all)
			}
		})
	}
}

// TestAStoppedRunsResultSaysTheListWasNotApplied: a run that stops after its
// installation step was deferred has lost the list too, and --json says so.
func TestAStoppedRunsResultSaysTheListWasNotApplied(t *testing.T) {
	failed := &initflow.Result{Failed: &initflow.Failure{Stage: initflow.Installation}, Cause: errors.New("quota exceeded")}
	for name, c := range map[string]struct {
		res     *initflow.Result
		err     error
		change  func(*initRun)
		initial bool
		says    string
	}{
		"a failed stage":    {res: failed, says: accessListsUnapplied},
		"a refusal":         {res: &initflow.Result{}, err: errors.New("needs a real terminal"), says: accessListsUnapplied},
		"before the config": {res: failed, change: func(r *initRun) { r.listsWritten = false }, says: accessListsUnreached},
		"before the config, with the people in the node": {res: failed, change: func(r *initRun) { r.listsWritten, r.listsReached = false, true }, says: accessListsUnreached},
		"with no budget database":                        {res: failed, change: func(r *initRun) { r.listsWritten, r.landFlags = false, nil }, says: accessListsUnreached},
		"a first run":                                    {res: failed, initial: true, change: func(r *initRun) { r.listsWritten = false }},
		"no list":                                        {res: failed, change: func(r *initRun) { r.listsWritten, r.o.adminsChanged = false, false }},
		"a preview":                                      {res: failed, change: func(r *initRun) { r.listsWritten, r.o.planOnly = false, true }},
		"applied, then a later stage failed":             {res: failed, change: func(r *initRun) { r.listsReached = true }},
		"an unread roster":                               {res: failed, change: func(r *initRun) { r.landFlags, r.rosterUnread = nil, true }, says: accessListsUnrecorded},
	} {
		t.Run(name, func(t *testing.T) {
			var js strings.Builder
			o, cmd := doorOptions(t, "update", newUpdateCmdWith)
			cmd.SetOut(&js)
			r := &initRun{cmd: cmd, o: o, w: &strings.Builder{}, listsWritten: true, landFlags: func(context.Context) error { return nil }}
			o.adminsChanged = true
			if c.change != nil {
				c.change(r)
			}
			e := &initEngine{r: r, lc: &localcfg.Config{Name: initProjectName}, old: []byte("version: 1\n")}
			if c.initial {
				e.old = nil
			}
			if err := e.outcome(t.Context(), c.res, c.err); err == nil {
				t.Fatal("the run did not stop")
			}
			var got struct{ Warnings []string }
			if err := json.Unmarshal([]byte(js.String()), &got); err != nil {
				t.Fatal(err)
			}
			var want []string
			if c.says != "" {
				want = []string{c.says}
			}
			if !slices.Equal(got.Warnings, want) {
				t.Errorf("the result warns %q, want %q", got.Warnings, want)
			}
			if !slices.Equal(r.owed, want) {
				t.Errorf("the To do holds %q, want %q", r.owed, want)
			}
		})
	}
}

// TestConfigOnlySaysNothingWhereTheConfigDecides: with no budget database the next
// update applies the config's lists, and with no state there is nothing to differ.
func TestConfigOnlySaysNothingWhereTheConfigDecides(t *testing.T) {
	const root = "user:root@example.com"
	for name, rig := range map[string]func(*testing.T) *initRig{
		"no budget database": func(t *testing.T) *initRig {
			r := newInitRig(t)
			r.installationState(t)
			return r
		},
		"no state": func(t *testing.T) *initRig {
			r, _ := accessRig(t, nil, []string{root}, nil, nil)
			r.script["output"] = map[string]any{"stdout": "{}"}
			r.save(t)
			return r
		},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			rig(t)
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "setup", "--config-only", "--admin", "user:new@example.com")
			all := accessOut(out, errOut, err)
			if err != nil || strings.Contains(all, accessListsConfigOnly) {
				t.Errorf("want no word of the lists:\n%s", all)
			}
			if name == "no state" && !strings.Contains(all, "has no state yet") {
				t.Errorf("the installation has a state:\n%s", all)
			}
		})
	}
}

// TestAFailedApplySaysToNameTheListsAgain: the group is in no record the rerun
// reads, and the rerun's line names no flag.
func TestAFailedApplySaysToNameTheListsAgain(t *testing.T) {
	noAgentSession(t)
	const root = "user:root@example.com"
	r, db := accessRig(t, []string{root}, []string{root}, []string{root}, []string{root})
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(root, accesslib.RoleAdmin)))
	happyInstallation(t, r)
	r.script["apply@installation"] = map[string]any{"exit": 1, "stderr": "Error: quota exceeded"}
	r.save(t)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, askYes, "update", "--admin", root, "--admin", "user:new@example.com")
	all := accessOut(out, errOut, err)
	if err == nil || !strings.Contains(all, "quota exceeded") {
		t.Fatalf("the apply did not fail:\n%s", all)
	}
	if !strings.Contains(all, accessListsUnreached) {
		t.Errorf("the run does not say its lists are lost:\n%s", all)
	}
}

// TestAnUnreadRosterIsNoRefusal: an outage may end before the next update, which
// then reads the roster; a database that is another installation's stays so.
func TestAnUnreadRosterIsNoRefusal(t *testing.T) {
	const root = "user:root@example.com"
	for name, unread := range map[string]bool{"an outage": true, "another installation's": false} {
		t.Run(name, func(t *testing.T) {
			r, db := accessRig(t, nil, []string{root}, []string{root}, []string{root})
			db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "other", "gcp_project": initProject, "version": 1})
			if unread {
				db.Close()
			}
			e := rigEngine(t, r, &initOptions{door: updateDoor.name})
			if err := e.syncAccess(t.Context()); err != nil {
				t.Fatal(err)
			}
			if e.r.rosterUnread != unread {
				t.Errorf("rosterUnread = %v, want %v: %q", e.r.rosterUnread, unread, e.r.res.Warnings)
			}
		})
	}
}

// TestAnOutageDropsNobody: with the roster out of reach the run applies what the
// installation holds, not this machine's older lists; a named list still decides.
func TestAnOutageDropsNobody(t *testing.T) {
	const root, other, named, only = "user:root@example.com", "user:other@example.com", "user:named@example.com", "user:only-here@example.com"
	for name, tc := range map[string]struct {
		o             *initOptions
		launch, admin []string
		denied        bool
		stay          string
	}{
		"a plain update":          {&initOptions{}, []string{other, root}, []string{other, root}, false, "operators and admins"},
		"a database that refuses": {&initOptions{}, []string{other, root}, []string{other, root}, true, "operators and admins"},
		"a named admin list":      {&initOptions{admins: []string{named}, adminsChanged: true}, []string{named}, []string{named}, false, "operators"},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := accessRig(t, []string{root, only}, []string{root}, []string{other, root}, []string{other, root})
			if tc.denied {
				db.DenyRead(budget.PathMark)
			} else {
				db.Close()
			}
			tc.o.door = updateDoor.name
			e := rigEngine(t, r, tc.o)
			if err := e.syncAccess(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(e.spec.Launchers, tc.launch) || !slices.Equal(e.spec.Operators, tc.admin) {
				t.Errorf("applies operators %v and admins %v, want %v and %v", e.spec.Launchers, e.spec.Operators, tc.launch, tc.admin)
			}
			if got := e.lc.Terraform; !slices.Equal(got.Operators, tc.launch) || !slices.Equal(got.Admins, tc.admin) {
				t.Errorf("the credentials service's roster is read from operators %v and admins %v, want %v and %v", got.Operators, got.Admins, tc.launch, tc.admin)
			}
			if w := e.r.res.Warnings; !slices.Contains(w, fmt.Sprintf(accessOutage, tc.stay)) || !slices.Contains(w, fmt.Sprintf(accessNeverHeld, only, "operator")) {
				t.Errorf("the run does not say what it applies: %q", w)
			}
			if !strings.Contains(accessOutage, "a recent revoke is undone") {
				t.Error("the warning does not say what an outage does to a revoke")
			}
			if tc.o.adminsChanged {
				return
			}
			if got := e.accessLists(t.Context())[0].source; got != "from the installation" {
				t.Errorf("the review says the operators are %s", got)
			}
		})
	}
}

// TestAnOutageWithNoOutputsSaysWhoseRolesApply: nothing of the installation
// stays when its outputs cannot be read either, so the run does not say so.
func TestAnOutageWithNoOutputsSaysWhoseRolesApply(t *testing.T) {
	const root = "user:root@example.com"
	for name, tc := range map[string]struct {
		o     *initOptions
		roles string
	}{
		"a plain update":     {&initOptions{}, "operators and admins"},
		"a named admin list": {&initOptions{admins: []string{root}, adminsChanged: true}, "operators"},
		"both lists named":   {&initOptions{admins: []string{root}, adminsChanged: true, operators: []string{root}, operatorsChanged: true}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := accessRig(t, []string{root}, []string{root}, []string{root}, []string{root})
			r.script["output"] = map[string]any{"exit": 1, "stderr": "no outputs"}
			r.save(t)
			db.Close()
			tc.o.door = updateDoor.name
			e := rigEngine(t, r, tc.o)
			if err := e.syncAccess(t.Context()); err != nil {
				t.Fatal(err)
			}
			w := strings.Join(e.r.res.Warnings, "\n")
			if strings.Contains(w, "the installation's") || !strings.Contains(w, "outputs are unreadable") {
				t.Errorf("the run says the installation's roles stay, or not that they are unread: %q", w)
			}
			if got := strings.Contains(w, "; this machine's "); got != (tc.roles != "") || !strings.Contains(w, tc.roles) {
				t.Errorf("want this machine's %q named: %q", tc.roles, w)
			}
		})
	}
}

// TestNeverHeldReadsOneAddressInAnyCase: a person the installation spells in
// another case is not said to be missing from it.
func TestNeverHeldReadsOneAddressInAnyCase(t *testing.T) {
	const root, lower, upper = "user:root@example.com", "user:other@example.com", "user:other@EXAMPLE.com"
	for name, tc := range map[string]struct{ local, installed string }{
		"the installation's": {lower, upper},
		"this machine's":     {upper, lower},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := accessRig(t, []string{root, tc.local}, []string{root}, []string{root, tc.installed}, []string{root})
			db.Close()
			e := rigEngine(t, r, &initOptions{door: updateDoor.name, operators: []string{root}, operatorsChanged: true})
			if err := e.syncAccess(t.Context()); err != nil {
				t.Fatal(err)
			}
			if w := strings.Join(e.r.res.Warnings, "\n"); strings.Contains(w, "the installation lacks") || !strings.Contains(w, "leave out") {
				t.Errorf("the person is said not to be installed: %q", w)
			}
		})
	}
}

// TestAMissingOutputEmptiesNoList: an output the installation does not have is
// not one that names nobody.
func TestAMissingOutputEmptiesNoList(t *testing.T) {
	const root, ops = "user:root@example.com", "user:ops@example.com"
	r, _ := accessRig(t, []string{ops}, []string{root}, nil, nil)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	e.accessInstalled = &infra.InstallationOutputs{}
	if operators, admins := e.previewedLists(); !slices.Equal(operators, []string{ops}) || !slices.Equal(admins, []string{root}) {
		t.Errorf("operators %v and admins %v, want this machine's", operators, admins)
	}
	e.accessInstalled = &infra.InstallationOutputs{Launchers: []string{}, Operators: []string{}}
	if operators, admins := e.previewedLists(); len(operators)+len(admins) != 0 {
		t.Errorf("operators %v and admins %v, want the installation's nobody", operators, admins)
	}
}

// TestAPreviewShowsTheFirebasePlan: an unchanged installation root hides neither
// the Firebase root's plan nor its row, and the preview ends well.
func TestAPreviewShowsTheFirebasePlan(t *testing.T) {
	noAgentSession(t)
	fakeTerminal(t)
	r := newFBRigFor(t, initProject)
	r.historyImage()
	root := projectGrant("user:root@example.com", accesslib.RoleAdmin)
	r.db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	r.db.Set(budget.PathProject, initProjectName)
	r.db.Set(accesslib.PathNode, accessNodeDoc(root))
	r.appendConfig(t, "budget: { mode: observe, rtdb_url: "+r.db.URL+", firebase_project: "+initProject+" }\nterraform:\n  launchers: "+yamlList([]string{root.User})+"\n  operators: "+yamlList([]string{root.User})+"\n")
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": []string{root.User}, "operators": []string{root.User}, "history_service_account": historyAccount})}
	r.script["show -json"] = map[string]any{"stdout": userStateJSON}
	r.script["show -json@firebase"] = map[string]any{"stdout": emptyStateDoc}
	happyInstallation(t, r.initRig)
	installationStateRead(r.initRig)
	r.installationState(t)
	r.script["plan@installation"] = map[string]any{"exit": 0}
	r.script["plan@firebase"] = map[string]any{"exit": 2}
	r.script["show@firebase"] = map[string]any{"stdout": planJSON(t, credentialsServiceChanges()...)}
	r.save(t)
	if out, errOut, err := executeStdin(t, names(4), "update", "--firebase-project", initProject); err != nil {
		t.Logf("the first update: %s", accessOut(out, errOut, err))
	}
	applies := len(r.ran(t, "apply"))
	out, errOut, err := executeStdin(t, "", "update", "--plan-only", "--firebase-project", initProject)
	all := accessOut(out, errOut, err)
	if err != nil || len(r.ran(t, "apply")) != applies {
		t.Errorf("the preview failed or applied: %v", err)
	}
	if !regexp.MustCompile(`firebase +0 imports, 4 creates`).MatchString(all) {
		t.Errorf("the preview hides the Firebase plan:\n%s", all)
	}
	// With nothing to do there the history job is planned next, with no outputs.
	r.script["plan@firebase"] = map[string]any{"exit": 0}
	r.save(t)
	out, errOut, err = executeStdin(t, "", "update", "--plan-only", "--firebase-project", initProject)
	all = accessOut(out, errOut, err)
	if err != nil || regexp.MustCompile(`installation-2 +No changes`).MatchString(all) {
		t.Errorf("the preview of a settled Firebase root failed, or says the history job was planned:\n%s", all)
	}
	// Outputs of before the history account existed: only an apply creates it.
	stored := rootFingerprints
	t.Cleanup(func() { rootFingerprints = stored })
	rootFingerprints = func(c *infra.Clients, bucket string) infra.FingerprintStore {
		return noHistoryFingerprintStore{stored(c, bucket)}
	}
	out, errOut, err = executeStdin(t, "", "update", "--plan-only", "--firebase-project", initProject)
	if err != nil {
		t.Errorf("the preview fails for an account it cannot have: %s", accessOut(out, errOut, err))
	}
}

type noHistoryFingerprintStore struct{ infra.FingerprintStore }

func (s noHistoryFingerprintStore) Read(ctx context.Context, root string) (infra.Fingerprint, time.Time, bool, error) {
	fp, at, ok, err := s.FingerprintStore.Read(ctx, root)
	fp.Outputs = []byte(strings.ReplaceAll(string(fp.Outputs), "history_service_account", "history_service_account_later"))
	return fp, at, ok, err
}

// TestPlanOnlyPreviewsAnEmptiedRoster: the preview plans what the update would,
// and writes nothing.
func TestPlanOnlyPreviewsAnEmptiedRoster(t *testing.T) {
	noAgentSession(t)
	const eng, gone = "group:eng@example.com", "user:gone@example.com"
	both := []string{eng, gone}
	r, db := accessRig(t, nil, both, both, both)
	db.Set(accesslib.PathMigrated, true)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--plan-only")
	if err != nil {
		t.Fatal(accessOut(out, errOut, err))
	}
	if got := members(r.tfvars(t)["operators"]); !slices.Equal(got, []string{eng}) {
		t.Errorf("the preview plans the admins %v, want the group alone", got)
	}
	if accessNode(t, db).Found {
		t.Error("a preview wrote the node")
	}
}

// TestUserAddTakesAConfigWhoseAdminsAreNoOperators: the outputs' launchers hold
// every admin too, which is no difference between the two rosters.
func TestUserAddTakesAConfigWhoseAdminsAreNoOperators(t *testing.T) {
	const eng, ops = "group:eng@example.com", "user:ops@example.com"
	lc := &localcfg.Config{Terraform: localcfg.Terraform{Operators: []string{ops}, Admins: []string{eng}}}
	noRoster := func() bool { return false }
	if err := userFresh(lc, infra.InstallationOutputs{Launchers: []string{eng, ops}, Operators: []string{eng}}, "", noRoster); err != nil {
		t.Error(err)
	}
	if err := userFresh(lc, infra.InstallationOutputs{Launchers: []string{eng, ops, "user:new@example.com"}, Operators: []string{eng}}, "", noRoster); err == nil {
		t.Error("an operator this machine has not seen is a stale config")
	} else if !strings.Contains(err.Error(), "config's operators are "+ops+"; the installation") {
		t.Errorf("the refusal does not quote the config's own list: %v", err)
	}
}

// TestANamedListLandsOnceARun: the installation root runs more than once in a
// run, and a change another admin makes in between stands: the list is not
// folded in again, and what is applied next is what the node then says.
func TestANamedListLandsOnceARun(t *testing.T) {
	a, b := projectGrant("user:a@example.com", accesslib.RoleAdmin), projectGrant("user:b@example.com", accesslib.RoleAdmin)
	for name, now := range map[string][]accesslib.Grant{"one revoked": {a}, "all revoked": nil, "one granted": {a, b, projectGrant("user:c@example.com", accesslib.RoleAdmin)}} {
		t.Run(name, func(t *testing.T) {
			_, db := accessRig(t, nil, nil, nil, nil)
			db.Set(accesslib.PathNode, accessNodeDoc(a))
			cl, err := newBudgetClient(t.Context(), db.URL, true)
			if err != nil {
				t.Fatal(err)
			}
			e := &initEngine{accessDB: cl, accessRoster: &accesslib.Node{}, lc: &localcfg.Config{},
				r: &initRun{w: &strings.Builder{}, o: &initOptions{admins: []string{a.User, b.User}, adminsChanged: true}}}
			if _, admins, _, _, err := e.deriveAccessAgain(t.Context()); err != nil || !slices.Equal(admins, []string{a.User, b.User}) {
				t.Fatalf("the first entry applies %v, %v", admins, err)
			}
			if err := e.landFlagLists(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := grantLines(accessGrants(t, db)); !slices.Equal(got, grantLines([]accesslib.Grant{a, b})) {
				t.Fatalf("the list did not land: %v", got)
			}
			db.Set(accesslib.PathMigrated, true)
			if now == nil {
				db.Set(accesslib.PathNode, nil)
			} else {
				db.Set(accesslib.PathNode, accessNodeDoc(now...))
			}
			_, admins, _, ok, err := e.deriveAccessAgain(t.Context())
			if err != nil || !ok || len(admins) != len(now) {
				t.Errorf("the second entry applies %v (%v, %v), want what the node says: %v", admins, ok, err, now)
			}
			if err := e.landFlagLists(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := grantLines(accessGrants(t, db)); !slices.Equal(got, grantLines(now)) {
				t.Errorf("the second entry left the node at %v, want %v", got, grantLines(now))
			}
		})
	}
}

// TestANamedListEndsMobileAccess: whoever a named list takes off the roster loses
// their phones, and nobody who keeps a grant or is a budget admin does. A phone that
// could not be removed is left to the person and does not stop the update.
func TestANamedListEndsMobileAccess(t *testing.T) {
	prev := pairKeychain
	pairKeychain = func() keychain.Store { return &keychain.Fake{} }
	t.Cleanup(func() { pairKeychain = prev })
	allRepos := accesslib.Scope{Kind: accesslib.ScopeAllRepos}
	for _, denied := range []bool{false, true} {
		_, db := accessRig(t, nil, nil, nil, nil)
		db.Set(accesslib.PathNode, accessNodeDoc(
			projectGrant("user:stays@example.com", accesslib.RoleOperator),
			projectGrant("user:repos@example.com", accesslib.RoleOperator),
			projectGrant("user:budget@example.com", accesslib.RoleOperator),
			projectGrant("user:Gone@example.com", accesslib.RoleOperator),
			projectGrant("user:was@example.com", accesslib.RoleOperator),
			accesslib.Grant{User: "user:repos@example.com", Role: accesslib.RoleViewer, Scope: allRepos}))
		uids := map[string]string{}
		for i, name := range []string{"stays", "repos", "budget", "gone", "was"} {
			uids[name] = "m~" + strings.Repeat("A", 20) + string(rune('A'+i)) + "A"
			db.Set(rules.PathDevices+"/"+uids[name], map[string]any{"email": name + "@example.com", "role": "operator"})
		}
		if denied {
			db.Deny(rules.PathDevices)
		}
		cl, err := newBudgetClient(t.Context(), db.URL, true)
		if err != nil {
			t.Fatal(err)
		}
		var said strings.Builder
		lc := &localcfg.Config{Name: "demo", GCPProject: "demo-gcp", Endpoints: localcfg.Endpoints{NoAuth: true, SecretManager: gcpfake.NewSecrets(t).URL + "/"}}
		// This run's budget admins decide, not those of the config from before it.
		lc.Terraform.BudgetAdmins = []string{"user:was@example.com"}
		e := &initEngine{accessDB: cl, lc: lc, r: &initRun{w: &said, o: &initOptions{operators: []string{"user:stays@example.com"}, operatorsChanged: true,
			budgetAdmins: []string{"user:budget@example.com"}, budgetAdminsChanged: true}}}
		if err := e.landFlagLists(t.Context()); err != nil {
			t.Fatalf("denied %v: %v", denied, err)
		}
		for name, uid := range uids {
			if gone, want := db.Value(rules.PathDevices+"/"+uid) == nil, (name == "gone" || name == "was") && !denied; gone != want {
				t.Errorf("denied %v: %s's phone is gone: %v, want %v\n%s", denied, name, gone, want, said.String())
			}
		}
		owed := strings.Join(e.r.owed, "\n")
		if strings.Contains(owed, "gone@example.com") != denied || denied == strings.Contains(said.String(), "the mobile access of gone@example.com went") {
			t.Errorf("denied %v: owed %q, said:\n%s", denied, owed, said.String())
		}
	}
}

// A --budget-admin list alone ends the mobile access of whom it drops, unless a grant
// or the new list keeps them.
func TestADroppedBudgetAdminLosesMobileAccess(t *testing.T) {
	prev := pairKeychain
	pairKeychain = func() keychain.Store { return &keychain.Fake{} }
	t.Cleanup(func() { pairKeychain = prev })
	for _, denied := range []bool{false, true} {
		r := newFBRig(t)
		r.historyImage()
		r.appendConfig(t, "terraform:\n  budget_admins: ['user:stays@example.com', 'user:granted@example.com', 'user:gone@example.com', 'group:eng@example.com']\n")
		fakeTerminal(t)
		if out, _, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		r.db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:granted@example.com", accesslib.RoleViewer)))
		uids := map[string]string{}
		for i, name := range []string{"stays", "granted", "gone"} {
			uids[name] = "m~" + strings.Repeat("A", 20) + string(rune('A'+i)) + "A"
			r.db.Set(rules.PathDevices+"/"+uids[name], map[string]any{"email": name + "@example.com", "role": "admin"})
		}
		if denied {
			r.db.Deny(rules.PathDevices)
		}
		out, errOut, err := executeStdin(t, "us-east5\n", "setup", "--firebase-project", fpID, "--budget-admin", "user:Stays@example.com")
		if err != nil {
			t.Fatalf("denied %v: %v\n%s%s", denied, err, out, errOut)
		}
		for name, uid := range uids {
			if gone, want := r.db.Value(rules.PathDevices+"/"+uid) == nil, name == "gone" && !denied; gone != want {
				t.Errorf("denied %v: %s's phone is gone: %v, want %v\n%s%s", denied, name, gone, want, out, errOut)
			}
		}
		if want := map[bool]string{false: "the mobile access of gone@example.com went", true: "end the mobile access of gone@example.com"}[denied]; !strings.Contains(out+errOut, want) {
			t.Errorf("denied %v: the run does not say %q:\n%s%s", denied, want, out, errOut)
		}
	}
}

// TestAShortListSaysWhomItDrops: a named list replaces the roster, so everyone
// it leaves out is named at each role they lose, groups and service accounts
// included, and nobody who stays is.
func TestAShortListSaysWhomItDrops(t *testing.T) {
	const group, robot = "group:eng@example.com", "serviceAccount:auto@proj-1234.iam.gserviceaccount.com"
	for name, c := range map[string]struct {
		operators, admins, args []string
		noNode                  bool
		want, not               []string
	}{
		"an admin and a group": {
			operators: []string{"user:old@example.com", "user:root@example.com"},
			admins:    []string{"user:old@example.com", group, "user:root@example.com"},
			args:      []string{"--admin", "user:root@example.com"},
			want:      []string{"leave out " + group + ", user:old@example.com as admin", "leave out " + group + ", user:old@example.com as operator"},
			not:       []string{"user:root@example.com as"},
		},
		"a service account with no node": {
			operators: []string{group}, admins: []string{robot}, noNode: true,
			args: []string{"--admin", "user:root@example.com"},
			want: []string{"leave out " + robot + " as admin"},
			not:  []string{group + " as operator"},
		},
		"an admin left out of the operators": {
			operators: []string{group, "user:root@example.com"}, admins: []string{group, "user:root@example.com"},
			args: []string{"--operator", "user:x@example.com"},
			not:  []string{"leave out", "lose that role"},
		},
		"the same person spelled another way": {
			operators: []string{"user:root@Example.com"}, admins: []string{"user:root@Example.com"},
			args: []string{"--admin", "user:root@example.com"},
			not:  []string{"leave out"},
		},
		"no list named": {
			operators: []string{group, "user:root@example.com"}, admins: []string{"user:root@example.com", robot},
			not: []string{"leave out", "lose that role"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			_, db := accessRig(t, c.operators, c.admins, c.operators, c.admins)
			if !c.noNode {
				grants, err := migrationGrants(c.operators, c.admins)
				if err != nil {
					t.Fatal(err)
				}
				db.Set(accesslib.PathNode, accessNodeDoc(grants...))
			}
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", append([]string{"update"}, c.args...)...)
			all := accessOut(out, errOut, err)
			if err != nil {
				t.Fatalf("%v\n%s", err, all)
			}
			for _, w := range c.want {
				if !strings.Contains(all, w) {
					t.Errorf("the run does not say %q:\n%s", w, all)
				}
			}
			for _, w := range c.not {
				if strings.Contains(all, w) {
					t.Errorf("the run says %q:\n%s", w, all)
				}
			}
		})
	}
}

// TestLegacyMemberFormsKeepTheirGrants: a `group:`, `domain:` or
// `serviceAccount:` member is an IAM member the grant model cannot hold — the
// CLI cannot read a caller's groups, so the node cannot rank it — and it stays
// a LEGACY IAM-ONLY member (F25): the migration writes a node holding the
// `user:` members alone, and the lists this run applies carry the others
// forward, so the cloud grants they have are not revoked by the release that
// introduced the node.
func TestLegacyMemberFormsKeepTheirGrants(t *testing.T) {
	operators := []string{"user:ops@example.com", "group:eng@example.com", "domain:example.com"}
	admins := []string{"user:root@example.com", "serviceAccount:auto@proj-1234.iam.gserviceaccount.com"}
	r, db := accessRig(t, operators, admins, operators, admins)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("fugaro update refused an installation whose lists hold a group, a domain and a service account: %v\n%s", err, all)
	}
	want := []string{"user:ops@example.com (operator)", "user:root@example.com (admin)"}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, want) {
		t.Errorf("the grants node holds %v, want %v: a grant cannot hold a group, a domain or a service account\n%s", got, want, all)
	}
	v := r.tfvars(t)
	// Terraform's launchers are the operators' list unioned with the admins'
	// (launchersWithOperators: the module reads everyone in `operators` as a
	// launcher too), so both legacy forms of the machine's launcher list are in
	// it, and so is the admin.
	wantLaunchers := []string{"domain:example.com", "group:eng@example.com", "serviceAccount:auto@proj-1234.iam.gserviceaccount.com", "user:ops@example.com", "user:root@example.com"}
	if got := members(v["launchers"]); !slices.Equal(got, wantLaunchers) {
		t.Errorf("the plan's launchers are %v, want %v: a legacy member that fell out of the list would lose its grants\n%s", got, wantLaunchers, all)
	}
	wantAdmins := []string{"serviceAccount:auto@proj-1234.iam.gserviceaccount.com", "user:root@example.com"}
	if got := members(v["operators"]); !slices.Equal(got, wantAdmins) {
		t.Errorf("the plan's operators are %v, want %v:\n%s", got, wantAdmins, all)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the local config the run wrote does not load: %v\n%s", err, all)
	}
	// The file's own lists are the ones the node holds, each with the members
	// only it may carry: the legacy forms stay in the list they were written in,
	// and the admin is in the operators' list as well (an admin operates too).
	wantOperators := []string{"domain:example.com", "group:eng@example.com", "user:ops@example.com", "user:root@example.com"}
	if got := lc.Terraform.Operators; !slices.Equal(got, wantOperators) {
		t.Errorf("the local config's operators are %v, want %v:\n%s", got, wantOperators, all)
	}
	if got := lc.Terraform.Admins; !slices.Equal(got, wantAdmins) {
		t.Errorf("the local config's admins are %v, want %v:\n%s", got, wantAdmins, all)
	}
	if strings.Contains(all, "accessDropped") || strings.Contains(all, "the roster lacks") {
		t.Errorf("the run says a member lost the role, and a legacy member keeps its grants:\n%s", all)
	}
}

// TestAMigrationWithNoUserMemberWritesNoNode: the state `fugaro pair` sends an
// operator to `fugaro update` for when that update lands nothing, and the reason
// the refusal there names the precondition rather than promising the node.
//
// A grant holds a person's address, so a `group:`, `domain:` or
// `serviceAccount:` member is carried forward in the list it came from and never
// becomes one (F25, migrationGrants): an installation whose two lists name only
// those forms has nothing to migrate, seedNode computes no seed, and no write is
// made — the node stays absent, exactly as the run found it. The second update
// is then as helpless as the first, until one names a `user:` member on a flag
// (landFlagLists).
//
// An absent node is what this installation and one nobody has migrated look like
// in the database, and only the marker tells them apart (access.PathMigrated):
// the lists it holds ARE the lists the run read, so the run records that this
// installation has migrated and its roster is nobody. Without that the gate
// would read the installation as one whose lists have never been migrated and
// leave every command it guards as it was, which is what this case pins: the
// marker stands and a project-level write is refused against the empty roster.
func TestAMigrationWithNoUserMemberWritesNoNode(t *testing.T) {
	screenOnly(t)
	noAgentSession(t)
	legacy := []string{"group:eng@example.com", "domain:example.com", "serviceAccount:auto@proj-1234.iam.gserviceaccount.com"}
	r, db := accessRig(t, legacy, legacy, legacy, legacy)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("fugaro update refused an installation whose lists hold no user member: %v\n%s", err, all)
	}
	if !strings.Contains(all, "member lists hold no user: member") {
		t.Errorf("the screen does not say the roster is empty:\n%s", all)
	}
	if i := strings.Index(all, "To do"); i < 0 || !strings.Contains(all[i:], "fugaro update --firebase-project <gcp-project-id> --budget-admin, naming every budget admin") {
		t.Errorf("the To do list does not carry the grant the person must add:\n%s", all)
	}
	if node := accessNode(t, db); node.Found {
		t.Errorf("the migration wrote %v from lists that name no address a grant can hold:\n%s", node.Grants, all)
	}
	if strings.Contains(all, "migrated the member lists into the grants node") {
		t.Errorf("the run says it migrated a roster it derived no grant from:\n%s", all)
	}
	if !accessMarked(t, db) {
		t.Fatalf("the migration left no marker: an installation whose lists it READ and found nobody in is indistinguishable from one nobody has migrated, and the commands RS6c gates would never be checked on it:\n%s", all)
	}
	userPairAs(t, accessMember(t, "owner@example.com"))
	// The world is flagged managed here and not from the top, because this half
	// is about the roster's refusal and not about D1541's fence: the caps live in
	// the project's own budget database, so a project that is not managed is
	// refused before the access gate is reached (managed_require.go — the
	// sentence an ordinary installation answers with, and nothing about the
	// roster). The two marks put the gate's own sentence back within reach.
	markManagedProject(t, r)
	_, _, err = execute(t, "budget", "set", "--global", "--per-run", "3")
	accessRefused(t, err,
		"nothing was set",
		"setting the project's own caps needs admin at project scope",
		"(user:owner@example.com) hold nothing in the grants node")
	if v := db.Value(budget.PathCapsGlobal); v != nil {
		t.Errorf("the refused set wrote %s = %v", budget.PathCapsGlobal, v)
	}
}

// TestAMigrationThatCannotRecordItselfIsNotAFailure: the marker is IAM-protected
// exactly as the node is (both sit under config/admin, written over
// roles/firebasedatabase.admin), so the run that records a migrated installation
// can meet the same refusal the run that writes the node meets — and it answers
// it the same way (landMark, accessMarkNeedsAdmin): said out loud, not a failure.
//
// `fugaro update` is the whole upgrade (the HARD RULE), and the thing left undone
// here is a record, not a role: this installation's lists hold nobody the node
// could rank, so the apply carries them whatever the marker says and nothing in
// the run depended on the write. A run that failed here would stop the
// installation stage — and every stage after it — for a caller who is not one of
// the project's owners, which is the livelock the node's own refusal is written
// against. What it costs is the state this test leaves: an installation that has
// migrated reading as one nobody has migrated, until an owner's update records it.
func TestAMigrationThatCannotRecordItselfIsNotAFailure(t *testing.T) {
	noAgentSession(t)
	legacy := []string{"group:eng@example.com", "domain:example.com", "serviceAccount:auto@proj-1234.iam.gserviceaccount.com"}
	_, db := accessRig(t, legacy, legacy, legacy, legacy)
	db.Deny(accesslib.PathMigrated)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("a caller whose IAM refuses the marker's write made fugaro update fail: %v\n%s", err, all)
	}
	if v := db.Value(accesslib.PathMigrated); v != nil {
		t.Errorf("the marker is there though every write to it answered 401: %v", v)
	}
	for _, w := range []string{
		"roles/firebasedatabase.admin",
		"nothing in this run depends on it",
		"a project Owner runs `fugaro update`",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("the run does not say %q, so an operator whose installation stays unrecorded is told nothing:\n%s", w, all)
		}
	}
}

// TestUpdateDoesNotRebuildARevokedRoster: an installation whose last grant was
// revoked holds a node that is absent, which is the state one whose lists have
// never been migrated is in — and only the marker tells them apart
// (access.PathMigrated). The installation's own outputs cannot tell them apart
// either: a revocation takes the grant out of the node and writes no IAM, so the
// revoked member is still in the lists a migration would read, and a converge
// that took the absent node for an installation nobody has migrated would write
// them back — its operator's revocation undone, quietly, by the one command of
// the HARD RULE. The roles step reads the marker before it migrates (syncAccess),
// so the node stays as absent as it was found and the derive applies the empty
// roster the revocation made.
func TestUpdateDoesNotRebuildARevokedRoster(t *testing.T) {
	noAgentSession(t)
	operators := []string{"user:ops@example.com"}
	admins := []string{"user:root@example.com"}
	_, db := accessRig(t, operators, admins, operators, admins)
	db.Set(accesslib.PathMigrated, true)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("converging an installation whose last grant was revoked failed: %v\n%s", err, all)
	}
	if v := db.Value(accesslib.PathNode); v != nil {
		t.Errorf("the update wrote %v at the grants node: the members the outputs still hold are back, and the revocation they were taken out by is undone:\n%s", v, all)
	}
	if got := accessGrants(t, db); len(got) != 0 {
		t.Errorf("the grants node holds %v, want nobody: the installation's roster is the empty one the revocation left:\n%s", got, all)
	}
	if strings.Contains(all, "migrated the member lists into the grants node") {
		t.Errorf("the run says it migrated the lists into the node although the marker says the installation's roles have already moved there:\n%s", all)
	}
	if !strings.Contains(all, "the roster lacks user:root@example.com as admin") {
		t.Errorf("the run does not say the members its own list holds are not the node's, so a revocation the node records is applied without a word:\n%s", all)
	}
}

// accessMarked is the migration marker as the fake database holds it: whether
// this installation reads as one whose roles have moved out of the member lists.
func accessMarked(t *testing.T, db *gcpfake.RTDB) bool {
	t.Helper()
	cl, err := newBudgetClient(t.Context(), db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	marked, err := accesslib.Migrated(t.Context(), cl)
	if err != nil {
		t.Fatal(err)
	}
	return marked
}

// TestPlanIsEmptyForAPureRename: the rename moves the WORDS and not the IAM.
// Terraform's two variables are built from the roles' lists — `operators` from
// the admins', `launchers` from the operators' unioned with the admins'
// (launchersWithOperators, because the module reads everyone in `operators` as
// a launcher too: iam.tf:274 subtracts them from its launcher-only set) — and
// the migration writes exactly the pair the previous shape's config spelled:
// the old launcher list, plus the old operators. So the installation applies
// the same two variables as before, member for member, and the plan it makes
// of them is empty: nothing is added and nothing is revoked, which is what
// makes the migration a step an operator can run on a working installation.
//
// The plan itself is the module's, which the fake terraform cannot compute, so
// what this pins is the pair of variables the plan is a function of. The empty
// plan is also the path where the node is landed without a confirmation to
// stand behind (init.go's "No changes" branch): the migration is the one change
// of a run whose apply has nothing to do, and it is written there.
func TestPlanIsEmptyForAPureRename(t *testing.T) {
	operators := []string{"user:ops@example.com", "user:second@example.com"}
	admins := []string{"user:root@example.com"}
	r, db := accessRig(t, operators, admins, operators, admins)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("fugaro update did not converge the rename: %v\n%s", err, all)
	}
	if got := db.Value(accesslib.PathNode); got == nil {
		t.Fatalf("the migration wrote no node, so there is nothing for the rename to be:\n%s", all)
	}
	v := r.tfvars(t)
	// The previous shape's variables: `launchers` was the launcher list with
	// the operators in it, and `operators` was the operator list.
	wantLaunchers := append(slices.Clone(operators), admins...)
	slices.Sort(wantLaunchers)
	if got := members(v["launchers"]); !slices.Equal(got, wantLaunchers) {
		t.Errorf("the plan's launchers are %v, want %v: a member the previous shape's config did not carry is an IAM change the rename must not make\n%s", got, wantLaunchers, all)
	}
	if got := members(v["operators"]); !slices.Equal(got, admins) {
		t.Errorf("the plan's operators are %v, want %v: the admin list is the same list it always was\n%s", got, admins, all)
	}
	for _, w := range []string{"no longer", "lose that role"} {
		if strings.Contains(all, w) {
			t.Errorf("the rename dropped a member (%q in the account):\n%s", w, all)
		}
	}
}

// accessNodeDoc plants the grants node from grants, in the shape the fake
// stores and the reader decodes (`user`, `role`, `scope`): the state an
// installation whose roles have moved to the node is in. It is set rather than
// written through the writer because these tests are about what a run does with
// a node it finds.
func accessNodeDoc(grants ...accesslib.Grant) map[string]any {
	out := make([]map[string]any, 0, len(grants))
	for _, g := range grants {
		out = append(out, map[string]any{"user": g.User, "role": string(g.Role), "scope": g.Scope.String()})
	}
	return map[string]any{"grants": out}
}

// projectGrant is one project-scope grant: the only kind the migration and the
// two flags write.
func projectGrant(user string, role accesslib.Role) accesslib.Grant {
	return accesslib.Grant{User: user, Role: role, Scope: accesslib.Scope{Kind: accesslib.ScopeProject}}
}

// TestAMigrationTheCallerCannotWriteIsNotAFailure: the grants node sits under
// config/admin and carries `.write: false`, so only a caller holding
// roles/firebasedatabase.admin reaches it at all — the project's implicit
// admins (owners, editors, budget admins, F22/D1592), not every operator. The
// migration is therefore best-effort for exactly that caller: the refusal is
// said out loud, the node stays absent for a project Owner's next update, and
// the one command the user runs is not the command that failed
// (accessNeedsAdmin).
//
// What the write costs when it is refused is the record and not the roles: the
// step derived this run's lists from the migration's own computation, which is
// the installation's outputs, so the apply carries the installation's roster
// either way — and so does the file, which follows the derive. A stale copy of
// the lists on this machine is what the derive exists to override, so the run
// that cannot write the node is still not the run that applies the copy.
//
// The alternative is a livelock: `fugaro update` refused by a write only another
// door the same user runs can grant, which is the refusal the roles step's own
// doc names as the reason the migration is not refused on drift either.
func TestAMigrationTheCallerCannotWriteIsNotAFailure(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	admins := []string{"user:root@example.com"}
	r, db := accessRig(t, operators, admins, operators, admins)
	db.Deny(accesslib.PathNode)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("a caller whose IAM refuses the grants node's write made fugaro update fail: %v\n%s", err, all)
	}
	if got := db.Value(accesslib.PathNode); got != nil {
		t.Errorf("the node is there though every write to it answered 401: %v", got)
	}
	for _, w := range []string{
		"roles/firebasedatabase.admin",
		"it applies the installation's lists",
		"a project Owner runs fugaro update",
	} {
		if !strings.Contains(all, w) {
			t.Errorf("the run does not say %q, so an operator whose roles stayed put is told nothing:\n%s", w, all)
		}
	}
	// The lists this run applies are the installation's: the migration was
	// computed from its outputs either way, and the write that was refused is
	// the node's, not the roster's.
	v := r.tfvars(t)
	wantLaunchers := []string{"user:ops@example.com", "user:root@example.com"}
	if got := members(v["launchers"]); !slices.Equal(got, wantLaunchers) {
		t.Errorf("the plan's launchers are %v, want %v:\n%s", got, wantLaunchers, all)
	}
	if got := members(v["operators"]); !slices.Equal(got, admins) {
		t.Errorf("the plan's operators are %v, want %v:\n%s", got, admins, all)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the local config the run wrote does not load: %v\n%s", err, all)
	}
	// The file follows the derive: the admin operates too, so the operator list
	// is the two of them even though this machine's copy named the one.
	if got, want := lc.Terraform.Operators, []string{"user:ops@example.com", "user:root@example.com"}; !slices.Equal(got, want) {
		t.Errorf("the local config's operators are %v, want %v:\n%s", got, want, all)
	}
	if got := lc.Terraform.Admins; !slices.Equal(got, admins) {
		t.Errorf("the local config's admins are %v, want %v:\n%s", got, admins, all)
	}
}

// TestPlanOnlyWritesNoNodeAndLandsNoList: --plan-only is the door that creates
// nothing (update_managed.go's gateable and managedStage both ask the flag
// first), and every branch of the roles step writes. A preview of an
// installation at the previous shape therefore leaves the node absent — the
// state the installation is in, which is what a plan is a plan of — and the
// next update that runs migrates it. A run's own --operator is the same
// computation with the write left out (foldedNode): the plan names the roles
// this run would land, and the node keeps the ones it holds.
func TestPlanOnlyWritesNoNodeAndLandsNoList(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	t.Run("an installation at the previous shape", func(t *testing.T) {
		r, db := accessRig(t, operators, nil, operators, nil)
		before, err := os.ReadFile(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		out, errOut, err := executeStdin(t, "", "update", "--plan-only")
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("a plan of an installation at the previous shape failed: %v\n%s", err, all)
		}
		if got := db.Value(accesslib.PathNode); got != nil {
			t.Errorf("--plan-only migrated the installation's lists into the grants node: %v\n%s", got, all)
		}
		if after, err := os.ReadFile(r.cfg); err == nil && string(after) != string(before) {
			t.Errorf("--plan-only rewrote the local config:\n%s", after)
		}
	})
	t.Run("a run naming its own list", func(t *testing.T) {
		r, db := accessRig(t, operators, nil, operators, nil)
		db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:ops@example.com", accesslib.RoleOperator)))
		out, errOut, err := executeStdin(t, "", "update", "--plan-only", "--operator", "user:new@example.com")
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("a plan of a run naming its own --operator list failed: %v\n%s", err, all)
		}
		if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:ops@example.com (operator)"}) {
			t.Errorf("--plan-only landed this run's --operator list in the node: %v\n%s", got, all)
		}
		// The preview shows the roles it would land, which is the list the
		// operator named and not the one the node holds.
		v := r.tfvars(t)
		if got := members(v["launchers"]); !slices.Equal(got, []string{"user:new@example.com"}) {
			t.Errorf("the plan's launchers are %v, want this run's --operator list:\n%s", got, all)
		}
		if got := members(v["operators"]); len(got) != 0 {
			t.Errorf("the plan's operators are %v, want none: the run named only --operator\n%s", got, all)
		}
		// The member this run named is one this terminal was told about, and the
		// outputs hold them at no role: what the read reports is what the NODE
		// added, so the run's own flag is not one of its additions (heldAccess).
		if strings.Contains(all, "the grants node holds user:new@example.com") {
			t.Errorf("a member this run named on its own flag was reported as the grants node's own addition:\n%s", all)
		}
	})
}

// TestADeclinedRunLandsNoFlagList: the fold is a cloud write, and it belongs to
// the run's apply and not to its planning: a list named on the command line is
// landed by the installation root once the run is past its confirmation and
// about to apply (landFlagLists). A run whose confirmation is declined has
// changed nothing — the node included — so a change it never applied is not
// recorded as one that happened, and the next plain `fugaro update` by anyone
// does not apply it either.
//
// Mutation (fold in the roles step, as it was): the node holds the member the
// declined run named and this fails.
//
// With no terminal and no --ask, update applies what a terminal applies with
// nothing typed (D4424): the flag's member is announced (heldAccess), so the
// list lands. --ask with nobody to answer it is the declined run.
func TestADeclinedRunLandsNoFlagList(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	r, db := accessRig(t, operators, nil, operators, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:ops@example.com", accesslib.RoleOperator)))
	// The plan has changes, so the run reaches its confirmation instead of
	// reporting an installation that already matches.
	updating(t, r)
	out, errOut, err := executeStdin(t, "", "update", "--ask", "--operator", "user:new@example.com")
	all := accessOut(out, errOut, err)
	if err == nil || !(strings.Contains(all, "real terminal") || strings.Contains(all, "no terminal on its input")) {
		t.Fatalf("a run whose confirmation was not given did not stop: %v\n%s", err, all)
	}
	if calls := subcommands(r.calls(t)); slices.Contains(calls, "apply") {
		t.Errorf("a declined run applied the installation: %q\n%s", calls, all)
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:ops@example.com (operator)"}) {
		t.Errorf("the node holds %v, want the roster it held: a run that applied nothing may not have changed the roles\n%s", got, all)
	}
}

// TestANoTerminalRunLandsTheFlagList: update with no terminal applies what a
// terminal applies with nothing typed (D4424), and a member the run named on its
// own --operator is announced (heldAccess), so the run applies and lands the list.
func TestANoTerminalRunLandsTheFlagList(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	r, db := accessRig(t, operators, nil, operators, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:ops@example.com", accesslib.RoleOperator)))
	updating(t, r)
	out, errOut, err := executeStdin(t, "", "update", "--operator", "user:new@example.com")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("an update with no terminal refused what a terminal applies with nothing typed: %v\n%s", err, all)
	}
	if len(r.ran(t, "apply")) == 0 {
		t.Errorf("the run applied nothing:\n%s", all)
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:new@example.com (operator)"}) {
		t.Errorf("the node holds %v, want this run's --operator list\n%s", got, all)
	}
}

// TestAFlagListThatCannotBeLandedStopsTheRun: unlike the migration, a run's own
// --operator/--admin is a change to a role the user asked for, written where the
// roles live (foldFlagLists), and a change that cannot be written may not look
// applied. The run stops with the sentence that names the door out
// (accessFlagsNeedAdmin) — this is the roles step's only stopping branch — and
// the node keeps the roster it had.
func TestAFlagListThatCannotBeLandedStopsTheRun(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	_, db := accessRig(t, operators, nil, operators, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:ops@example.com", accesslib.RoleOperator)))
	db.Deny(accesslib.PathNode)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update", "--operator", "user:new@example.com")
	all := accessOut(out, errOut, err)
	if err == nil || exitCode(t, err) != ExitUserError {
		t.Fatalf("a run whose --operator list could not be written did not stop: %v\n%s", err, all)
	}
	for _, w := range []string{
		"the grants node cannot be written with your credentials",
		"roles/firebasedatabase.admin",
		"a project Owner runs this update",
	} {
		if !strings.Contains(ErrorText(err), w) {
			t.Errorf("the refusal does not say %q:\n%s", w, all)
		}
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:ops@example.com (operator)"}) {
		t.Errorf("the node holds %v, want the roster it held: the flag list was not written and may not look applied\n%s", got, all)
	}
}

// TestAFlagListThatIsNotAMemberIsRefused: the flags are the one list a run takes
// from a command line, so it has been through no member rule, and a `user:`
// entry that is not one address is refused naming the list it came from rather
// than dropped — a node written from part of a roster grants less than the
// installation does, which is a revocation nobody asked for (projectGrants).
// The node is left as it was: the fold computes before it writes.
func TestAFlagListThatIsNotAMemberIsRefused(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	_, db := accessRig(t, operators, nil, operators, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:ops@example.com", accesslib.RoleOperator)))
	out, errOut, err := executeStdin(t, "", "update", "--operator", "user:not-one-address")
	all := accessOut(out, errOut, err)
	if err == nil || exitCode(t, err) != ExitUserError {
		t.Fatalf("a --operator list holding an entry no grant can hold was not refused: %v\n%s", err, all)
	}
	for _, w := range []string{`the --operator list holds "user:not-one-address"`, "which is not a user IAM member"} {
		if !strings.Contains(ErrorText(err), w) {
			t.Errorf("the refusal does not say %q:\n%s", w, all)
		}
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:ops@example.com (operator)"}) {
		t.Errorf("the node holds %v, want the roster it held: a refused list may not be written in part\n%s", got, all)
	}
}

// TestARunGivesUpWhenEveryWriteLosesTheRace: two operators naming lists at once
// must not each land the other's picture, so the fold's write is conditional on
// the ETag the node was read with (F23) and a mismatch re-reads and folds again
// — but only three times. A writer that lands a change before every attempt
// (another machine's `fugaro user add`, run in the window each of this run's
// writes is in flight) leaves the run nothing to land, and it says so and stops
// rather than retrying forever: the roles it was asked for are not the roles the
// node holds, and a run that returned anyway would leave the user reading a
// change that never happened.
//
// The requests are the fake database's, held one at a time so this test can put
// the other writer's landing exactly inside each window: the three reads the run
// takes before the installation root's apply -- the roles step's, the derive the
// images edge's probe takes to ask whether the root is covered
// (installationRootCovered, D3475), and the derive the root itself takes for its
// own tfvars -- then the fold's own read, then a write and the re-read that
// follows it, three times. The fold is the installation root's and not the roles
// step's (landFlagLists): a list named on the command line is landed once the
// run is past its confirmation, and the read it is conditional on is the one
// taken there.
func TestARunGivesUpWhenEveryWriteLosesTheRace(t *testing.T) {
	operators := []string{"user:ops@example.com"}
	_, db := accessRig(t, operators, nil, operators, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:ops@example.com", accesslib.RoleOperator)))
	others := []string{"user:first@example.com", "user:second@example.com", "user:third@example.com"}

	stamps := make([]<-chan struct{}, 0, 10)
	release := make([]func(), 0, 10)
	for range 10 {
		stamped, rel := db.HoldNext(accesslib.PathNode)
		stamps = append(stamps, stamped)
		release = append(release, rel)
	}
	fakeTerminal(t)
	done := make(chan struct{})
	var out, errOut string
	var err error
	go func() {
		defer close(done)
		out, errOut, err = executeStdin(t, "", "update", "--operator", "user:new@example.com")
	}()
	// step waits for the request at i, or gives up on the run and releases
	// everything so it cannot outlive the test.
	step := func(i int, what string) {
		select {
		case <-stamps[i]:
		case <-time.After(30 * time.Second):
			for _, rel := range release {
				rel()
			}
			<-done
			t.Fatalf("the run never sent its %s to the grants node:\n%s", what, accessOut(out, errOut, err))
		}
	}
	for i, what := range []string{"roles step's read", "the images edge's derive read", "derive's read", "fold's read"} {
		step(i, what)
		release[i]()
	}
	for i, other := range others {
		step(4+2*i, "write of the flag list")
		// The other machine's own change lands while this run's write is in
		// flight, so the conditional write meets a node it did not read.
		db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(other, accesslib.RoleOperator)))
		release[4+2*i]()
		step(5+2*i, "re-read after the lost race")
		release[5+2*i]()
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("the run neither landed its list nor stopped:\n%s", accessOut(out, errOut, err))
	}
	all := accessOut(out, errOut, err)
	if err == nil || exitCode(t, err) != ExitUserError {
		t.Fatalf("a run that lost every race for the node did not stop: %v\n%s", err, all)
	}
	for _, w := range []string{"the grants node was written by another run every time this one tried", "--operator"} {
		if !strings.Contains(ErrorText(err), w) {
			t.Errorf("the refusal does not say %q:\n%s", w, all)
		}
	}
	// The node is the other writer's, and this run's list is in no list of it:
	// the run stopped instead of returning as if the roles had changed.
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:third@example.com (operator)"}) {
		t.Errorf("the node holds %v, want the last roster another run wrote:\n%s", got, all)
	}
}

// TestRevokeIsNotUndoneByAStaleDerive: the IAM lists are derived from the
// grants node and applied under Terraform's state lock, so a revoke landing
// between the read the roles step makes and the apply would be undone — the
// stale list would re-grant IAM to a member the node no longer holds (F29a).
// The derive the installation root takes for its own apply is what closes that
// window: it reads the node again, immediately before the tfvars its plan is
// built from, and the member revoked in between is not in the list that lands.
//
// The three reads are the fake database's, held apart so this test can land the
// revoke in exactly the window the finding names: the first hold is released
// with the node as it was (the roles step reads the member), the second is the
// images edge's own probe (installationRootCovered, D3475) reading the node to
// ask whether the root is covered, and the revoke lands while the third -- the
// apply's own derive -- is in flight.
func TestRevokeIsNotUndoneByAStaleDerive(t *testing.T) {
	operators := []string{"user:ops@example.com", "user:revoked@example.com"}
	r, db := accessRig(t, operators, nil, operators, nil)
	db.Set(accesslib.PathNode, map[string]any{"grants": []map[string]any{
		{"user": "user:ops@example.com", "role": "operator", "scope": "project"},
		{"user": "user:revoked@example.com", "role": "operator", "scope": "project"},
	}})
	fakeTerminal(t)
	// The first read is the door's own question, who the caller is.
	_, releaseRole := db.HoldNext(accesslib.PathNode)
	releaseRole()
	stampedStep, releaseStep := db.HoldNext(accesslib.PathNode)
	stampedEdge, releaseEdge := db.HoldNext(accesslib.PathNode)
	stampedApply, releaseApply := db.HoldNext(accesslib.PathNode)
	done := make(chan struct{})
	var out, errOut string
	var err error
	go func() {
		defer close(done)
		out, errOut, err = executeStdin(t, "", "update")
	}()
	<-stampedStep
	releaseStep()
	select {
	case <-stampedEdge:
	case <-time.After(10 * time.Second):
		releaseEdge()
		releaseApply()
		<-done
		t.Fatalf("the images edge never read the grants node: the run's stage order is not the one this test holds\n%s", out+errOut)
	}
	releaseEdge()
	select {
	case <-stampedApply:
	case <-time.After(10 * time.Second):
		// The run reached its apply without reading the node again: the list
		// it carries is the one the roles step read, and a revoke landing
		// after that read is re-granted by it.
		releaseApply()
		<-done
		t.Fatalf("the apply never read the grants node again: the lists it carries are the roles step's read\n%s", out+errOut)
	}
	// The other machine's `fugaro user rm` lands now, while this run's apply
	// is about to read the node for the lists it will carry.
	db.Set(accesslib.PathNode, map[string]any{"grants": []map[string]any{
		{"user": "user:ops@example.com", "role": "operator", "scope": "project"},
	}})
	releaseApply()
	<-done
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("fugaro update failed around the revoke: %v\n%s", err, all)
	}
	// The revoked member is in no list the run applied, and the run says so:
	// its own machine's copy named them.
	if got := members(r.tfvars(t)["launchers"]); !slices.Equal(got, []string{"user:ops@example.com"}) {
		t.Errorf("the plan's launchers are %v, want the revoked member gone: a list derived from a stale read re-grants the IAM that was just revoked\n%s", got, all)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the local config the run wrote does not load: %v\n%s", err, all)
	}
	if got := lc.Terraform.Operators; !slices.Equal(got, []string{"user:ops@example.com"}) {
		t.Errorf("the local config's operators are %v, want the revoked member gone:\n%s", got, all)
	}
	if !strings.Contains(all, "user:revoked@example.com") {
		t.Errorf("the run drops a member in silence:\n%s", all)
	}
	if got := grantLines(accessGrants(t, db)); !slices.Equal(got, []string{"user:ops@example.com (operator)"}) {
		t.Errorf("the apply wrote the node: %v — the derive reads it and never writes it\n%s", got, all)
	}
}

// TestAGrantTheInstallationNeverHeldNamesItself: the grants node is what an
// installation's roles are, and the one write it takes outside a run (a hand
// edit, `fugaro user`'s own door) is a grant nobody at this terminal made
// (update_access.go's heldAccess). The review screen does not list that member,
// so a plan granting them is not covered: the step names the grant in its own
// banner and then takes the confirmation every step takes (confirmNow, T7) —
// nothing is typed, the person at the terminal is the whole of the answer, and
// a run nobody is at applies nothing.
//
// The control is the same plan and the same node with the installation's own
// outputs holding the member: the run was told about them, and the same command
// applies the same plan with no banner about it.
func TestAGrantTheInstallationNeverHeldNamesItself(t *testing.T) {
	const held, extra = "user:ops@example.com", "user:new@example.com"
	node := accessNodeDoc(projectGrant(held, accesslib.RoleOperator), projectGrant(extra, accesslib.RoleOperator))
	t.Run("the node added a member", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, []string{held}, nil)
		db.Set(accesslib.PathNode, node)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_launcher", extra, "roles/storage.objectUser", "create"))
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, askYes, "update", "--ask")
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("a plan granting a member the review did not announce failed at a person's own terminal: %v\n%s", err, all)
		}
		if len(r.ran(t, "apply")) == 0 {
			t.Errorf("the run applied nothing:\n%s", all)
		}
		if !strings.Contains(all, "the grants node holds "+extra+", whom the installation's outputs do not") {
			t.Errorf("the run does not say which member the installation's outputs do not hold:\n%s", all)
		}
		if !strings.Contains(all, "granting "+extra+", which the review did not announce") {
			t.Errorf("the step does not name the grant itself:\n%s", all)
		}
		if strings.Contains(all, "Type ") {
			t.Errorf("the step asked for something to be typed:\n%s", all)
		}
	})
	t.Run("nobody at a terminal", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, []string{held}, nil)
		db.Set(accesslib.PathNode, node)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_launcher", extra, "roles/storage.objectUser", "create"))
		out, errOut, err := executeStdin(t, "", "update")
		all := accessOut(out, errOut, err)
		// D4428: with no terminal an unannounced grant still stops, in one line
		// naming the member and the terminal.
		if err == nil || !strings.Contains(ErrorText(err), "no terminal: ") || !strings.Contains(ErrorText(err), "would grant "+extra+", which the review did not announce; run fugaro update at the terminal") {
			t.Fatalf("a plan granting a member the review did not announce was confirmed with nobody at a terminal: %v\n%s", err, all)
		}
		if calls := subcommands(r.calls(t)); slices.Contains(calls, "apply") {
			t.Errorf("a run whose grant was not confirmed applied the installation: %q\n%s", calls, all)
		}
	})
	t.Run("the installation held the member", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, []string{held, extra}, nil)
		db.Set(accesslib.PathNode, node)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_launcher", extra, "roles/storage.objectUser", "create"))
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, "", "update")
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("a plan granting a member the installation's own outputs hold failed: %v\n%s", err, all)
		}
		if len(r.ran(t, "apply")) == 0 {
			t.Errorf("the run applied nothing:\n%s", all)
		}
		if strings.Contains(all, "which the review did not announce") || strings.Contains(all, "the grants node holds "+extra) {
			t.Errorf("a member the installation's own outputs hold was treated as the node's own addition:\n%s", all)
		}
	})
}

// TestAPromotionInTheNodeNamesItself: a write to the grants node by anyone holding
// roles/firebasedatabase.admin can RAISE a member the installation's own outputs hold
// as an operator to an admin, and the roles an admin's list carries are not an
// operator's: objectAdmin on the runs and state buckets, serviceAccountUser on the job
// accounts, the build submitter. That is a grant nobody at this terminal made, and the
// role the node holds is the whole of the difference — so the member the node raised is
// announced NOWHERE: the review does not list them, the cover a managed project's gate
// judges plans by refuses the plan that grants them, and the step that plans it names
// the grant in its banner (heldAccess) — while the member the outputs hold at that same
// role stays listed and silent, which is the control.
//
// The plan the fixture holds is the grant itself, one create: a real promotion's
// plan also deletes the member's two `launchers_only` grants (iam.tf:274), and
// tf.Guard asks about a delete on its own account — HardeningAllowDelete allows
// the pair only in the other direction, a demotion. What is pinned here is the
// cover and the banner, which is where the announcement is decided.
func TestAPromotionInTheNodeNamesItself(t *testing.T) {
	const ops = "user:ops@example.com"
	// The node holds the member at the role the ticket is about, and the outputs do not.
	node := accessNodeDoc(projectGrant(ops, accesslib.RoleAdmin))
	t.Run("the node raised an operator to an admin", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, []string{ops}, nil)
		db.Set(accesslib.PathNode, node)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"))
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, askYes, "update", "--ask")
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("a plan granting the role the node raised a member to failed at a person's own terminal: %v\n%s", err, all)
		}
		if !strings.Contains(all, "the grants node holds "+ops) {
			t.Errorf("the run says nothing about the member the node raised above what the installation's outputs hold:\n%s", all)
		}
		if !strings.Contains(all, "granting "+ops+", which the review did not announce") {
			t.Errorf("the admin's roles the node raised the member to are applied in silence:\n%s", all)
		}
	})
	t.Run("nobody at a terminal", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, []string{ops}, nil)
		db.Set(accesslib.PathNode, node)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"))
		out, errOut, err := executeStdin(t, "", "update")
		all := accessOut(out, errOut, err)
		if err == nil || !strings.Contains(all, "no terminal: ") || !strings.Contains(all, "run fugaro update at the terminal") {
			t.Fatalf("the role the node raised a member to was confirmed with nobody at a terminal: %v\n%s", err, all)
		}
		// The sentence the refusal comes after is the step's own, naming the member
		// and the role: without it the run would stop here for any step it cannot
		// confirm, which is why the run stopping is not on its own this test.
		if !strings.Contains(all, "granting "+ops+", which the review did not announce") {
			t.Errorf("the run stopped without naming the grant the node raised the member to:\n%s", all)
		}
		if calls := subcommands(r.calls(t)); slices.Contains(calls, "apply") {
			t.Errorf("a run whose raised role was not confirmed applied the installation: %q\n%s", calls, all)
		}
	})
	t.Run("a managed project's gate records it", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, []string{ops}, nil)
		db.Set(accesslib.PathNode, node)
		r.managedRuns(t, initProjectName, initProject)
		isolateGateCredentials(t)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"))
		t.Setenv(agentMarkers[0], "1")
		got, err := updateRun(t, r, "update")
		if err != nil {
			t.Fatalf("a managed project's gate refused a content rule D1545 makes a tripwire: %v\n%s", err, got)
		}
		// D1545 (T9): the cover tables record and warn rather than refuse, so
		// what has to hold is that the gate's record names the member for the
		// cover's own reason — not being on the review screen at the role the
		// plan grants them — under the tripwire's own line.
		if !strings.Contains(got, gateContentWarning) {
			t.Errorf("the gate applied the raised role without its tripwire line:\n%s", got)
		}
		if !strings.Contains(got, "grants to "+ops+", who is not on the review screen") {
			t.Errorf("the gate's record does not name the cover's own reason for the member:\n%s", got)
		}
	})
	t.Run("the installation held the member as an admin", func(t *testing.T) {
		r, db := accessRig(t, nil, nil, nil, []string{ops})
		db.Set(accesslib.PathNode, node)
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"))
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, "", "update")
		all := accessOut(out, errOut, err)
		if err != nil {
			t.Fatalf("a plan granting the role the installation's own outputs hold failed: %v\n%s", err, all)
		}
		if strings.Contains(all, "which the review did not announce") || strings.Contains(all, "the grants node holds "+ops) {
			t.Errorf("a member the installation's own outputs hold as an admin was treated as the node's own promotion:\n%s", all)
		}
	})
}

// TestAPromotionLandedAfterTheRolesStepNamesItself: the roles step reads the
// grants node once, and the installation root reads it again for the lists its
// own apply carries (F29a, deriveAccessAgain), so a promotion landing in between
// is in that apply's lists. The announcement is taken again with them (F29a's
// window one member further): the members the installation's own outputs hold at
// each role do not change while a run is in flight, the run's own lists do, and
// the member the node raised is announced nowhere — the step that plans them
// names the grant in its banner, exactly as it does for the member the roles
// step itself found, and a managed project's gate judges the plan by this same
// cover (TestAPromotionInTheNodeNamesItself).
//
// The two reads are the fake database's, held apart so this test can land the
// promotion in exactly that window: the first hold is released with the node as
// it was — the member is an operator the installation already holds, so the
// roles step announces them and nothing is said — and the raise lands while the
// second read is in flight. A run that re-derived its lists there without
// re-taking the announcement carries the admin's roles past the one
// confirmation the person at the terminal gave.
func TestAPromotionLandedAfterTheRolesStepNamesItself(t *testing.T) {
	const ops = "user:ops@example.com"
	r, db := accessRig(t, nil, nil, []string{ops}, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(ops, accesslib.RoleOperator)))
	updating(t, r)
	r.setPlanAt(t, "installation", grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"))
	fakeTerminal(t)
	stampedStep, releaseStep := db.HoldNext(accesslib.PathNode)
	stampedApply, releaseApply := db.HoldNext(accesslib.PathNode)
	done := make(chan struct{})
	var out, errOut string
	var err error
	go func() {
		defer close(done)
		out, errOut, err = executeStdin(t, askYes, "update", "--ask")
	}()
	<-stampedStep
	releaseStep()
	select {
	case <-stampedApply:
	case <-time.After(10 * time.Second):
		releaseApply()
		<-done
		t.Fatalf("the apply never read the grants node again: the lists it carries are the roles step's read\n%s", out+errOut)
	}
	// The other machine's write lands now, while this run's apply is about to read
	// the node for the lists it will carry: the operator the installation holds is
	// raised to an admin.
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(ops, accesslib.RoleAdmin)))
	releaseApply()
	<-done
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("fugaro update failed around the promotion: %v\n%s", err, all)
	}
	if got := members(r.tfvars(t)["operators"]); !slices.Equal(got, []string{ops}) {
		t.Fatalf("the plan's admins are %v, want the member the node raised: the apply carries the node's latest lists\n%s", got, all)
	}
	if !strings.Contains(all, "granting "+ops+", which the review did not announce") {
		t.Errorf("the admin's roles the node raised the member to are applied in silence: the announcement is the roles step's read, not the one the apply carries:\n%s", all)
	}
}

// TestTheReviewAnnouncesTheInstallationsMembersNotTheNodesAdditions: the review
// screen's lists and the cover the gate judges plans by are one answer
// (announced), and it is the members this run was told about — the
// installation's own outputs, and the lists the run named itself. A member only
// the node holds is in neither, which is what makes a plan granting them
// uncovered here and refused by a managed project's gate.
//
// A run that could not read the installation's outputs filters nothing and says
// so (accessAddsUnknown): it cannot tell the node's additions from the
// installation's members, and covering the node's whole roster is what it did
// before this read existed.
func TestTheReviewAnnouncesTheInstallationsMembersNotTheNodesAdditions(t *testing.T) {
	const held, extra, flagged = "user:ops@example.com", "user:new@example.com", "user:named@example.com"
	e := &initEngine{r: &initRun{o: &initOptions{}, accessHeld: []string{held, flagged}, accessHeldRead: true},
		lc: &localcfg.Config{Name: "aurora", Region: "us-east5"}}
	e.spec.Launchers = []string{extra, flagged, held}
	e.spec.Operators = []string{held}
	listed := e.cover().Listed
	if slices.Contains(listed, extra) {
		t.Errorf("the cover lists %s, a member only the grants node holds: one confirmation passed for the plan the review announced would be the whole agreement about this grant\nlisted: %v", extra, listed)
	}
	for _, want := range []string{held, flagged} {
		if !slices.Contains(listed, want) {
			t.Errorf("the cover does not list %s, a member this run was told about\nlisted: %v", want, listed)
		}
	}
	// The derive is not what this changes: the plan the run applies carries the
	// node's lists, and it is the review that does not announce the addition.
	if got := e.spec.Launchers; !slices.Equal(got, []string{extra, flagged, held}) {
		t.Errorf("the run's launchers are %v, want the node's lists: the roles the node holds are what an installation's roles are", got)
	}
	// A run that could not read the outputs filters nothing.
	blind := &initEngine{r: &initRun{o: &initOptions{}}, lc: &localcfg.Config{Name: "aurora", Region: "us-east5"}}
	blind.spec = e.spec
	if listed := blind.cover().Listed; !slices.Contains(listed, extra) {
		t.Errorf("a run that could not read the installation's outputs does not cover the node's roster, which is all it knows of the installation\nlisted: %v", listed)
	}
}

// heldDefaultProfileRig is the rig the two tests below share: an installation
// whose local config can no longer compose the shared job of its default
// profile — two GitHub repositories on two Apps, which is projectJobGitHubAppID's
// refusal — and whose own variables hold the job that profile deployed, which is
// what makes the profile a HELD one (heldDefaultProfiles).
//
// It is the pair of ordinary acts of S5's story read at the roles step: the
// installation holds the job `fugaro update` wrote for the profile, and nothing
// this machine's file says can compose it again. The grants node and its marker
// are absent, which is the state accessRig is and the state a migration whose
// write the caller's IAM refused leaves behind
// (TestAMigrationThatCannotRecordItselfIsNotAFailure) — the next run reads it as
// never-migrated and migrates.
func heldDefaultProfileRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := accessRig(t, []string{"user:ops@example.com"}, nil, []string{"user:ops@example.com"}, nil)
	lc := parseLocalConfigBytes(t, readFile(t, r.cfg))
	lc.Repos["acme/app"] = localcfg.Repo{Provider: "github", BaseBranch: "main", Workflows: []string{"ci"}, GitHubAppID: "111111111"}
	lc.Repos["acme/other"] = localcfg.Repo{Provider: "github", BaseBranch: "main", Workflows: []string{"ci"}, GitHubAppID: "222222222"}
	lc.JobShapes = map[string]config.JobShape{
		projectpolicy.DefaultJobShapeName: {CPU: 2, Memory: "8Gi"},
	}
	data, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	r.save(t)
	dir := r.root()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	vars, err := json.Marshal(map[string]any{"project_jobs": map[string]any{
		testutil.ProjectJobNamed(projectpolicy.DefaultJobShapeName, "github", ""): map[string]any{"profile": projectpolicy.DefaultJobShapeName},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, infra.VarsFile), vars, 0o600); err != nil {
		t.Fatal(err)
	}
	return r, db
}

// TestUpdateMigratesTheNodeWithAHeldDefaultProfile: the roles step and the held
// default profile meet in the same run, and the hold does not stop the step.
//
// The step is reached exactly when the node and its marker are both absent, and
// the state is a reachable one rather than a broken file: a migration whose
// write the caller's IAM refused leaves it, and the command's own account says
// so ("the next fugaro update by a project Owner records it"). A run that reads
// the marker, finds it unset and then composes its spec the plain way dies here
// — before any stage — with the two-GitHub-Apps sentence, whose remedy is a hand
// edit of fugaro.yaml, the second step CLAUDE.md's HARD RULE forbids; and the
// `fugaro update` that would converge is the very run that died.
//
// Mutation (run, restore): compose the spec with infra.Installation(e.lc,
// infra.InstallOptions{StateBucket: e.r.o.stateBucket}), the roles step's own
// composition before this, and this test is red with that sentence while every
// other test stays green.
func TestUpdateMigratesTheNodeWithAHeldDefaultProfile(t *testing.T) {
	_, db := heldDefaultProfileRig(t)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	all := accessOut(out, errOut, err)
	if err != nil {
		t.Fatalf("an installation holding the default profile's job is one fugaro update no longer converges: %v\n%s", err, all)
	}
	if got, want := grantLines(accessGrants(t, db)), []string{"user:ops@example.com (operator)"}; !slices.Equal(got, want) {
		t.Errorf("the grants node holds %v, want %v: the migration is the one step this run may not refuse\n%s", got, want, all)
	}
	// The root composes no per-account job (J5d-b15), so a config that cannot
	// compose the profile's job refuses nothing and there is no hold to say.
	if strings.Contains(all, "kept the shared job of") {
		t.Errorf("the run says it kept a shared job although the spec composes none:\n%s", all)
	}
}

// TestAGrantItCannotShowAnnouncedNeedsATerminal: a run that cannot read the
// installation's outputs cannot tell which grants the review announced, so with
// nobody at a terminal it refuses a member only the node holds, and at a
// terminal it warns and applies.
func TestAGrantItCannotShowAnnouncedNeedsATerminal(t *testing.T) {
	const held, extra = "user:ops@example.com", "user:new@example.com"
	rig := func(t *testing.T) *initRig {
		r, db := accessRig(t, nil, nil, []string{held}, nil)
		r.script["output"] = map[string]any{"exit": 1, "stderr": "Error: no outputs\n"}
		db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(held, accesslib.RoleOperator), projectGrant(extra, accesslib.RoleOperator)))
		updating(t, r)
		r.setPlanAt(t, "installation", grantChange("runs_launcher", extra, "roles/storage.objectUser", "create"))
		return r
	}
	t.Run("nobody at a terminal", func(t *testing.T) {
		r := rig(t)
		out, errOut, err := executeStdin(t, "", "update")
		all := accessOut(out, errOut, err)
		if err == nil || !strings.Contains(ErrorText(err), "no terminal: ") || !strings.Contains(ErrorText(err), "would grant "+extra+", which the review did not announce; run fugaro update at the terminal") {
			t.Fatalf("a grant the run could not show announced was applied with nobody at a terminal: %v\n%s", err, all)
		}
		if calls := subcommands(r.calls(t)); slices.Contains(calls, "apply") {
			t.Errorf("the refused run applied the installation: %q\n%s", calls, all)
		}
	})
	t.Run("at a terminal", func(t *testing.T) {
		r := rig(t)
		fakeTerminal(t)
		out, errOut, err := executeStdin(t, askYes, "update", "--ask")
		all := accessOut(out, errOut, err)
		// The fixture's outputs stay unreadable after the apply too, so the run
		// may still fail there; what matters is that the grant was applied.
		if err != nil && strings.Contains(ErrorText(err), "no terminal: ") {
			t.Fatalf("a grant at a person's own terminal was refused for want of one: %v\n%s", err, all)
		}
		if len(r.ran(t, "apply")) == 0 || !strings.Contains(all, accessAddsUnknown) {
			t.Errorf("the run did not apply with the warning:\n%s", all)
		}
	})
}

// TestAnUnreadableRunHoldsTheFlagsPerRole: with the outputs unreadable and nobody
// at a terminal, a member the run's own flags name is announced at the role the
// flags place them at and no other.
func TestAnUnreadableRunHoldsTheFlagsPerRole(t *testing.T) {
	const ops, fresh = "user:ops@example.com", "user:new@example.com"
	run := func(t *testing.T, node []accesslib.Grant, change planChange, args ...string) (*initRig, string, error) {
		r, db := accessRig(t, nil, nil, []string{ops}, nil)
		r.script["output"] = map[string]any{"exit": 1, "stderr": "Error: no outputs\n"}
		db.Set(accesslib.PathNode, accessNodeDoc(node...))
		updating(t, r)
		r.setPlanAt(t, "installation", change)
		out, errOut, err := executeStdin(t, "", append([]string{"update"}, args...)...)
		return r, accessOut(out, errOut, err), err
	}
	t.Run("the node raised a member the flags name as an operator", func(t *testing.T) {
		r, all, err := run(t, []accesslib.Grant{projectGrant(ops, accesslib.RoleAdmin)},
			grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"), "--operator", ops)
		if err == nil || !strings.Contains(ErrorText(err), "no terminal: ") || !strings.Contains(ErrorText(err), "would grant "+ops+", which the review did not announce") {
			t.Fatalf("the admin's role was applied to a member the flags name only as an operator: %v\n%s", err, all)
		}
		if slices.Contains(subcommands(r.calls(t)), "apply") {
			t.Errorf("the refused run applied the installation:\n%s", all)
		}
	})
	t.Run("a new member the flags name at the role the plan grants", func(t *testing.T) {
		r, all, err := run(t, []accesslib.Grant{projectGrant(ops, accesslib.RoleOperator), projectGrant(fresh, accesslib.RoleOperator)},
			grantChange("runs_launcher", fresh, "roles/storage.objectUser", "create"), "--operator", fresh)
		if err != nil && strings.Contains(ErrorText(err), "no terminal: ") {
			t.Fatalf("a member this run's own flags name was refused: %v\n%s", err, all)
		}
		if !slices.Contains(subcommands(r.calls(t)), "apply") {
			t.Errorf("the run did not apply:\n%s", all)
		}
	})
}

const viewEye = "user:Eye@Example.com"

// viewerRig is signInRig with a roster of viewEye at role (none when empty) and the
// admin, where installed are the viewers the outputs hold; nil is no such output.
func viewerRig(t *testing.T, role accesslib.Role, installed []string) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	r, db := signInRig(t)
	grants := []accesslib.Grant{projectGrant(signInAdmin, accesslib.RoleAdmin), projectGrant("user:Old@example.com", accesslib.RoleOperator)}
	if role != "" {
		grants = append(grants, projectGrant("user:Eye@example.com", role))
	}
	db.Set(accesslib.PathNode, accessNodeDoc(grants...))
	outs := map[string]any{"launchers": []string{signInOld, signInAdmin}, "operators": []string{signInAdmin}}
	if installed != nil {
		outs["viewers"] = installed
	}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, outs)}
	r.save(t)
	return r, db
}

// plannedViewers is the viewers of the update's plan.
func plannedViewers(t *testing.T, r *initRig) []string {
	t.Helper()
	if v := r.tfvars(t)["viewers"]; v != nil {
		return members(v)
	}
	return nil
}

// A project-wide viewer gets personal access only where nobody can sign in, and keeps
// it after: a plan that removes a person's grant nobody recorded stops the update.
func TestUpdateDerivesTheViewers(t *testing.T) {
	canonical := "user:Eye@example.com"
	for name, tc := range map[string]struct {
		role      accesslib.Role
		scope     string
		installed []string
		signIn    bool
		viewers   []string
		launches  bool
	}{
		"people sign in":                     {role: accesslib.RoleViewer, installed: []string{}, signIn: true},
		"nobody can sign in":                 {role: accesslib.RoleViewer, installed: []string{}, viewers: []string{canonical}},
		"an installation with no output":     {role: accesslib.RoleViewer, viewers: []string{canonical}},
		"granted, and people sign in now":    {role: accesslib.RoleViewer, installed: []string{viewEye}, signIn: true, viewers: []string{viewEye}},
		"granted, and made an operator":      {role: accesslib.RoleOperator, installed: []string{viewEye}, signIn: true, viewers: []string{viewEye}, launches: true},
		"granted, and made an admin":         {role: accesslib.RoleAdmin, installed: []string{viewEye}, viewers: []string{viewEye}, launches: true},
		"granted, and off the roster":        {installed: []string{viewEye}},
		"a viewer of some repositories":      {scope: "github/acme/api", role: accesslib.RoleViewer, installed: []string{}},
		"an admin of every repository":       {scope: "all-repos", role: accesslib.RoleAdmin, installed: []string{}},
		"an operator who never was a viewer": {role: accesslib.RoleOperator, installed: []string{}, launches: true},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := viewerRig(t, tc.role, tc.installed)
			if tc.scope != "" {
				db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(signInAdmin, accesslib.RoleAdmin), userStored(t, "user:Eye@example.com", tc.role, tc.scope)))
			}
			if tc.signIn {
				openSignIn(r, db)
			}
			launchers, _, out := signInUpdate(t, r)
			if got := plannedViewers(t, r); !slices.Equal(got, tc.viewers) {
				t.Errorf("the plan's viewers are %v, want %v:\n%s", got, tc.viewers, out)
			}
			if got := slices.ContainsFunc(launchers, func(m string) bool { return strings.EqualFold(m, viewEye) }); got != tc.launches {
				t.Errorf("the plan's launchers are %v:\n%s", launchers, out)
			}
		})
	}
}

// A promotion that spells the person another way keeps their rows, whose key is the
// installed spelling.
func TestAPromotedViewerKeepsTheInstalledSpelling(t *testing.T) {
	e := &initEngine{r: &initRun{o: &initOptions{operators: []string{"user:Eye@EXAMPLE.com"}, operatorsChanged: true}}, lc: &localcfg.Config{}}
	e.accessInstalled = &infra.InstallationOutputs{Launchers: []string{}, Operators: []string{}, Viewers: []string{viewEye}}
	e.deriveAccess(t.Context(), accesslib.Node{Grants: []accesslib.Grant{projectGrant("user:Eye@example.com", accesslib.RoleOperator)}})
	if !slices.Equal(e.spec.Viewers, []string{viewEye}) {
		t.Errorf("the viewers are %v, want %s", e.spec.Viewers, viewEye)
	}
}

// The commands that apply the installation without reading the roster plan no viewer
// away: a plan that did would be refused until somebody revoked a role they still have.
func TestApplyWithNoRosterKeepsTheViewers(t *testing.T) {
	outs := func(r *initRig) {
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"viewers": []string{viewEye}})}
		r.script["output@installation"] = r.script["output"]
		r.save(t)
	}
	check := func(t *testing.T, r *initRig, out string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := plannedViewers(t, r); !slices.Equal(got, []string{viewEye}) {
			t.Errorf("the plan's viewers are %v, want the installation's:\n%s", got, out)
		}
	}
	t.Run("apply", func(t *testing.T) {
		r := updateManagedRig(t)
		updating(t, r)
		outs(r)
		owed(t, initflow.Installation, apply.Change{Kind: apply.Setting, Key: "layer.defaults.agent.model"})
		out, errOut, err := executeStdin(t, "", "apply")
		check(t, r, out+errOut, err)
	})
	t.Run("project repos add", func(t *testing.T) {
		r := enrolRig(t)
		outs(r.initRig)
		out, errOut, err := r.enrol(t, enrolRepo)
		check(t, r.initRig, out+errOut, err)
	})
}

// A roster out of reach takes no viewer's access away.
func TestAnOutageKeepsTheViewers(t *testing.T) {
	r, db := viewerRig(t, accesslib.RoleViewer, []string{viewEye})
	db.Close()
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	if err := e.syncAccess(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.spec.Viewers, []string{viewEye}) {
		t.Errorf("the viewers are %v, want the installation's", e.spec.Viewers)
	}
}

// The review names the viewers the installation holds, and the gate accepts them.
func TestReviewAnnouncesTheViewers(t *testing.T) {
	e := &initEngine{r: &initRun{o: &initOptions{}, accessHeldRead: true}, lc: &localcfg.Config{}}
	e.spec.Viewers = []string{viewEye, signInNew}
	e.holdLists(infra.InstallationOutputs{Viewers: []string{viewEye}})
	if added := e.announceHeld(); !slices.Equal(added, []string{signInNew}) {
		t.Errorf("added = %v, want the new viewer alone", added)
	}
	lists := e.accessLists(t.Context())
	i := slices.IndexFunc(lists, func(a access) bool { return a.what == "viewers" })
	if i < 0 || !slices.Equal(lists[i].members, []string{viewEye}) {
		t.Errorf("the review lists %+v", lists)
	}
	e.spec.Viewers = nil
	if slices.ContainsFunc(e.accessLists(t.Context()), func(a access) bool { return a.what == "viewers" }) {
		t.Error("the review names viewers where there are none")
	}
}

const signInOld, signInAdmin, signInNew = "user:Old@Example.com", "user:root@example.com", "user:new@example.com"

// signInRig is an installation that grants one operator and one admin, spelled as it
// spells them, and whose roster names a new operator too.
func signInRig(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	noAgentSession(t)
	fakeTerminal(t)
	r, db := accessRig(t, []string{signInOld, signInAdmin}, []string{signInAdmin}, []string{signInOld, signInAdmin}, []string{signInAdmin})
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant("user:Old@example.com", accesslib.RoleOperator),
		projectGrant(signInAdmin, accesslib.RoleAdmin), projectGrant(signInNew, accesslib.RoleOperator)))
	return r, db
}

// signInUpdate is one update, and the launchers and admins its plan grants.
func signInUpdate(t *testing.T, r *initRig) (launchers, admins []string, out string) {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatal(accessOut(out, errOut, err))
	}
	v := r.tfvars(t)
	return members(v["launchers"]), members(v["operators"]), out + errOut
}

// openSignIn is a public service an update completed for computers.
func openSignIn(r *initRig, db *gcpfake.RTDB) {
	db.Set(mobileDeploymentPath, map[string]any{"serving": true, "config": "project: aurora", "services": []any{credentialsServiceURL}})
	r.run.SetServicePolicy(tf.MobileServiceName, gcpfake.Binding{Role: "roles/run.invoker", Members: []string{"allUsers"}})
}

// Where people sign in through the public service, a new operator is granted nothing,
// is named once, and is not said to lose a role. A second update plans the same.
func TestUpdateGrantsNothingToANewOperator(t *testing.T) {
	r, db := signInRig(t)
	openSignIn(r, db)
	for range 2 {
		launchers, admins, out := signInUpdate(t, r)
		if !slices.Equal(launchers, []string{signInOld, signInAdmin}) || !slices.Equal(admins, []string{signInAdmin}) {
			t.Errorf("the plan grants %v and %v", launchers, admins)
		}
		if !strings.Contains(out, "no cloud access for "+signInNew) || strings.Contains(out, "lose that role") {
			t.Errorf("the run says the wrong thing:\n%s", out)
		}
	}
}

// People the installation already grants keep it, and a role change or a removal still
// takes effect.
func TestUpdateKeepsPersonalGrantsOfPeopleWhoHaveThem(t *testing.T) {
	old := func(role accesslib.Role) accesslib.Grant { return projectGrant("user:Old@example.com", role) }
	root := projectGrant(signInAdmin, accesslib.RoleAdmin)
	for name, tc := range map[string]struct {
		roster            []accesslib.Grant
		launchers, admins []string
	}{
		"unchanged":           {[]accesslib.Grant{old(accesslib.RoleOperator), root}, []string{signInOld, signInAdmin}, []string{signInAdmin}},
		"removed":             {[]accesslib.Grant{root}, []string{signInAdmin}, []string{signInAdmin}},
		"now an admin":        {[]accesslib.Grant{old(accesslib.RoleAdmin), root}, []string{signInOld, signInAdmin}, []string{signInOld, signInAdmin}},
		"a new admin":         {[]accesslib.Grant{old(accesslib.RoleOperator), root, projectGrant(signInNew, accesslib.RoleAdmin)}, []string{signInOld, signInNew, signInAdmin}, []string{signInNew, signInAdmin}},
		"an admin, now lower": {[]accesslib.Grant{old(accesslib.RoleAdmin), projectGrant(signInAdmin, accesslib.RoleOperator)}, []string{signInOld, signInAdmin}, []string{signInOld}},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := signInRig(t)
			openSignIn(r, db)
			db.Set(accesslib.PathNode, accessNodeDoc(tc.roster...))
			launchers, admins, out := signInUpdate(t, r)
			slices.Sort(launchers)
			slices.Sort(admins)
			slices.Sort(tc.launchers)
			slices.Sort(tc.admins)
			if !slices.Equal(launchers, tc.launchers) || !slices.Equal(admins, tc.admins) {
				t.Errorf("the plan grants %v and %v, want %v and %v:\n%s", launchers, admins, tc.launchers, tc.admins, out)
			}
		})
	}
}

// Where a policy took the public binding away, or no update completed the service for
// computers, nobody can sign in, so a new operator is granted access as before. An answer that cannot be read is said for what it is.
func TestUpdatePolicyRefusalKeepsPersonalGrants(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*initRig, *gcpfake.RTDB)
		says bool
	}{
		"refused":        {func(r *initRig, _ *gcpfake.RTDB) { r.run.SetServicePolicy(tf.MobileServiceName) }, false},
		"not deployed":   {func(_ *initRig, db *gcpfake.RTDB) { db.Set(mobileDeploymentPath, nil) }, false},
		"not serving":    {func(_ *initRig, db *gcpfake.RTDB) { db.Set(mobileDeploymentPath+"/serving", false) }, false},
		"no config":      {func(_ *initRig, db *gcpfake.RTDB) { db.Set(mobileDeploymentPath+"/config", nil) }, false},
		"no services":    {func(_ *initRig, db *gcpfake.RTDB) { db.Set(mobileDeploymentPath+"/services", nil) }, false},
		"an unread node": {func(_ *initRig, db *gcpfake.RTDB) { db.Set(mobileDeploymentPath+"/config", 5) }, true},
		"unreadable":     {func(r *initRig, _ *gcpfake.RTDB) { r.run.FailPolicyOf = map[string]int{tf.MobileServiceName: 403} }, true},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := signInRig(t)
			openSignIn(r, db)
			tc.set(r, db)
			launchers, _, out := signInUpdate(t, r)
			if !slices.Contains(launchers, signInNew) || !slices.Contains(launchers, signInOld) {
				t.Errorf("the plan grants %v, want everybody:\n%s", launchers, out)
			}
			if got := strings.Contains(out, accessSignInUnread); got != tc.says {
				t.Errorf("the run says the wrong thing:\n%s", out)
			}
		})
	}
}

// TestUpdateAdminAddsPeopleOnly: --admin takes a group or a service account the
// installation already has as an admin, and no new one, whatever this machine's own list
// says. A refused run applies nothing and writes no role.
func TestUpdateAdminAddsPeopleOnly(t *testing.T) { adminAddsPeopleOnly(t, "update") }

// TestSetupAdminAddsPeopleOnly: setup over an installation that is there holds --admin
// to the same rule.
func TestSetupAdminAddsPeopleOnly(t *testing.T) { adminAddsPeopleOnly(t, "setup") }

func adminAddsPeopleOnly(t *testing.T, door string) {
	t.Helper()
	const root, person = "user:root@example.com", "user:new@example.com"
	const held, heldSA = "group:eng@example.com", "serviceAccount:ci@proj-1234.iam.gserviceaccount.com"
	const group, sa, operator = "group:new@example.com", "serviceAccount:new@proj-1234.iam.gserviceaccount.com", "group:ops@example.com"
	for name, tc := range map[string]struct {
		named   []string
		unread  bool
		refused string
	}{
		"a new group":                     {named: []string{root, group}, refused: fmt.Sprintf(accessAdminNotAPerson, "group new@example.com")},
		"a new service account":           {named: []string{root, sa}, refused: fmt.Sprintf(accessAdminNotAPerson, "serviceAccount new@proj-1234.iam.gserviceaccount.com")},
		"an operator group":               {named: []string{root, operator}, refused: fmt.Sprintf(accessAdminNotAPerson, "group ops@example.com")},
		"a new group beside a held one":   {named: []string{root, held, group}, refused: fmt.Sprintf(accessAdminNotAPerson, "group new@example.com")},
		"a group, the state unread":       {named: []string{root, held}, unread: true, refused: "the installation's admins are unreadable (terraform"},
		"a held group and account":        {named: []string{root, held, heldSA}},
		"a new person beside a held list": {named: []string{root, held, heldSA, person}},
	} {
		t.Run(name, func(t *testing.T) {
			noAgentSession(t)
			admins := []string{root, held, heldSA}
			r, db := accessRig(t, []string{root, operator}, append(slices.Clone(admins), group, sa), append(slices.Clone(admins), operator), admins)
			db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(root, accesslib.RoleAdmin)))
			happyInstallation(t, r)
			r.installationState(t)
			if tc.unread {
				r.script["output"] = map[string]any{"exit": 1, "stderr": "no outputs"}
				r.save(t)
			}
			fakeTerminal(t)
			args := []string{door}
			for _, m := range tc.named {
				args = append(args, "--admin", m)
			}
			out, errOut, err := executeStdin(t, askYes, args...)
			all := accessOut(out, errOut, err)
			if tc.refused == "" {
				var applied []string
				for _, m := range r.tfvars(t)["operators"].([]any) {
					applied = append(applied, m.(string))
				}
				if err != nil || !slices.Equal(applied, sortedMembers(tc.named)) {
					t.Errorf("err %v, applied the admins %v, want %v:\n%s", err, applied, sortedMembers(tc.named), all)
				}
				return
			}
			if ExitCode(err) != ExitUserError || !strings.Contains(ErrorText(err), tc.refused) {
				t.Fatalf("exit %d, want %q:\n%s", ExitCode(err), tc.refused, all)
			}
			if got := grantLines(accessGrants(t, db)); len(r.ran(t, "apply")) != 0 || !slices.Equal(got, []string{root + " (admin)"}) {
				t.Errorf("the refused run applied %d times and left the roles %v", len(r.ran(t, "apply")), got)
			}
		})
	}
}

// TestSetupAdminTakesAGroupWhereNothingWasApplied: a setup refuses a new group only
// where the state holds an installation with its admins.
func TestSetupAdminTakesAGroupWhereNothingWasApplied(t *testing.T) {
	const root, group = "user:root@example.com", "group:new@example.com"
	for name, tc := range map[string]struct {
		set     func(t *testing.T, r *initRig, e *initEngine)
		refused bool
	}{
		"an installation that is there":     {func(*testing.T, *initRig, *initEngine) {}, true},
		"a stale mark on a managed one":     {func(_ *testing.T, _ *initRig, e *initEngine) { e.lc.SetupPending = "installation" }, true},
		"--create-project on a managed one": {func(_ *testing.T, _ *initRig, e *initEngine) { e.r.o.createProject = true }, true},
		"--create-project on an unmarked one": {func(t *testing.T, r *initRig, e *initEngine) {
			r.unmarkedInstallation(t)
			e.r.o.createProject = true
		}, true},
		"no local config": {func(_ *testing.T, _ *initRig, e *initEngine) { e.old = nil }, false},
		"a first apply that never finished": {func(t *testing.T, r *initRig, e *initEngine) {
			r.unmarkedInstallation(t)
			e.lc.SetupPending = "installation"
		}, false},
		"no state bucket": {func(_ *testing.T, r *initRig, _ *initEngine) { r.gcs.RemoveBucket(initStateBucket) }, false},
		"a state that manages nothing": {func(t *testing.T, r *initRig, _ *initEngine) {
			r.script["show -json"] = map[string]any{"stdout": `{"format_version":"1.0"}`}
			r.save(t)
		}, false},
		"no outputs": {func(t *testing.T, r *initRig, _ *initEngine) {
			r.script["output"] = map[string]any{"stdout": `{}`}
			r.save(t)
		}, false},
		"no admins output": {func(t *testing.T, r *initRig, _ *initEngine) {
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"operators": nil})}
			r.save(t)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := accessRig(t, []string{root}, []string{root}, []string{root}, []string{root})
			r.installationState(t)
			e := rigEngine(t, r, &initOptions{door: setupDoor.name, admins: []string{root, group}, adminsChanged: true})
			e.old = []byte("name: " + initProjectName + "\n")
			tc.set(t, r, e)
			if err := e.refuseNewAdminsNotPeople(t.Context()); (err != nil) != tc.refused {
				t.Errorf("err = %v, want a refusal: %v", err, tc.refused)
			}
		})
	}
}

// TestSetupWithNoLocalConfigRecordsNoNewAdminGroup: the run that writes a new machine's
// config from an installation that is there refuses a new group before it writes one.
func TestSetupWithNoLocalConfigRecordsNoNewAdminGroup(t *testing.T) {
	const held, group = "group:eng@example.com", "group:new@example.com"
	for named, refused := range map[string]bool{held: false, group: true} {
		r := newInitRig(t)
		r.installationState(t)
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"operators": []string{held}})}
		r.script["show -json"] = map[string]any{"stdout": userStateJSON}
		r.save(t)
		e := newMachineEngine(t, r, &initOptions{door: setupDoor.name, yes: true, admins: []string{named}, adminsChanged: true})
		e.lc.Terraform.Admins = []string{named}
		e.r.w = io.Discard
		res, err := initflow.Run(t.Context(), []initflow.Stage{&preflightStage{e}, newInstallationStage(e)}, e.options())
		if err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(e.path)
		if (res.Failed != nil) != refused || (statErr != nil) != refused {
			t.Errorf("%s: failed %+v, config: %v, want a refusal: %v", named, res.Failed, statErr, refused)
		}
	}
}
