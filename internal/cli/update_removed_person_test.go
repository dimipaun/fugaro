package cli

//fugaro:labels update,user

// update_removed_person_test.go: an update removes the grants of a person whose
// removal is recorded (D3454), and of nobody else.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// memberDelete is the plan's removal of one member's row.
func memberDelete(member string) planChange {
	return grantChange("state", member, "roles/storage.objectAdmin", "delete")
}

// removedPersonRig is an installation whose roster is one admin, on the guard's
// path or the managed gate's, with an update that has changes to plan.
func removedPersonRig(t *testing.T, managed bool, plan ...planChange) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	noAgentSession(t)
	both := []string{revokeAdmin}
	r, db := accessRig(t, both, both, both, both)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin)))
	if managed {
		r.managedRuns(t, initProjectName, initProject)
		t.Setenv("CLAUDECODE", "1")
		isolateGateCredentials(t)
	} else {
		fakeTerminal(t)
	}
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.setPlanAt(t, "installation", plan...)
	r.save(t)
	return r, db
}

func removedPersonUpdate(t *testing.T, r *initRig) (string, error, bool) {
	t.Helper()
	out, errOut, err := executeStdin(t, askYes, "update")
	return accessOut(out, errOut, err), err, len(rootSubs(t, r, "installation", "apply")) > 0
}

func TestUpdateRemovesOnlyARecordedPersonsGrants(t *testing.T) {
	record := func(members ...string) any { return map[string]any{"removed": members} }
	bucket := planChange{"address": `module.installation.google_storage_bucket.home["` + revokeMember + `"]`, "type": "google_storage_bucket",
		"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{"name": "member", "member": revokeMember}, "after": nil}}
	const offboard = "run fugaro user offboard member@example.com, then update again"
	for name, tc := range map[string]struct {
		plan    []planChange
		record  any
		deny    bool
		applied bool
		says    string
	}{
		"recorded":                       {plan: []planChange{memberDelete(revokeMember)}, record: record(revokeMember), applied: true},
		"recorded in another case":       {plan: []planChange{memberDelete("user:Member@example.com")}, record: record(revokeMember), applied: true},
		"nobody recorded":                {plan: []planChange{memberDelete(revokeMember)}, says: offboard},
		"another person recorded":        {plan: []planChange{memberDelete(revokeMember)}, record: record(revokeOther), says: offboard},
		"another person's row beside it": {plan: []planChange{memberDelete(revokeOther), memberDelete(revokeMember)}, record: record(revokeOther), says: offboard},
		"a bucket named after them":      {plan: []planChange{memberDelete(revokeMember), bucket}, record: record(revokeMember), says: "irreplaceable"},
		"a group":                        {plan: []planChange{memberDelete("group:eng@example.com")}, record: record(revokeMember), says: "irreplaceable"},
		"an unreadable record":           {plan: []planChange{memberDelete(revokeMember)}, record: record(revokeMember), deny: true, says: "removal record is unreadable"},
		"unreadable and not needed":      {plan: []planChange{grantChange("state", revokeAdmin, "roles/storage.objectAdmin", "create")}, deny: true, applied: true},
	} {
		for _, managed := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", guard", true: ", gate"}[managed], func(t *testing.T) {
				r, db := removedPersonRig(t, managed, tc.plan...)
				if tc.record != nil {
					db.Set(PathRemoved, tc.record)
				}
				if tc.deny {
					db.DenyRead(PathRemoved)
				}
				oldSelf := selfCommand
				selfCommand = func() string { return "fugaro" }
				t.Cleanup(func() { selfCommand = oldSelf })
				got, err, applied := removedPersonUpdate(t, r)
				if applied != tc.applied {
					t.Fatalf("applied = %v, want %v: %v\n%s", applied, tc.applied, err, got)
				}
				if tc.applied {
					return
				}
				if err == nil || !strings.Contains(got+namedLog(t, got), tc.says) {
					t.Errorf("the refusal does not say %q: %v\n%s", tc.says, err, got)
				}
				if left := leftFor(got, initflow.Installation, initflow.LeftCommand); managed && tc.says == offboard && !strings.Contains(left, "fugaro user offboard member@example.com") {
					t.Errorf("the owner is not left the command: %q\n%s", left, got)
				}
			})
		}
	}
}

// TestUpdateAfterEachRemovalCommand runs the command that takes the role and then
// the update that plans the removal of the person's rows.
func TestUpdateAfterEachRemovalCommand(t *testing.T) {
	for name, args := range map[string][]string{
		"revoke":   {"revoke", revokeMember, "--role", "admin", "--scope", "project"},
		"demotion": {"grant", revokeMember, "--role", "operator", "--scope", "project"},
	} {
		for _, managed := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", guard", true: ", gate"}[managed], func(t *testing.T) {
				_, db := userPairRig(t, userPairLists{}, projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleAdmin))
				userPairAs(t, revokeAdmin)
				if out, errOut, err := userCommand(t, args...); err != nil {
					t.Fatalf("%v\n%s%s", err, out, errOut)
				}
				u, udb := removedPersonRig(t, managed, memberDelete(revokeMember))
				udb.Set(accesslib.PathNode, db.Value(accesslib.PathNode))
				udb.Set(PathRemoved, db.Value(PathRemoved))
				if got, err, applied := removedPersonUpdate(t, u); !applied {
					t.Errorf("the update stopped: %v\n%s", err, got)
				}
			})
		}
	}
}

// TestUnrecordedRefusalNamesTheRoleStillHeld: somebody the roster still names is
// revoked, not offboarded.
func TestUnrecordedRefusalNamesTheRoleStillHeld(t *testing.T) {
	r, db := removedPersonRig(t, false, memberDelete(revokeMember))
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleOperator)))
	got, err, applied := removedPersonUpdate(t, r)
	if applied || err == nil || !strings.Contains(got, "user revoke "+revokeMember+" --role operator --scope project, then update again") {
		t.Errorf("applied %v: %v\n%s", applied, err, got)
	}
}

// TestUnrecordedPeopleReadsRemovalsOfPeopleAlone: the record is read for these
// members and no others.
func TestUnrecordedPeopleReadsRemovalsOfPeopleAlone(t *testing.T) {
	row := func(typ, member string, actions ...string) tf.ResourceChange {
		return tf.ResourceChange{Type: typ, Change: tf.Change{Actions: actions, Before: map[string]any{"member": member}}}
	}
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		row("google_project_iam_member", revokeOther, "update"),
		row("google_project_iam_member", "group:eng@example.com", "delete"),
		row("google_storage_bucket", revokeOther, "delete"),
		row("google_project_iam_member", revokeMember, "delete"),
		row("google_storage_bucket_iam_member", revokeMember, "delete"),
		row("google_storage_bucket_iam_member", revokeOther, "delete", "create"),
	}}
	if got := unrecordedPeople(p, nil); !slices.Equal(got, []string{revokeMember}) {
		t.Errorf("unrecordedPeople = %v, want %s alone", got, revokeMember)
	}
	if got := unrecordedPeople(p, []string{revokeMember}); len(got) != 0 {
		t.Errorf("a recorded person is still unrecorded: %v", got)
	}
}

// TestRecordedRemovalsRefusesAnotherInstallationsDatabase: its record is about
// somebody else's people.
func TestRecordedRemovalsRefusesAnotherInstallationsDatabase(t *testing.T) {
	db := gcpfake.NewRTDB(t)
	lc := revokeRigConfig(t, db)
	db.Set(PathRemoved, map[string]any{"removed": []string{revokeMember}})
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "other", "gcp_project": "other-1", "version": 1})
	db.Set(budget.PathProject, "other")
	if got, err := recordedRemovals(t.Context(), lc); err == nil {
		t.Errorf("another installation's record was read: %v", got)
	}
}

// TestManagedApplyReadsTheRemovalRecord: the agent-authored root is judged with
// the same record, and one that cannot be read stops only a removal.
func TestManagedApplyReadsTheRemovalRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		record  string
		deny    bool
		action  string
		applied bool
	}{
		"recorded":                  {revokeMember, false, "delete", true},
		"another person":            {revokeOther, false, "delete", false},
		"unreadable":                {revokeMember, true, "delete", false},
		"unreadable and not needed": {revokeMember, true, "create", true},
	} {
		t.Run(name, func(t *testing.T) {
			r, root, _ := managedOpenGateRig(t)
			agentSession(t)
			managedCleanInventory(t, r)
			db := gcpfake.NewRTDB(t)
			db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
			db.Set(budget.PathProject, initProjectName)
			db.Set(PathRemoved, map[string]any{"removed": []string{tc.record}})
			if tc.deny {
				db.DenyRead(PathRemoved)
			}
			r.appendConfig(t, "budget: { mode: observe, rtdb_url: "+db.URL+", firebase_project: "+initProject+" }\n")
			row := map[string]any{"project": initProject, "role": "roles/logging.viewer", "member": revokeMember}
			change := map[string]any{"actions": []string{tc.action}, "before": row, "after": nil}
			if tc.action == "create" {
				change["before"], change["after"] = nil, row
			}
			b, err := json.Marshal(map[string]any{"format_version": "1.2",
				"configuration": map[string]any{"provider_config": map[string]any{"google": map[string]any{
					"name": "google", "full_name": "registry.terraform.io/hashicorp/google",
					"expressions": map[string]any{"project": map[string]any{"constant_value": initProject}}}}},
				"resource_changes": []any{map[string]any{"address": "module.managed.google_project_iam_member.reader", "mode": "managed",
					"type": "google_project_iam_member", "name": "reader", "provider_name": "registry.terraform.io/hashicorp/google", "change": change}}})
			if err != nil {
				t.Fatal(err)
			}
			r.script["show"] = map[string]any{"stdout": string(b)}
			r.save(t)
			out, errOut, err := execute(t, "managed", "apply", root)
			if (err == nil) != tc.applied {
				t.Fatalf("applied = %v, want %v: %v\n%s", err == nil, tc.applied, err, out+errOut)
			}
			if !tc.applied && !strings.Contains(ErrorText(err)+errOut, "irreplaceable") {
				t.Errorf("refused for something else: %v\n%s", err, errOut)
			}
			if said := strings.Contains(errOut, "the removal record is unreadable"); said != tc.deny {
				t.Errorf("the unreadable record is said = %v, want %v:\n%s", said, tc.deny, errOut)
			}
		})
	}
}
