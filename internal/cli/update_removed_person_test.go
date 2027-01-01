package cli

//fugaro:labels update,user

// update_removed_person_test.go: an update removes the grants of a person whose
// removal is recorded (D3454), and of nobody else.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

// memberDelete is the plan's removal of one member's row.
func memberDelete(member string) planChange {
	return grantChange("state", member, "roles/storage.objectAdmin", "delete")
}

// signerDelete is the plan's removal of one admin's right to sign answers to phones.
func signerDelete(member string) planChange {
	return planChange{"address": `module.installation.google_kms_crypto_key_iam_member.mailbox_admin_signer["` + member + `"]`, "type": "google_kms_crypto_key_iam_member",
		"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{"member": member, "role": "projects/" + initProject + "/roles/fugaroMailboxSigner",
			"crypto_key_id": "projects/" + initProject + "/locations/us-central1/keyRings/fugaro-mailbox/cryptoKeys/fugaro-mailbox-consumer"}, "after": nil}}
}

// removedPersonRig is an installation whose roster is one admin, updated at a
// terminal or in a managed project's session, with changes to plan. The gate
// judges both; --plan-only is the guard's path.
func removedPersonRig(t *testing.T, managed bool, plan ...planChange) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	noAgentSession(t)
	userPairAs(t, revokeAdmin)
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

func removedPersonUpdate(t *testing.T, r *initRig, flags ...string) (string, error, bool) {
	t.Helper()
	oldSelf := selfCommand
	selfCommand = func() string { return "fugaro" }
	defer func() { selfCommand = oldSelf }()
	out, errOut, err := executeStdin(t, askYes, append([]string{"update"}, flags...)...)
	return accessOut(out, errOut, err), err, len(rootSubs(t, r, "installation", "apply")) > 0
}

func TestUpdateRemovesOnlyARecordedPersonsGrants(t *testing.T) {
	record := func(members ...string) any { return map[string]any{"removed": members} }
	bucket := planChange{"address": `module.installation.google_storage_bucket.home["` + revokeMember + `"]`, "type": "google_storage_bucket",
		"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{"name": "member", "member": revokeMember}, "after": nil}}
	const offboard = "run fugaro user offboard member@example.com, then update"
	for name, tc := range map[string]struct {
		plan    []planChange
		record  any
		deny    bool
		applied bool
		says    string
	}{
		"recorded":                       {plan: []planChange{memberDelete(revokeMember)}, record: record(revokeMember), applied: true},
		"recorded in another case":       {plan: []planChange{memberDelete("user:Member@example.com")}, record: record(revokeMember), applied: true},
		"an admin's right to sign":       {plan: []planChange{signerDelete(revokeMember)}, record: record(revokeMember), applied: true},
		"that right, nobody recorded":    {plan: []planChange{signerDelete(revokeMember)}, says: offboard},
		"nobody recorded":                {plan: []planChange{memberDelete(revokeMember)}, says: offboard},
		"another person recorded":        {plan: []planChange{memberDelete(revokeMember)}, record: record(revokeOther), says: offboard},
		"another person's row beside it": {plan: []planChange{memberDelete(revokeOther), memberDelete(revokeMember)}, record: record(revokeOther), says: offboard},
		"a bucket named after them":      {plan: []planChange{memberDelete(revokeMember), bucket}, record: record(revokeMember), says: "irreplaceable"},
		"a group":                        {plan: []planChange{memberDelete("group:eng@example.com")}, record: record(revokeMember), says: "irreplaceable"},
		"an unreadable record":           {plan: []planChange{memberDelete(revokeMember)}, record: record(revokeMember), deny: true, says: "removal record is unreadable"},
		"unreadable and not needed":      {plan: []planChange{grantChange("runs", revokeAdmin, "roles/storage.objectAdmin", "create")}, deny: true, applied: true},
	} {
		for _, managed := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", at a terminal", true: ", in a session"}[managed], func(t *testing.T) {
				r, db := removedPersonRig(t, managed, tc.plan...)
				if tc.record != nil {
					db.Set(PathRemoved, tc.record)
				}
				if tc.deny {
					db.DenyRead(PathRemoved)
				}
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

// TestUpdateAppliesAPromotion: an operator made an admin trades the launchers' two
// rows for the whole bucket's, which no command records as a removal.
func TestUpdateAppliesAPromotion(t *testing.T) {
	reader := grantChange("runs_reader", revokeMember, "roles/storage.objectViewer", "delete")
	launcher := grantChange("runs_launcher", revokeMember, "roles/storage.objectUser", "delete")
	for name, tc := range map[string]struct {
		plan    []planChange
		applied bool
	}{
		"promoted":               {plan: []planChange{reader, launcher, grantChange("runs", revokeMember, "roles/storage.objectAdmin", "create")}, applied: true},
		"nothing in their place": {plan: []planChange{reader, launcher}},
	} {
		for _, managed := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", at a terminal", true: ", in a session"}[managed], func(t *testing.T) {
				r, db := removedPersonRig(t, managed, tc.plan...)
				db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleAdmin)))
				if got, err, applied := removedPersonUpdate(t, r); applied != tc.applied {
					t.Fatalf("applied = %v, want %v: %v\n%s", applied, tc.applied, err, got)
				}
			})
		}
	}
	// --plan-only is the guard's path, which judges the plan where no gate does.
	r, db := removedPersonRig(t, false, reader, launcher, grantChange("runs", revokeMember, "roles/storage.objectAdmin", "create"))
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleAdmin)))
	if got, err, _ := removedPersonUpdate(t, r, "--plan-only"); err != nil {
		t.Fatalf("the guard refuses a promotion: %v\n%s", err, got)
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
			t.Run(name+map[bool]string{false: ", at a terminal", true: ", in a session"}[managed], func(t *testing.T) {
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

// TestUpdateGivesANewAdminTheStateBucket: an admin a person granted with `user
// grant` gets the state bucket from the next update, with no flag. One only this
// machine's list or the plan names does not, and an agent's session cannot record
// one.
func TestUpdateGivesANewAdminTheStateBucket(t *testing.T) {
	create := grantChange("state", revokeMember, "roles/storage.objectAdmin", "create")
	grant := []string{"grant", revokeMember, "--role", "admin", "--scope", "project"}
	for _, managed := range []bool{false, true} {
		t.Run(map[bool]string{false: "at a terminal", true: "in a session"}[managed], func(t *testing.T) {
			_, db := userPairRig(t, userPairLists{}, projectGrant(revokeAdmin, accesslib.RoleAdmin))
			userPairAs(t, revokeAdmin)
			if out, errOut, err := userCommand(t, grant...); err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			u, udb := removedPersonRig(t, managed, create)
			udb.Set(accesslib.PathNode, db.Value(accesslib.PathNode))
			got, err, applied := removedPersonUpdate(t, u)
			if !applied || err != nil {
				t.Fatalf("the update stopped: %v\n%s", err, got)
			}
			if !strings.Contains(got+namedLog(t, got), revokeMember) {
				t.Errorf("the update does not name whom it grants:\n%s", got)
			}
		})
	}
	for name, role := range map[string]accesslib.Role{"only the plan and the local list name them": "", "recorded as an operator": accesslib.RoleOperator} {
		t.Run(name, func(t *testing.T) {
			u, udb := removedPersonRig(t, true, create)
			lists := []string{revokeAdmin, revokeMember}
			config := strings.Replace(string(u.configNow(t)), "  operators: "+yamlList([]string{revokeAdmin}), "  operators: "+yamlList(lists), 1)
			if !strings.Contains(config, yamlList(lists)) {
				t.Fatalf("the local list was not changed:\n%s", config)
			}
			if err := os.WriteFile(u.cfg, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			if role != "" {
				udb.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, role)))
			}
			got, err, applied := removedPersonUpdate(t, u)
			if applied || !strings.Contains(got+namedLog(t, got), "on bucket "+initStateBucket) {
				t.Errorf("applied %v: %v\n%s", applied, err, got)
			}
		})
	}
	t.Run("an agent's session records nobody", func(t *testing.T) {
		_, db := userPairRig(t, userPairLists{}, projectGrant(revokeAdmin, accesslib.RoleAdmin))
		userPairAs(t, revokeAdmin)
		agentSession(t)
		if out, _, err := userCommand(t, grant...); err == nil {
			t.Errorf("an agent's session granted the admin role:\n%s", out)
		}
		if got := userNodeLines(t, db); !slices.Equal(got, []string{revokeAdmin + " (admin) at project"}) {
			t.Errorf("the refused grant wrote the node: %v", got)
		}
	})
}

// TestUpdateAdminFlagOnAManagedProject: a person's own `--admin` gives the new admin
// the state bucket in that same run, and an agent's session gives nobody anything.
func TestUpdateAdminFlagOnAManagedProject(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(map[bool]string{false: "at a terminal", true: "in a session"}[agent], func(t *testing.T) {
			u, _ := removedPersonRig(t, agent, grantChange("state", revokeMember, "roles/storage.objectAdmin", "create"))
			if !agent {
				u.managedRuns(t, initProjectName, initProject)
				isolateGateCredentials(t)
			}
			got, err, applied := removedPersonUpdate(t, u, "--admin", revokeAdmin, "--admin", revokeMember)
			if applied == agent || (err == nil) == agent {
				t.Fatalf("applied %v: %v\n%s", applied, err, got)
			}
			if all := got + namedLog(t, got); !agent && (!strings.Contains(all, "a grant on the state bucket to "+revokeMember) || strings.Contains(all, "which is not this run's")) {
				t.Errorf("the step does not name the grant as it is:\n%s", got)
			}
		})
	}
}

// TestUnrecordedRefusalNamesTheRoleStillHeld: somebody the roster still names is
// revoked, not offboarded.
func TestUnrecordedRefusalNamesTheRoleStillHeld(t *testing.T) {
	r, db := removedPersonRig(t, false, memberDelete(revokeMember))
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleOperator)))
	got, err, applied := removedPersonUpdate(t, r)
	if applied || err == nil || !strings.Contains(got, "user revoke "+revokeMember+" --role operator --scope project, then update") {
		t.Errorf("applied %v: %v\n%s", applied, err, got)
	}
}

// TestUpdatePlanOnlyJudgesAPersonsRemoval: the guard's own path, which the gate
// never reaches, reads the record and prints the same command.
func TestUpdatePlanOnlyJudgesAPersonsRemoval(t *testing.T) {
	for name, recorded := range map[string]bool{"recorded": true, "not recorded": false} {
		t.Run(name, func(t *testing.T) {
			r, db := removedPersonRig(t, false, memberDelete(revokeMember))
			if recorded {
				db.Set(PathRemoved, map[string]any{"removed": []string{revokeMember}})
			}
			got, err, _ := removedPersonUpdate(t, r, "--plan-only")
			if recorded != (err == nil) {
				t.Fatalf("recorded %v: %v\n%s", recorded, err, got)
			}
			if !recorded && !strings.Contains(got, "unrecorded removal; if meant, run fugaro user offboard member@example.com, then update") {
				t.Errorf("the refusal does not name the command:\n%s", got)
			}
		})
	}
}

// TestUpdateRefusesARemovedPersonAddedBack: the record of an earlier removal does
// not admit one of somebody the roster holds as an admin again.
func TestUpdateRefusesARemovedPersonAddedBack(t *testing.T) {
	r, db := removedPersonRig(t, false, memberDelete(revokeMember))
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleAdmin)))
	db.Set(PathRemoved, map[string]any{"removed": []string{revokeMember}})
	got, err, applied := removedPersonUpdate(t, r)
	if applied || err == nil || !strings.Contains(got, "user revoke "+revokeMember+" --role admin --scope project") {
		t.Errorf("applied %v: %v\n%s", applied, err, got)
	}
}

// TestUnrecordedRefusalOffboardsNobodyTheRosterNames: an offboarding would delete
// the rest of what they hold, so the guard's own refusal prints.
func TestUnrecordedRefusalOffboardsNobodyTheRosterNames(t *testing.T) {
	for _, flags := range [][]string{nil, {"--plan-only"}} {
		r, db := removedPersonRig(t, false, memberDelete(revokeMember))
		db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeAdmin, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleViewer)))
		got, err, applied := removedPersonUpdate(t, r, flags...)
		whole := got
		if flags == nil {
			whole += namedLog(t, got)
		}
		if applied || err == nil || strings.Contains(whole, "user offboard") || !strings.Contains(whole, "irreplaceable") {
			t.Errorf("%v: applied %v: %v\n%s", flags, applied, err, got)
		}
	}
}

// TestUnrecordedRefusalKeepsTheRunsProject: both printed commands act on the
// project this run updated, whatever another command would resolve.
func TestUnrecordedRefusalKeepsTheRunsProject(t *testing.T) {
	for name, tc := range map[string]struct {
		flags []string
		env   string
	}{
		"named":                      {flags: []string{"--project", initProjectName}},
		"two configured, none named": {env: initProjectName},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := removedPersonRig(t, false, memberDelete(revokeMember))
			if tc.env != "" {
				data, err := os.ReadFile(os.Getenv("FUGARO_CONFIG"))
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{initProjectName, "borealis"} {
					path, err := localcfg.ProjectPath(os.Getenv, name)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, bytes.ReplaceAll(data, []byte("name: "+initProjectName), []byte("name: "+name)), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("FUGARO_CONFIG", "")
				t.Setenv("FUGARO_PROJECT", tc.env)
			}
			got, _, applied := removedPersonUpdate(t, r, tc.flags...)
			left := leftFor(got, initflow.Installation, initflow.LeftCommand)
			for _, want := range []string{"fugaro user offboard member@example.com --project " + initProjectName, "fugaro update --project " + initProjectName} {
				if applied || !strings.Contains(left, want) {
					t.Errorf("applied %v; %q is not left:\n%s", applied, want, got)
				}
			}
		})
	}
}

// TestRecordingCommand: the command does no more than record the removal, or
// there is none.
func TestRecordingCommand(t *testing.T) {
	repos := accesslib.Grant{User: revokeMember, Role: accesslib.RoleAdmin, Scope: accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: []string{"github/acme/*"}}}
	admin := projectGrant(revokeAdmin, accesslib.RoleAdmin)
	for name, tc := range map[string]struct {
		grants []accesslib.Grant
		set    func(*testing.T, *gcpfake.RTDB, *initRun)
		want   string
	}{
		"not on the roster":      {grants: []accesslib.Grant{admin}, want: "fugaro user offboard member@example.com"},
		"an operator":            {grants: []accesslib.Grant{admin, projectGrant(revokeMember, accesslib.RoleOperator), repos}, want: "fugaro user revoke " + revokeMember + " --role operator --scope project"},
		"a viewer":               {grants: []accesslib.Grant{admin, projectGrant(revokeMember, accesslib.RoleViewer)}},
		"scoped to repositories": {grants: []accesslib.Grant{admin, repos}},
		"no roster":              {},
		"an unreadable roster":   {grants: []accesslib.Grant{admin}, set: func(_ *testing.T, db *gcpfake.RTDB, _ *initRun) { db.DenyRead(accesslib.PathNode) }},
		"the caller":             {grants: []accesslib.Grant{admin}, set: func(t *testing.T, _ *gcpfake.RTDB, _ *initRun) { userPairAs(t, "user:Member@example.com") }},
		"an unknown caller": {grants: []accesslib.Grant{admin}, set: func(t *testing.T, _ *gcpfake.RTDB, _ *initRun) {
			userCallerLookup = func(context.Context) (string, error) { return "", errors.New("no credential") }
		}},
		"a linked workspace member": {grants: []accesslib.Grant{admin}, set: func(t *testing.T, _ *gcpfake.RTDB, r *initRun) {
			r.lc.Workspace = "workspace-alpha"
			wu10Seams(t, wu8Rig(t, wu10LinkedMirror(t)))
		}},
		"a run given its config": {grants: []accesslib.Grant{admin}, set: func(_ *testing.T, _ *gcpfake.RTDB, r *initRun) { r.o.cloud.config = "/a b.yaml" },
			want: "fugaro user offboard member@example.com --config '/a b.yaml'"},
	} {
		t.Run(name, func(t *testing.T) {
			oldSelf := selfCommand
			selfCommand = func() string { return "fugaro" }
			t.Cleanup(func() { selfCommand = oldSelf })
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			userPairAs(t, revokeAdmin)
			db := gcpfake.NewRTDB(t)
			if tc.grants != nil {
				db.Set(accesslib.PathNode, accessNodeDoc(tc.grants...))
			}
			r := &initRun{o: &initOptions{}, lc: revokeRigConfig(t, db), projectName: initProjectName}
			if tc.set != nil {
				tc.set(t, db, r)
			}
			if got := r.recordingCommand(t.Context(), revokeMember); got != tc.want {
				t.Errorf("recordingCommand = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestUnexplainedGrantRemovalFitsItsLines: the whole refusal is one short line, and
// the step's own line stops at its first clause.
func TestUnexplainedGrantRemovalFitsItsLines(t *testing.T) {
	got := UnexplainedGrantRemoval("fugaro user revoke " + revokeMember + " --role operator --scope project --project " + initProjectName).Error()
	if len(got) > 140 {
		t.Errorf("%d characters: %s", len(got), got)
	}
	if short := report.Short(got); short != "unrecorded removal…" {
		t.Errorf("the step's line reads %q", short)
	}
}

// TestLoweredMembersReadsEveryRow: an admin row beside an older operator row takes
// nothing away, whichever comes first and however it is spelled.
func TestLoweredMembersReadsEveryRow(t *testing.T) {
	op, admin := projectGrant(revokeMember, accesslib.RoleOperator), projectGrant("user:Member@example.com", accesslib.RoleAdmin)
	for _, next := range [][]accesslib.Grant{{op, admin}, {admin, op}, {admin}} {
		if got := loweredMembers([]accesslib.Grant{admin, op}, next); len(got) != 0 {
			t.Errorf("%v lowers %v", next, got)
		}
	}
	if got := loweredMembers([]accesslib.Grant{op, admin}, []accesslib.Grant{op}); !slices.Equal(got, []string{admin.User}) {
		t.Errorf("a lost admin row lowers %v", got)
	}
}

// TestRecordedRemovalsNeedsTheRoster: which of the recorded people were added back
// is unknown without it.
func TestRecordedRemovalsNeedsTheRoster(t *testing.T) {
	db := gcpfake.NewRTDB(t)
	lc := revokeRigConfig(t, db)
	lc.Budget.FirebaseProject = initProject
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": lc.Name, "gcp_project": lc.GCPProject, "version": 1})
	db.Set(budget.PathProject, lc.Name)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(revokeOther, accesslib.RoleAdmin), projectGrant(revokeMember, accesslib.RoleOperator)))
	db.Set(PathRemoved, map[string]any{"removed": []string{"user:Keep@example.com", revokeMember}})
	if got, err := recordedRemovals(t.Context(), lc); err != nil || !slices.Equal(got, []string{revokeMember}) {
		t.Errorf("recordedRemovals = %v, %v; want %s alone", got, err, revokeMember)
	}
	db.DenyRead(accesslib.PathNode)
	if got, err := recordedRemovals(t.Context(), lc); err == nil {
		t.Errorf("an unreadable roster answered %v", got)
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
	lc.Budget.FirebaseProject = initProject
	db.Set(PathRemoved, map[string]any{"removed": []string{revokeMember}})
	db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "other", "gcp_project": "other-1", "version": 1})
	db.Set(budget.PathProject, "other")
	if got, err := recordedRemovals(t.Context(), lc); err == nil || !strings.Contains(err.Error(), "other") {
		t.Errorf("another installation's record was read: %v, %v", got, err)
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
