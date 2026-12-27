package cli

//fugaro:labels update

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// update_managed_test.go: `fugaro update`'s steps under the managed gate (M1,
// D1016). What each test is for is said where it stands; the shape they share
// is updateRig (a release, a state bucket, a checkout-less working directory)
// in a managed project — both marks — with a coding agent's session present,
// which is the only session in which the gate is read at all.
//
// Every one of them is hermetic: gcpfake's GCS, Resource Manager and Secret
// Manager, the fake terraform on PATH, t.TempDir(), and credentials read off a
// path that does not exist so a developer's own Application Default
// Credentials can never decide what a record names.

// updateManagedRig is updateRig in a managed project with a coding agent's
// session: the two marks (the runs bucket's object and the project's label),
// the credentials isolated, and the marker set.
func updateManagedRig(t *testing.T) *initRig {
	t.Helper()
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	return r
}

// isolateGateCredentials is what a record is written with: no credentials file
// to read an address out of, and the person the credentials in force belong to
// answered by this test rather than by a network call. The day is fixed too, so
// the records a test reads back are the day's own.
func isolateGateCredentials(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(dir, "no-application-default-credentials.json"))
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(dir, "gcloud"))
	oldUser := authenticatedUser
	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return managedGateUser, nil }
	t.Cleanup(func() { authenticatedUser = oldUser })
	oldNow := managedGateNow
	managedGateNow = func() time.Time { return managedGateTestNow }
	t.Cleanup(func() { managedGateNow = oldNow })
	// And the program's name, which a record's command field starts with: the
	// test binary's own path is not what any of these assertions are about.
	oldSelf := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = oldSelf })
}

// updating makes the run behave as an update of an installation that has work
// to do: the plan reports changes, which is what puts a step in front of the
// gate at all.
//
// The workspace's own root is the one exception, and it is scripted apart. The
// changes above are the INSTALLATION's plan, and that is the fixture this rig
// scripts for every root; the workspace root's own cover refuses it by name
// (tf.WorkspaceNotCovered, workspace_create.go). What that root answers here is
// the converged state — the account and its one grant are already there — so a
// run whose config declares a workspace passes the stage and reaches the
// stages behind it, which is what the tests this rig serves are about. A test
// that is about that root builds its own rig (workspace_create_test.go).
func updating(t *testing.T, r *initRig) {
	t.Helper()
	r.script["plan"] = map[string]any{"exit": 2}
	r.script["plan@workspace"] = map[string]any{"exit": 0}
	r.save(t)
}

// updateRun is one `fugaro update` in a rig's world, as one string: the
// account it printed, whatever went to stderr, and the error's own text.
func updateRun(t *testing.T, r *initRig, args ...string) (string, error) {
	t.Helper()
	out, errOut, err := executeStdin(t, "", args...)
	if err != nil {
		out += ErrorText(err)
	}
	return out + errOut, err
}

// audits reads the day's records back through the reader a surface uses, so a
// test asserts about what doctor and report would print.
func audits(t *testing.T, r *initRig) []managedmode.AuditRecord {
	t.Helper()
	got, err := managedmode.ListAuditRecords(context.Background(), managedStorage(t, r.gcs), initRunsBucket, managedmode.AuditDate(managedGateTestNow))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// leftFor is one stage's left-for-you as it was printed, "" when it printed
// none: the "left for you (<stage>, <kind>): <text>" line and the indented
// command lines under it, joined by newlines. The shape is internal/initflow's
// (loop.left and Loop.finish), so a test that reads it here is reading what
// the person does.
func leftFor(got, stage string, kind initflow.LeftKind) string {
	lines := strings.Split(got, "\n")
	head := "left for you (" + stage + ", " + string(kind) + "): "
	for i, line := range lines {
		if !strings.HasPrefix(line, head) {
			continue
		}
		block := []string{line}
		for j := i + 1; j < len(lines) && strings.HasPrefix(lines[j], "    "); j++ {
			block = append(block, strings.TrimSpace(lines[j]))
		}
		return strings.Join(block, "\n")
	}
	return ""
}

// stepLineInLog is a step's own line as the log holds it, whole: the terminal
// gets the brief account (report.Brief), one clause of a reason, and the log
// the step points at holds the rest — so a test asserting what a refusal says
// reads it there, on the same step's line. The head names the stage by its ID
// here: the log line carries the ID while the account's own carries the stage's
// plain-words name (D3435), which is reachedLeftStep's other half.
func stepLineInLog(t *testing.T, got, head string) string {
	t.Helper()
	log := namedLog(t, got)
	for _, l := range strings.Split(log, "\n") {
		if strings.HasPrefix(l, head) {
			return l
		}
	}
	t.Fatalf("the log holds no line starting %q, so the step's whole sentence is out of reach:\n%s", head, log)
	return ""
}

// reachedLeftStep is the whole line of a step the gate left for the owner. The
// account names the stage in plain words and the log the line is read from
// carries its ID, so the two are spelled apart here (D3435) — and a run whose
// account does not hold the line is failed on, because that is what says the
// run reached the stage at all.
func reachedLeftStep(t *testing.T, got, stage string) string {
	t.Helper()
	if !strings.Contains(got, markLeft+" "+initflow.DisplayName(stage)+":") {
		t.Fatalf("the run did not reach the %s stage, so nothing here was judged:\n%s", stage, got)
	}
	return stepLineInLog(t, got, markLeft+" "+stage+":")
}

// T9's red step (D1545), and the one that says what this gate is now: a
// managed project, a coding agent's session, and plans whose only rules are the
// cover tables' — a grant to a member no list holds, and one that grants the
// world. D1545 turns what they say into a record-and-warn: the step APPLIES, and
// the rules that fired reach the session and the record instead of the refusal
// they used to be.
//
// What this pins is the pair the ruling is a bet on. A gate that kept refusing
// fails here, and so does one that applied the plan without recording what the
// tables did not announce: the warning an owner reads afterwards is the whole
// of the control the tables still are (the second half of the ruling, "harden
// the record", is TestDoctorFlagsAnOutOfTableGrant's).
//
// The two arms are the two shapes content arrives in, and since DG1a both are
// creates: a grant the table does not hold, and a member it does not list. A
// removal is not a shape it arrives in any more — what a plan DELETES is
// decided by the class table (rule 1, D3427/D3430), so a person's grant removed
// is refused for the class
// (TestUpdateManagedConvergesTheLauncherGrantUpgrade's second arm) and a
// recreatable removal is admitted with nothing said about it at all.
//
// Neither arm is refused, so there is no left-for-you and no command here: what
// the owner has is the record.
func TestUpdateManagedOutOfTableGrantAppliesAndIsRecorded(t *testing.T) {
	const a = "user:a@example.com"
	for _, tc := range []struct {
		name string
		plan planChange
	}{
		{"a create of a grant no list holds", grantChange("state", a, "roles/storage.objectAdmin", "create")},
		{"a create whose member no list holds", outsiderCreate()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address := tc.plan["address"].(string)
			r := updateManagedRig(t)
			updating(t, r)
			r.setPlan(t, tc.plan)

			got, err := updateRun(t, r, "update")
			if err != nil {
				t.Fatalf("a plan whose rules are the cover tables' was refused, and D1545 records and warns them instead: %v\n%s", err, got)
			}
			if strings.Contains(got, managedmode.NotConverged) {
				t.Errorf("the session reads the gate's refusal for a plan it admitted:\n%s", got)
			}
			// Two applies, and both are this plan: the installation stage's
			// own and installation-2's, the stage that re-applies the root once
			// the images stage has moved the base image the scheduled jobs run
			// FROM (R7). The rig scripts one plan for the root, so the second
			// step is admitted on the same document — which is what makes this
			// count two rather than one.
			if n := len(r.ran(t, "apply")); n != 2 {
				t.Fatalf("%d terraform apply(s) ran, want the two the gate admitted (the installation stage's and installation-2's):\n%s", n, got)
			}
			// The warning is what the session that applied the plan reads. It
			// is not decoration: D1545's accepted price is that the tables warn
			// instead of refusing, and a warning nobody reads is the refusal
			// removed with nothing in its place.
			if !strings.Contains(got, gateContentWarning) {
				t.Errorf("the session does not read the warning line:\n%s", got)
			}
			if !strings.Contains(got, address) {
				t.Errorf("the warning lines do not name the change they are about (%q):\n%s", address, got)
			}
			// And the rule is on the record, which is where it outlives the
			// session that read it.
			recs := audits(t, r)
			if len(recs) != 2 || recs[0].Verdict != managedmode.AuditWarned || recs[1].Verdict != managedmode.AuditWarned {
				t.Fatalf("%d record(s) after an applied step, want two warned — one per admitted step: %+v", len(recs), recs)
			}
			if !strings.Contains(strings.Join(recs[0].Warnings, "\n"), address) {
				t.Errorf("the record does not carry the rule that fired, so an owner cannot audit it: %+v", recs[0])
			}
			if len(recs[0].Rules) == 0 {
				t.Errorf("the record states no rule at all, so what admitted the plan is unreadable: %+v", recs[0])
			}
			// Nothing was refused, so nothing is left for the owner: D1012's
			// delete question is asked of a refusal, and this step had none.
			if left := leftFor(got, initflow.Installation, initflow.LeftCommand); left != "" {
				t.Errorf("an applied step left the owner a command (%q), and no refusal sent them there:\n%s", left, got)
			}
		})
	}
}

// uploadsBucket is the ordinary managed bucket the tests about a removal the
// owner's own flag admits remove: an ordinary bucket and not one of the three
// the cover's delete rule refuses by name. That matters to what the tests can
// claim — the by-name rule is the GATE's, and a run that passes --allow-delete
// shapes the installation, so the gate stands down for it and the step keeps
// its own guard, which compares the address and nothing else (tf.Guard) — so a
// fixture under that rule would witness nothing about either.
const uploadsBucket = "module.installation.google_storage_bucket.uploads"

// uploadsBucketRemoval is the plan that removes it, with the before view the
// module writes — which is what identifies the object (tf.RemoveIdentityText).
func uploadsBucketRemoval() planChange {
	return planChange{"address": uploadsBucket, "type": "google_storage_bucket",
		"change": map[string]any{"actions": []string{"delete"}, "after": nil,
			"before": map[string]any{"id": "fugaro-uploads-" + initProject, "name": "fugaro-uploads-" + initProject,
				"project": initProject, "time_created": "2026-01-02T03:04:05.678Z"}}}
}

// The identity the refusal used to hand the owner with a command to run is
// gone with the command (DG2, D3431): a bucket's removal is irreplaceable, so
// the gate refuses it in the rules' own words — the address, and what the
// removal deletes — and no flag reaches it.
//
// The fixture is the ordinary managed bucket above and not one of the three
// the cover's delete rule refuses by name, for the reason said there.
func TestUpdateManagedRemovalIsRefusedInThePlansOwnWords(t *testing.T) {
	ch := uploadsBucketRemoval()
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, ch)

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("the run applied a plan that removes a bucket:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("%d terraform apply(s) ran: the gate refused the plan", n)
	}
	refused := leftFor(got, initflow.Installation, initflow.LeftRefused)
	if refused == "" {
		t.Fatalf("the refused step left nothing at all:\n%s", got)
	}
	for _, want := range []string{uploadsBucket, "an irreplaceable removal: an apply cannot put it back", "a person files an issue"} {
		if !strings.Contains(got+namedLog(t, got), want) {
			t.Errorf("the refusal does not say %q:\n%s", want, got)
		}
	}
	if left := leftFor(got, initflow.Installation, initflow.LeftCommand); left != "" {
		t.Errorf("an irreplaceable removal, which no flag admits, left the owner a command (%q):\n%s", left, got)
	}
}

// The boundary of the shape above: a removal no list clears is nobody's, and
// the left-for-you must not offer a command that cannot help. The guard refuses
// an object the plan moves from another address whatever --allow-delete says
// (tf.Listable leaves it out for exactly that reason), so a refusal whose only
// removal is one of those keeps the plan refusal's text and no command — the
// same rule that keeps the stage's prompt off a refused step, and the reason
// gateDeleteLeft asks the plan's own addresses rather than the error's words.
func TestUpdateManagedRemovalNoFlagAdmitsLeavesNoCommand(t *testing.T) {
	const moved = "module.installation.google_storage_bucket.old_uploads"
	ch := planChange{"address": uploadsBucket, "type": "google_storage_bucket",
		"previous_address": moved,
		"change": map[string]any{"actions": []string{"delete"}, "after": nil,
			"before": map[string]any{"id": "fugaro-uploads-" + initProject, "name": "fugaro-uploads-" + initProject,
				"project": initProject, "time_created": "2026-01-02T03:04:05.678Z"}}}
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, ch)

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("the run applied a plan that removes a moved object:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("%d terraform apply(s) ran: the gate refused the plan", n)
	}
	if left := leftFor(got, initflow.Installation, initflow.LeftCommand); left != "" {
		t.Errorf("a removal no flag admits left the owner a command (%q): the guard refuses a moved object whatever --allow-delete says, so the command could not help:\n%s", left, got)
	}
	refused := leftFor(got, initflow.Installation, initflow.LeftRefused)
	if refused == "" {
		t.Fatalf("the refused step left nothing at all:\n%s", got)
	}
	if !strings.Contains(refused, "a person files an issue") {
		t.Errorf("the refusal is not the plan's own:\n%s", refused)
	}
	if strings.Contains(got, "--allow-delete") {
		t.Errorf("the run offers --allow-delete for a removal it does not reach:\n%s", got)
	}
}

// outsiderCreate is one change that grants the whole world access to the runs
// bucket: the member is allUsers, which no list of the owner's holds, so the
// grant table is the content finding the gate records and the step applies
// with. It is a create and not the replace it used to be (DG1a): a replace
// carries a removal in the same change, what a removal DELETES decides the gate
// about it (rule 1, D3427), and this fixture is about the tables.
func outsiderCreate() planChange {
	const member = "allUsers"
	return planChange{
		"address": `module.installation.google_storage_bucket_iam_member.runs_reader["` + member + `"]`,
		"type":    "google_storage_bucket_iam_member",
		"change": map[string]any{
			"actions": []string{"create"},
			"before":  nil,
			"after": map[string]any{"role": "roles/storage.objectAdmin", "member": member,
				"bucket": "fugaro-runs-" + initProject, "condition": []any{}},
		},
	}
}

// The other boundary, and the one a plan carrying two kinds of refusal reaches:
// the command gateDeleteLeft offers is the delete rule's own way past the delete
// rule, and --allow-delete shapes the installation, so the run that passes it
// stands the WHOLE gate down (initRun.gateUnderway) and nothing reads the plan
// again. That is right while the delete rule is the only thing that refused, and
// it is how a plan another rule refused as well would be applied with no rule
// left to read it — an authoritative IAM resource beside it, a grant the cover
// tables do not hold — with the owner told the removal was theirs alone.
//
// The two arms are that one shape from the two sides the gate still has refusals
// on: a bucket this installation removes (the guard's refusal, which
// --allow-delete does reach) beside a change D1549 keeps refusing, and beside a
// change D1545 only WARNS about. The second is the arm T9 adds, and it is the
// harder one to keep: nothing in the verdict is false for it, because the
// warning is not a refusal, and the command offered would apply a grant no rule
// of this gate ever recorded. The left-for-you has to be the plan refusal's,
// with no command, and nothing may be applied. The mutation this is for is a
// gateDeleteLeft that asks what the plan's addresses are and never which rule
// refused: every arm hands the owner a command that applies the other change.
func TestUpdateManagedMixedRefusalsLeaveTheRemovalNoCommand(t *testing.T) {
	for _, tc := range []struct {
		name string
		// plan is the whole plan — the removal and the change no delete list
		// reaches, or the one change that is both — and names is the fact the
		// refusal has to be about: a mixed plan that was refused, or applied, for
		// any other reason would leave these assertions green. The fact is read
		// in the log the refusal's own line names, because that is where the
		// gate's sentence — the rule, the address it was read at and the why —
		// is whole (the owner's feedback of 2026-11-09).
		plan  []planChange
		names string
	}{
		{"a grant the cover does not announce beside the removal",
			[]planChange{uploadsBucketRemoval(), grantChange("runs_outsider", "user:a@example.com", "roles/storage.objectViewer", "create")}, "user:a@example.com"},
		{"an authoritative IAM resource beside the removal",
			[]planChange{uploadsBucketRemoval(), change("module.installation.google_storage_bucket_iam_binding.runs", "create")}, "google_storage_bucket_iam_binding.runs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := updateManagedRig(t)
			updating(t, r)
			r.setPlan(t, tc.plan...)

			got, err := updateRun(t, r, "update")
			if err == nil {
				t.Fatalf("the run applied a plan a managed project refuses:\n%s", got)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("%d terraform apply(s) ran: the gate refused the plan and nothing may be applied", n)
			}
			if whole := got + namedLog(t, got); !strings.Contains(whole, tc.names) {
				t.Errorf("the refusal does not name %s, so it is not this arm's refusal:\n%s", tc.names, whole)
			}
			if left := leftFor(got, initflow.Installation, initflow.LeftCommand); left != "" {
				t.Errorf("a plan the delete rule did not refuse alone left the owner the removal's command (%q): --allow-delete stands the whole gate down, so a run that passed it would apply %s with no rule left to read it:\n%s", left, tc.names, got)
			}
			refused := leftFor(got, initflow.Installation, initflow.LeftRefused)
			if refused == "" {
				t.Fatalf("the refused step left nothing at all:\n%s", got)
			}
			if !strings.Contains(refused, "a person files an issue") {
				t.Errorf("the refusal is not the plan's own:\n%s", refused)
			}
			if strings.Contains(got, "--allow-delete") {
				t.Errorf("the run offers --allow-delete for a plan another rule refused or warned about as well:\n%s", got)
			}
		})
	}
}

// The create half of a replace under T9, and the arm that moved: a replace
// whose create half the cover admits used to be a removal --allow-delete
// cleared, with the command left for the owner. D1551 classifies a Cloud Run job
// as not data-bearing, so the replace's delete half is a WARNING now and the
// plan is admitted whole — the create half the cover admits beside it is why
// this arm has no refusal in it at all, which is what makes it the pin on the
// guard's own half of D1551 rather than on the cover's (the two of them name the
// one address, and the record holds both lines).
//
// A gate that kept refusing the replace fails here, and so does one that applied
// it without the warning: the record is the whole of what an owner can read
// afterwards about a change no list announced.
func TestUpdateManagedJobReplaceAppliesWithAWarning(t *testing.T) {
	ch := coveredJobReplace()
	address := ch["address"].(string)
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, ch)

	got, err := updateRun(t, r, "update")
	if err != nil {
		t.Fatalf("a replace D1551 does not protect was refused, and D1545 applies it with a warning: %v\n%s", err, got)
	}
	if n := len(r.ran(t, "apply")); n != 2 {
		t.Fatalf("%d terraform apply(s) ran, want the two the gate admitted (the installation stage's and installation-2's):\n%s", n, got)
	}
	if !strings.Contains(got, gateContentWarning) || !strings.Contains(got, address) {
		t.Errorf("the session does not read the guard's warning about %s, which is the only thing that says the replace happened:\n%s", address, got)
	}
	recs := audits(t, r)
	if len(recs) != 2 || recs[0].Verdict != managedmode.AuditWarned || recs[1].Verdict != managedmode.AuditWarned {
		t.Fatalf("%d record(s) after an applied replace, want two warned — one per admitted step: %+v", len(recs), recs)
	}
	if !strings.Contains(strings.Join(recs[0].Warnings, "\n"), address) {
		t.Errorf("the record does not carry the delete rule's warning, so an owner cannot audit the replace: %+v", recs[0])
	}
	if left := leftFor(got, initflow.Installation, initflow.LeftCommand); left != "" {
		t.Errorf("an applied step left the owner a command (%q), and no refusal sent them there:\n%s", left, got)
	}
}

// The third question gateDeleteLeft asks, and the one neither the addresses nor
// the verdict can answer: a plan whose removals are ALL on the list the flag
// clears can still be a plan the owner's own run refuses, because the run that
// passes --allow-delete asks the step's own guard (initRun.guard) and that guard
// refuses a project job whatever any list says (infra.RefuseProjectJobDeletes:
// the job's deletion protection would make the apply remove its launchers'
// grants and then fail). A plan that replaces the job and removes its launcher
// grant is exactly that shape — both addresses are removals tf.Listable names,
// so the verdict is removals-only and the flag is offered for both — and the
// second run below is the witness that the command could not help: the owner
// runs it with both flags and their own run refuses it and applies nothing.
//
// The job's create half is the one the cover admits (coveredJobReplace), so
// nothing but the project-job rule stands between this plan and the command:
// the create half is judged and passes, which is what keeps this the pin on
// that rule rather than on the create-half question beside it.
//
// Mutation (run, restore): drop infra.RefuseProjectJobDeletes from
// gateDeleteLeft — the left-for-you offers "fugaro update --allow-delete
// <grant> --allow-delete <job>".
func TestUpdateManagedProjectJobRemovalLeavesNoCommand(t *testing.T) {
	mod := `module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"]`
	grant := mod + `.google_cloud_run_v2_job_iam_member.launcher["user:launcher@example.com"]`
	job := mod + ".google_cloud_run_v2_job.this"
	removal := func(address, typ string, actions ...string) planChange {
		return planChange{"address": address, "type": typ, "mode": "managed",
			"change": map[string]any{"actions": actions, "before": map[string]any{}, "after": map[string]any{}}}
	}
	jobReplace := coveredJobReplace()
	jobReplace["address"] = job
	jobAndGrant := func() []planChange {
		return []planChange{removal(grant, "google_cloud_run_v2_job_iam_member", "delete"), jobReplace}
	}
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, jobAndGrant()...)

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("the run applied a plan that replaces a project job:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("%d terraform apply(s) ran: the gate refused the plan and nothing may be applied", n)
	}
	if left := leftFor(got, initflow.Installation, initflow.LeftCommand); left != "" {
		t.Errorf("a plan the owner's own run refuses left them a command (%q): the flag clears both removals and the run that passes it still refuses the project job:\n%s", left, got)
	}
	refused := leftFor(got, initflow.Installation, initflow.LeftRefused)
	if refused == "" {
		t.Fatalf("the refused step left nothing at all:\n%s", got)
	}
	if !strings.Contains(refused, "a person files an issue") {
		t.Errorf("the refusal is not the plan's own:\n%s", refused)
	}
	if strings.Contains(got, "--allow-delete") {
		t.Errorf("the run offers --allow-delete for a plan its own guard refuses:\n%s", got)
	}

	// And what the offered command would have done, which is the whole reason
	// the questions come before it: the owner's own run with both flags
	// refuses the same plan, with the project-job sentence, and applies nothing.
	r2 := updateManagedRig(t)
	updating(t, r2)
	r2.setPlan(t, jobAndGrant()...)
	got2, err2 := updateRun(t, r2, "update")
	if err2 == nil || !strings.Contains(got2, "this run did not retire") {
		t.Errorf("the owner's own run did not refuse the project job (err %v):\n%s", err2, got2)
	}
	if n := len(r2.ran(t, "apply")); n != 0 {
		t.Errorf("%d terraform apply(s) ran in the run that was refused", n)
	}
}

// A refused plan leaves no command, whatever the verdict's lines read: DG2 took
// the flag that was the one way past a removal (D3431), so the refusal is the
// plan's own — its reasons from the verdict, and an owner with nothing to type.
//
// Mutation (run, restore): build the GatedError with an Owner carrying a
// command — the refusal then tells a person to run a flag that does not exist.
func TestGateRefusedPlanLeavesNoCommand(t *testing.T) {
	const removal = "module.installation.google_storage_bucket.uploads"
	verdict := managedmode.Verdict{Refusals: []managedmode.Refusal{
		{Gate: "guard", Address: removal, Why: "delete"},
		{Gate: "cover", Address: removal, Why: "actions delete"},
	}}
	got := (&initRun{o: &initOptions{door: updateDoor.name}}).gateRefused(
		fmt.Errorf("%w: %s", managedmode.ErrNotConverged, managedmode.NotConverged), verdict)
	if got.Refusal != initflow.GateRefusedPlan {
		t.Errorf("gateRefused().Refusal = %v, want the plan refusal", got.Refusal)
	}
	if len(got.Reasons) != 2 {
		t.Errorf("the refusal carries %d reason(s), want the verdict's two: %+v", len(got.Reasons), got.Reasons)
	}
	if len(got.Owner.Commands) != 0 || got.Owner.Text != "" {
		t.Errorf("a refused plan left the owner a command, and no flag admits an irreplaceable removal: %+v", got.Owner)
	}
}

// And the sentinel half of the same decision, which the end-to-end tests cannot
// reach: a document the gate never judged is a failure of the RUN, so even a
// plan full of deletes must not be answered as a plan refusal when the error
// says the gate reached no verdict. gateRefused is where the two questions
// meet, and this is the pin on their order.
//
// Every arm leaves no command (DG2, D3431): the delete quote the first arm used
// to be (GateRefusedDelete) is produced nowhere now that no flag admits a
// removal.
func TestGateRefusedAnswersAPlanRefusalOnlyOfAVerdict(t *testing.T) {
	// "guard" and "cover" are internal/managed's own words for the two halves of
	// the gate (its guardGate and coverGate); the constants are that package's,
	// which is why the strings are literals here, as they are in the record the
	// owner reads.
	removal := managedmode.Refusal{Gate: "guard", Address: "module.installation.google_storage_bucket.uploads", Why: "delete"}
	for _, tc := range []struct {
		name    string
		err     error
		verdict managedmode.Verdict
		want    initflow.GateRefusal
	}{
		{"a plan the guard refused", fmt.Errorf("%w: %s", managedmode.ErrNotConverged, managedmode.NotConverged),
			managedmode.Verdict{Refusals: []managedmode.Refusal{removal}}, initflow.GateRefusedPlan},
		{"a plan the cover refused beside it", fmt.Errorf("%w: %s", managedmode.ErrNotConverged, managedmode.NotConverged),
			managedmode.Verdict{Refusals: []managedmode.Refusal{removal, {Gate: "cover", Address: "module.installation.google_storage_bucket_iam_member.runs_outsider[\"user:a@example.com\"]", Why: "a member the review did not list"}}}, initflow.GateRefusedPlan},
		{"a plan the cost list refused beside it", fmt.Errorf("%w: %s", managedmode.ErrNotConverged, managedmode.NotConverged),
			managedmode.Verdict{Refusals: []managedmode.Refusal{removal, {Gate: "cost", Why: "nvidia-l4"}}}, initflow.GateRefusedPlan},
		{"a mark that could not be read again", errors.New("the creation fact of p could not be read a second time, immediately before the write"),
			managedmode.Verdict{Refusals: []managedmode.Refusal{removal}}, initflow.GateRefusedUnread},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (&initRun{o: &initOptions{door: updateDoor.name}}).gateRefused(tc.err, tc.verdict)
			if got.Refusal != tc.want {
				t.Errorf("gateRefused(%v).Refusal = %v, want %v", tc.err, got.Refusal, tc.want)
			}
			if len(got.Owner.Commands) != 0 || got.Owner.Text != "" {
				t.Errorf("a step this gate refused left the owner a command: %+v", got.Owner)
			}
		})
	}
}

// gateRefusalOf's two answers are two opposite sentences — the plan refusal
// says the plan is outside Fugaro's own tables and a person files an issue, the
// unjudged one says the run failed and nothing is missing from any table — and
// the tests above read only what the two SHARE ("Nothing here is yours to type
// or to run"). So a classifier that collapsed to either answer would leave the
// whole update family green, and this is the pin on the decision itself: the
// sentence a refusal prints is internal/initflow's (its own table test drives
// both doors), and what each error value means is this command's.
func TestGateRefusalOfTellsAPlanRefusalFromAnUnjudgedStep(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want initflow.GateRefusal
	}{
		{"the gate refused the document",
			fmt.Errorf("%w: %s", managedmode.ErrNotConverged, managedmode.NotConverged),
			initflow.GateRefusedPlan},
		{"the refusal and the record's own failure beside it",
			fmt.Errorf("%w: %w", fmt.Errorf("%w: x", managedmode.ErrNotConverged), errors.New("the record could not be written")),
			initflow.GateRefusedPlan},
		{"the creation fact could not be read a second time",
			errors.New("the creation fact of p could not be read a second time, immediately before the write"),
			initflow.GateRefusedUnread},
		{"the document nobody could produce",
			errors.New("reading the saved plan: exit status 1"),
			initflow.GateRefusedUnread},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := gateRefusalOf(tc.err); got != tc.want {
				t.Errorf("gateRefusalOf(%v) = %v, want %v: the two answers are opposite promises, so one of them is being made about the other's refusal", tc.err, got, tc.want)
			}
		})
	}
}

// The half of the pair the removal above does not reach: a plan the GUARD
// admits and the COVER refuses is refused all the same, and refused by the
// gate. The guard is only one of the two gates a managed plan is read by
// (managed.Spec hands the same document to both), and a step wired to the
// guard alone would apply a plan the review's own cover would have stopped.
//
// The fixture is an authoritative IAM resource and not the grant this test used
// to carry: an IAM member outside the grant table is one of the cover's CONTENT
// rules now (D1545 applies it with a warning, TestUpdateManagedOutOfTableGrant-
// AppliesAndIsRecorded), so it can no longer witness a cover refusal at all.
// What still refuses whatever the change is — and so what this half of the pair
// is: the class D1549 keeps.
//
// M1's SEC shape is the same one from the other side: the gate's refusal is
// what the session reads (never the confirmation the step would have asked),
// nothing is applied, and the rule that fired is on the record, so an owner
// can read which rule stopped an unattended run.
func TestUpdateManagedStageRefusesAPlanTheCoverDoesNotCover(t *testing.T) {
	const binding = "module.installation.google_storage_bucket_iam_binding.runs"
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, change(binding, "create"))

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("the run applied a plan the cover of its own review refuses:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("%d terraform apply(s) ran: the gate refused the plan and nothing may be applied", n)
	}
	// The gate's own sentence is the step's line in the log, whole: the
	// terminal gets the refusal's three short lines and the path of the log
	// (the owner's feedback of 2026-11-09).
	if line := stepLineInLog(t, got, markFailed+" "+initflow.Installation+":"); !strings.Contains(line, managedmode.NotConverged) {
		t.Errorf("the session does not read the gate's own sentence:\n%s", line)
	}
	if !strings.Contains(got, "the managed gate refused this step and nothing was written") {
		t.Errorf("the session is not told the gate refused the step:\n%s", got)
	}
	recs := audits(t, r)
	if len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
		t.Fatalf("%d record(s) after a refused plan, want one refused: %+v", len(recs), recs)
	}
	rules := strings.Join(recs[0].Rules, "\n")
	// "cover" is the word internal/managed's own verdict uses for this half of
	// the gate (its coverGate); it is a literal here because the constant is
	// that package's.
	if !strings.Contains(rules, "cover: ") || !strings.Contains(rules, binding) {
		t.Errorf("the record does not name the cover as the rule that refused, so an owner cannot audit it: %+v", recs[0])
	}
}

// The other side of the same gate, and the one the HARD RULE needs: an
// additive plan in the same world is admitted, the step proceeds in the
// session that may confirm nothing, the run's reader sees the sentence that
// says so (initflow.AgentProceeded), and the admission is recorded with the
// digest of exactly the document the rules judged (D1022).
func TestUpdateManagedStageAdmitsAnAdditivePlan(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, change(additive, "create"))

	got, err := updateRun(t, r, "update")
	if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Fatalf("the admitted step does not say it proceeded:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n == 0 {
		t.Fatalf("the gate admitted the plan and the step applied nothing (err %v):\n%s", err, got)
	}
	if strings.Contains(got, managedmode.NotConverged) {
		t.Errorf("an additive plan was refused by the gate:\n%s", got)
	}
	recs := audits(t, r)
	if len(recs) != 2 || recs[0].Verdict != managedmode.AuditAdmitted || recs[1].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("%d record(s) after an admitted step, want two admitted — one per admitted step: %+v", len(recs), recs)
	}
	// The digest is of the bytes the rules read, which for this rig is the
	// plan terraform printed — and the record is written only after the apply,
	// which is the ordering D1014 asks for.
	if doc, _ := r.script["show"].(map[string]any)["stdout"].(string); doc != "" {
		if want := gateDigest([]byte(doc)); recs[0].PlanDigest != want {
			t.Errorf("the record's digest is %s, want the digest of the plan the rules read (%s)", recs[0].PlanDigest, want)
		}
	}
	if recs[0].Command != "fugaro update" {
		t.Errorf("the record names the command %q, want %q", recs[0].Command, "fugaro update")
	}
	if _, held := os.LookupEnv("CLAUDECODE"); !held {
		t.Fatal("this test is not a coding agent's session")
	}
}

// The HARD RULE on a managed project, which is where it is hardest to keep: an
// installation one release behind this one plans each non-operator launcher's
// runs_launcher grant as a replace (the condition gained issues/, and a
// condition is ForceNew), and the gate has to admit exactly that replace. It is
// the binary's own upgrade of its own grant, matched out of this plan
// (infra.LauncherGrantUpgrade), so the release's operator step promises no
// --allow-delete — a gate that never saw it would refuse a coding agent's
// `fugaro update` at the installation step and send the owner after a flag,
// which is the second step CLAUDE.md's rule about `fugaro update` forbids.
func TestUpdateManagedConvergesTheLauncherGrantUpgrade(t *testing.T) {
	const a, o = "user:a@example.com", "user:o@example.com"
	bucket := "fugaro-runs-" + initProject
	// launcherGrant makes this world an installation whose launchers are a and
	// o (o an operator too) and whose installation root plans the one replace,
	// from the earlier form of the launchers' condition the caller names.
	launcherGrant := func(t *testing.T, r *initRig, beforeTitle, beforeExpr string) {
		t.Helper()
		// The installation's own members, as its config and its outputs record
		// them: the matcher judges the replace against the launcher list this
		// run holds, and an installation's list is what its config says.
		r.appendConfig(t, "terraform: { launchers: [\""+a+"\", \""+o+"\"], operators: [\""+o+"\"] }\n")
		r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": []string{a, o}, "operators": []string{o}})}
		r.script["plan@installation"] = map[string]any{"exit": 2}
		r.setPlanAt(t, "installation", launcherReplaceChange(bucket, a, beforeTitle, beforeExpr))
	}

	t.Run("the previous release's grant converges, with no flag", func(t *testing.T) {
		r := updateManagedRig(t)
		launcherGrant(t, r, gcp.LegacyLauncherBucketConditionTitle, gcp.LegacyLauncherBucketCondition(bucket))

		got, err := updateRun(t, r, "update")
		if err != nil {
			t.Fatalf("a managed project's fugaro update left an installation at the previous version behind: %v\n%s", err, got)
		}
		if strings.Contains(got, "--allow-delete") {
			t.Errorf("the run sends the owner after --allow-delete for the launchers' own upgrade:\n%s", got)
		}
		if n := len(r.ran(t, "apply")); n == 0 {
			t.Fatalf("the gate did not admit the upgrade, and nothing was applied:\n%s", got)
		}
		// Admitted is not the same statement as "the step kept its own guard":
		// the gate is the guard here, and the session may confirm nothing.
		if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
			t.Errorf("the admitted step does not say it proceeded:\n%s", got)
		}
		recs := audits(t, r)
		if len(recs) != 2 || recs[0].Verdict != managedmode.AuditAdmitted || recs[1].Verdict != managedmode.AuditAdmitted {
			t.Fatalf("%d record(s) after the upgrade, want two admitted — one per admitted step: %+v", len(recs), recs)
		}
		// And the record says what admitted THIS plan. Its rules are what an
		// owner reads back and checks against the plan they kept, so on a plan
		// the gate admitted a replace of, the two rules of the empty case are
		// false as they stand — "the guard refused no delete and no replace"
		// (it admitted one) and "the cover admitted every change" (it judged
		// the change as the create it makes) — and a record that stated them
		// anyway would be a false admission record nothing else catches, the
		// verdict being the same either way.
		rules := strings.Join(recs[0].Rules, "\n")
		if strings.Contains(rules, "the guard refused no delete and no replace, so the plan removes nothing") {
			t.Errorf("the record claims the plan removes nothing of fugaro's own, and this plan replaces a launcher's grant:\n%s", rules)
		}
		if !strings.Contains(rules, `runs_launcher["`+a+`"]`) {
			t.Errorf("the record does not name the replace it admitted:\n%s", rules)
		}
		if !strings.Contains(rules, "asked as the create it makes") {
			t.Errorf("the record does not say the cover judged the replace's create half:\n%s", rules)
		}
		if !strings.Contains(rules, "the cost list blocked no attribute of the plan") {
			t.Errorf("the record dropped a rule the plan did pass:\n%s", rules)
		}
	})

	// And the half that moved twice. The matcher's narrowness used to be why a
	// replace from a condition no release of Fugaro wrote was refused, and D1551
	// took that job away from it: an IAM member is not data-bearing, so the
	// replace was admitted with a warning whatever its condition said. Since
	// DG1a the CLASS is what decides it — the grant is a person's, membership is
	// irreplaceable (D3430), and the removal is refused in the rule's own
	// sentence, which names no flag (D3427).
	//
	// So the matcher now decides admission in one direction only: a replace it
	// matched is admitted by the upgrade's own address list before the class is
	// read at all (the arm above, Spec.Upgrade), and one it did not match is
	// read by rule 1 like any other removal. What the matcher decides besides is
	// what the RECORD claims — a plan it did not match must not read as one this
	// binary's own upgrade made, which is the line an owner checks the upgrade
	// against the plan they kept.
	t.Run("a replace from another condition is refused as a removal", func(t *testing.T) {
		r := updateManagedRig(t)
		launcherGrant(t, r, "someone-else", `resource.name.startsWith("projects/_/buckets/`+bucket+`/objects/")`)

		got, err := updateRun(t, r, "update")
		if err == nil {
			t.Fatalf("a replace the matcher did not match was applied, and what it removes is a person's grant:\n%s", got)
		}
		if n := len(r.ran(t, "apply")); n != 0 {
			t.Errorf("%d terraform apply(s) ran: the gate refused the plan and nothing may be applied", n)
		}
		// The refusal is the guard's, about this address, for the class — the
		// sentence is the rule's own, so it holds nothing for its reader to
		// reach past.
		whole := got + namedLog(t, got)
		want := `refused by guard: module.installation.google_storage_bucket_iam_member.runs_launcher["` + a + `"] — delete, create: an irreplaceable removal: an apply cannot put it back`
		if !strings.Contains(whole, want) {
			t.Errorf("the refusal is not the class rule's about the removal (%q):\n%s", want, whole)
		}
		recs := audits(t, r)
		if len(recs) != 1 || recs[0].Verdict != managedmode.AuditRefused {
			t.Fatalf("%d record(s) after a refused step, want one refused: %+v", len(recs), recs)
		}
		rules := strings.Join(recs[0].Rules, "\n")
		if strings.Contains(rules, "matched out of this plan") {
			t.Errorf("the record claims this binary's own upgrade made a replace it did not match:\n%s", rules)
		}
		if !strings.Contains(rules, `runs_launcher["`+a+`"]`) {
			t.Errorf("the record does not name the removal that refused the plan:\n%s", rules)
		}
	})
}

// markReads is how many calls READ the runs bucket's managed marker object,
// however the client spelled the path: the gate's own read is one, and a run
// that never reads the marks makes none.
//
// Reading, not naming: the rig's own setup uploads the object, and an upload is
// not a read — counting it would make every world here look like a world in
// which the gate was consulted.
func markReads(r *initRig) int {
	n := 0
	for _, rq := range r.gcs.Requests() {
		if rq.Method != http.MethodGet {
			continue
		}
		if strings.Contains(rq.Path, "managed.json") || strings.Contains(rq.Query, "managed.json") {
			n++
		}
	}
	return n
}

// The wiring property (spec §8.5): the gate is read BEFORE the step writes, and
// the one shape that can witness it is the same run in two worlds. The plan,
// the session and the command line are the same; the only thing that moves is
// what the two marks say — and the write's very existence moves with them. A
// command that wrote first and asked afterwards, or that asked only where a
// clean answer was already in hand, cannot pass both halves.
//
// The two worlds that write nothing are the two halves of the fact: the object
// gone, and the label that carries the verdict gone. Neither reaches the gate
// at all — TN1's stop (T3 of docs/managed-flag-ergonomics) reads the fact at
// the head of `fugaro update` and refuses the run there (D1541), so the plan
// the gate would have judged is never offered to it — and the property is
// still the one asserted: a command that wrote first and asked afterwards
// cannot pass either half.
//
// The third world, and M6's own bind (a transient read that fails must fail
// closed), is the object present and the read of it failing: the run STOPS on
// the read rather than reading the failure as "not managed" and going on.
func TestUpdateReadsTheGateBeforeAnyWrite(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"

	t.Run("both marks, and the step writes", func(t *testing.T) {
		r := updateManagedRig(t)
		updating(t, r)
		r.setPlan(t, change(additive, "create"))

		got, err := updateRun(t, r, "update")
		if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
			t.Fatalf("the step the gate admitted did not say so (err %v):\n%s", err, got)
		}
		if n := len(r.ran(t, "apply")); n == 0 {
			t.Fatalf("the gate admitted the plan and the step applied nothing:\n%s", got)
		}
		// The read is what the write hangs on, and it is this run's own.
		if n := markReads(r); n == 0 {
			t.Error("the run applied a plan without ever reading the runs bucket's managed marker: the write is not gated on the read")
		}
		if recs := audits(t, r); len(recs) != 2 || recs[0].Verdict != managedmode.AuditAdmitted || recs[1].Verdict != managedmode.AuditAdmitted {
			t.Errorf("the admitted steps left %+v, want two admitted records", recs)
		}
	})

	// The two worlds in which the marks are not the fact, one half each: the
	// step writes nothing, and the run is stopped at the head.
	for _, tc := range []struct {
		name  string
		world func(t *testing.T, r *initRig)
	}{
		{"no object", func(t *testing.T, r *initRig) {
			// The project's own label is there and the runs bucket's half is
			// not: half of the fact is not the fact (read.go).
			r.gcs.Remove(initRunsBucket, managed.MarkerObject)
		}},
		{"no label", func(t *testing.T, r *initRig) {
			// The object is there and the label that carries the verdict is
			// not, which read.go answers from the label alone.
			r.removeManagedInstallation(t)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := updateRig(t)
			tc.world(t, r)
			t.Setenv("CLAUDECODE", "1")
			isolateGateCredentials(t)
			updating(t, r)
			r.setPlan(t, change(additive, "create"))

			got, err := updateRun(t, r, "update")
			if err == nil {
				t.Fatalf("the run converged an installation whose marks are not the fact:\n%s", got)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("%d terraform apply(s) ran in a run the head refuses:\n%s", n, got)
			}
			if !strings.Contains(got, initProject+" is not managed") {
				t.Errorf("the run did not read the marks as the answer they are:\n%s", got)
			}
			if strings.Contains(got, managedmode.NotConverged) {
				t.Errorf("the gate judged a step in a run the head refused:\n%s", got)
			}
			if strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
				t.Errorf("the step proceeded on a mark that is not the fact:\n%s", got)
			}
			if recs := audits(t, r); len(recs) != 0 {
				t.Errorf("a step nothing judged left %+v: the record is the gate's", recs)
			}
		})
	}

	// And the third way a mark is not the fact, which is M6's own bind (a
	// transient read that fails must fail closed): the object is there and the
	// read of it answers 5xx. Nothing is applied — the run STOPS on the read
	// rather than reading the failure as "not managed" and going on.
	t.Run("the object cannot be read", func(t *testing.T) {
		r := updateRig(t)
		r.managedRuns(t, initProjectName, initProject)
		r.gcs.RefusePath("managed.json", http.StatusInternalServerError, "INTERNAL", "", "backend error")
		t.Setenv("CLAUDECODE", "1")
		isolateGateCredentials(t)
		updating(t, r)
		r.setPlan(t, change(additive, "create"))

		got, err := updateRun(t, r, "update")
		if err == nil {
			t.Fatalf("a mark that could not be read was read as an answer:\n%s", got)
		}
		if n := len(r.ran(t, "apply")); n != 0 {
			t.Errorf("%d terraform apply(s) ran while the marks could not be read:\n%s", n, got)
		}
		if strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
			t.Errorf("the step proceeded on a read that failed:\n%s", got)
		}
		if !strings.Contains(got, "could not be read") {
			t.Errorf("the run does not say that the read is what stopped it:\n%s", got)
		}
		if recs := audits(t, r); len(recs) != 0 {
			t.Errorf("a step nothing judged left %+v: the record is the gate's", recs)
		}
	})
}

// A project the owner unflags while the run is in flight is a project that is
// not managed from that moment on, and the confirmations come back with it.
// The run's own read (gateRun, before the first stage) finds both marks; the
// helper's second read, immediately before the first step's write (D1024),
// finds the label gone.
//
// The state is arranged rather than raced, because the two reads are one
// function apart: the gate is built by the read the run itself makes, the label
// is then removed underneath it, and the gate that read left is handed to the
// run. That is exactly the pair of facts the bug's window holds — a run whose
// read said "managed" in a project that is not managed any more — and what the
// run does next is the whole assertion: the step's own confirmation is the
// person in front of the terminal, answered by being there with nothing typed
// (T7), so the plan is applied under the run's own confirmation. A run that
// kept the first read's answer applies the very same plan under the gate's own
// sentence instead, which is what the assertions below read the output for.
//
// The mutation this is for: dropping the second half of initGate.underway, so a
// revoked run goes on standing in for the confirmations of a project that is
// not managed.
func TestUpdateRevokedMidRunKeepsTheOwnersTerminal(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"
	releaseBuild(t, "0.2.0")
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	// The runs bucket's project Viewers have no grant to lose here, so the one
	// step of this run that is not a Terraform plan — the removal of that
	// access, which is asked with the run's own confirmation before the first
	// plan (init.go's runsBucketViewers) — is not a step at all. What is left
	// is the shape this test is about: the run's read, then the first gated
	// step, and nothing between them that could have taken the confirmation
	// already.
	r.gcs.SetBucketPolicy(initRunsBucket, nil)
	isolateGateCredentials(t)
	noAgentSession(t)
	fakeTerminal(t)
	updating(t, r)
	r.setPlan(t, change(additive, "create"))

	// The read the run makes before its first stage, in a project that is
	// managed at that moment: the gate a run in this window holds.
	gate, err := readManagedGate(context.Background(), managedGateEnv{
		lc:  &localcfg.Config{Name: initProjectName, GCPProject: initProject, RunsBucket: initRunsBucket},
		s:   managedStorage(t, r.gcs),
		crm: managedCRM(t, r.crm),
	}, managedGateFacts{Subcommand: "update", Declined: "nothing was applied"})
	if err != nil {
		t.Fatal(err)
	}
	if !gate.managed {
		t.Fatal("the rig's project did not read as managed, so there is no revocation for this test to make")
	}
	// The owner unflags it between that read and the write the first step is
	// admitted for.
	r.crm.SetLabels(initProject, map[string]string{managed.ProjectLabelKey: "no"})

	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	out := &syncBuf{}
	e.r.w = out
	// The run's own input, spied: a person at the terminal confirms a step by
	// being there, so nothing reads it (T7).
	spy := &readSpy{Reader: strings.NewReader("")}
	e.r.in = bufio.NewReader(spy)
	e.r.cmd.SetIn(spy)
	// The run's own read, in the field the door's head reads it from
	// (initRun.gateRead, update_managed.go's readUpdateGate): this is the memo
	// the whole run shares, so the head's stop and the gate's own admission ask
	// the same question and both see the answer taken before the label moved.
	e.r.gateRead = &initGate{g: gate, managed: true}
	_ = e.converge(t.Context())

	got := out.String()
	if n := len(r.ran(t, "apply")); n != 2 {
		t.Errorf("%d terraform apply(s) ran in a project the second read found unmanaged, want the two the owner's terminal answers (the installation stage's and installation-2's):\n%s", n, got)
	}
	if strings.Contains(got, initflow.GateOrdinary()) || strings.Contains(got, initflow.GateProceeded()) {
		t.Errorf("the revoked run applied a step under the gate's own sentence:\n%s", got)
	}
	if !strings.Contains(got, "covered by the run confirmation") {
		t.Errorf("the revoked run's step was not answered by the run's own confirmation, so the gate still stood in for it:\n%s", got)
	}
	if spy.read || strings.Contains(got, "Type "+initProjectName) || strings.Contains(got, "[y/N]") {
		t.Errorf("the revoked run was asked for something (input read: %v) at the owner's own terminal:\n%s", spy.read, got)
	}
	if e.r.gateUnderway() {
		t.Error("the gate is still underway after the read that found the project unmanaged")
	}
}

// gpuJobPlan is what the cost list refuses and the cover reads nothing of: a
// job the cover admits — one container, an image of this run's own registry, no
// command, which is the workflow jobs' own shape — with a GPU, which is the
// cost list's (managedCostGPU).
func gpuJobPlan() planChange { return jobPlan("nvidia-l4") }

// jobPlan is the job both fixtures are: one container, an image of this run's
// own registry, no command, and the accelerator the caller names — none when it
// names none, which is the shape the cover admits and the cost list fires
// nothing for.
func jobPlan(accelerator string) planChange {
	inner := map[string]any{"containers": []any{map[string]any{"image": "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-runner:0.2.0"}}}
	if accelerator != "" {
		inner["node_selector"] = []any{map[string]any{"accelerator": accelerator}}
	}
	return planChange{
		"address": "module.installation.google_cloud_run_v2_job.runner",
		"type":    "google_cloud_run_v2_job",
		// mode is not decoration: managedCostBills is asked only of a managed
		// change (tf.ManagedCosts skips every other mode), so a change without
		// it is a plan the cost list reads as nothing to check and admits.
		"mode": "managed",
		"change": map[string]any{"actions": []string{"create"}, "before": map[string]any{}, "after": map[string]any{
			"template": []any{map[string]any{"template": []any{inner}}},
		}},
	}
}

// gpuJobReplace is the same job as one change that is a removal and a creation
// at once: the address the guard refuses for its delete half (--allow-delete
// clears it, tf.Listable) and the cost list refuses for the GPU its create half
// states. It is the one shape the addresses alone cannot tell apart from a
// removal the flag admits, and the reason gateDeleteLeft asks the verdict which
// rule wrote the line as well.
func gpuJobReplace() planChange {
	ch := gpuJobPlan()
	ch["change"].(map[string]any)["actions"] = []string{"delete", "create"}
	return ch
}

// coveredJobReplace is the same replace without the accelerator: a removal the
// flag clears whose create half the cover admits and the cost list fires
// nothing for. It is the shape in which the flag IS offered for a replace,
// because what the same change creates is judged like any other create.
func coveredJobReplace() planChange {
	ch := jobPlan("")
	ch["change"].(map[string]any)["actions"] = []string{"delete", "create"}
	return ch
}

// iamBindingCreate is one of D1549's two shapes a plan reaches the gate with: an
// authoritative IAM resource, which no release of Fugaro's own tree writes — a
// binding is the whole policy of the object it is on, so the module writes
// per-member grants instead, and a plan carrying one is not a document this
// binary produced.
func iamBindingCreate() planChange {
	return change("module.installation.google_storage_bucket_iam_binding.runs", "create")
}

// The other: an ordinary installation type pointed at a project that is not
// this run's. Nothing about the plan is destructive and nothing about it is
// data — the object is simply not this installation's, and the modules never
// write a project other than the one the run is for.
func anotherProject() planChange {
	return planChange{
		"address": uploadsBucket,
		"type":    "google_storage_bucket",
		"change": map[string]any{"actions": []string{"create"}, "before": map[string]any{},
			"after": map[string]any{"project": "somebody-elses-project"}},
	}
}

// The gate's refusals are refusals in the owner's own terminal too: a plan the
// cover refuses never falls back to the confirmation the step would have had —
// the run stops in the gate's own sentence, nothing is applied, and what the
// step leaves is the refusal in place of the prompt it would have printed.
//
// Both arms are D1549's kind, the half T9 left refusing: an authoritative IAM
// resource, which no release of Fugaro's own tree writes, and an ordinary
// installation type pointed at another project. What a person at a terminal
// reaches here is a plan no confirmation reaches, so the refusal names an issue
// rather than a command. The other half — a grant to somebody the review did
// not list, a plan the cost list blocks — is D1545's, and it is recorded and
// warned instead of refused
// (TestUpdateManagedOutOfTableGrantAppliesAndIsRecorded).
//
// Why the projection arm is the one that has to be here. It is the arm whose
// plan is otherwise ordinary — the control below runs the same plan in a
// project that is not managed and it is applied there — so a gateStep that
// swallowed a refusal (returning false, nil where the gate said no) would hand
// this step to a confirmation that says yes, and the plan would be applied. And
// it is the arm a gate that judged only the IAM rule would pass.
func TestUpdateManagedRefusalsHoldAtATerminal(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan planChange
		// names is the fact the refusal has to be about, in the refusal's own
		// words: the authoritative resource's address, and the project the
		// plan pointed a bucket at. A run that stopped for any other reason — a
		// missing grant, an unreadable plan — would stop without it. It is read
		// in the log the refused step's line names, where the gate's sentence is
		// whole (the owner's feedback of 2026-11-09).
		names string
	}{
		{"an authoritative IAM resource", iamBindingCreate(), "google_storage_bucket_iam_binding.runs"},
		{"a resource of another project", anotherProject(), "somebody-elses-project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := updateManagedRig(t) // a coding agent's session is unset below: this is a terminal's
			noAgentSession(t)
			fakeTerminal(t)
			updating(t, r)
			r.setPlan(t, tc.plan)

			got, err := updateRun(t, r, "update")
			if err == nil {
				t.Fatalf("a terminal in a managed project applied a plan the gate refused:\n%s", got)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("%d terraform apply(s) ran after the gate's refusal:\n%s", n, got)
			}
			whole := got + namedLog(t, got)
			if !strings.Contains(whole, managedmode.NotConverged) {
				t.Errorf("the step did not stop in the gate's own sentence, so what refused it is not what the owner reads:\n%s", whole)
			}
			if !strings.Contains(whole, tc.names) {
				t.Errorf("the refusal does not name %s, so it is not this arm's refusal:\n%s", tc.names, whole)
			}
			// GateProceeded and not GateOrdinary: the run's other steps, the
			// IAM removal before the first plan among them, print the latter
			// legitimately — it says the run announced them, which it did — and
			// only the former claims a verdict for a document.
			if strings.Contains(got, initflow.GateProceeded()) {
				t.Errorf("the step took the gate's verdict after the gate had refused it:\n%s", got)
			}

			// And the step's left-for-you is the refusal's own, never the
			// stage's prompt (CV1): the stage's Left asks this reader to type
			// the project's name at a prompt the gate never reaches, in a run
			// that has already stopped in the gate's sentence, so the person
			// the gate is there to protect is sent to the one act it makes
			// impossible — every new repository of the project blocked behind
			// a confirmation nobody can give.
			// The block is at most three short lines — what was refused, why
			// in a clause and what to do — and the whole of what it says is
			// in the log the refused step's own line names (the owner's
			// feedback of 2026-11-09). A line longer than a step's own line
			// is the paragraph this came from, and an indented line that is a
			// command is a command no refusal may leave (CV1).
			refused := leftFor(got, initflow.Installation, initflow.LeftRefused)
			if refused == "" {
				t.Fatalf("a step the gate refused left the user no refusal to read:\n%s", got)
			}
			block := strings.Split(refused, "\n")
			if len(block) > 3 {
				t.Errorf("the refusal's block is %d lines, want three at most:\n%s", len(block), refused)
			}
			head := "left for you (" + initflow.Installation + ", " + string(initflow.LeftRefused) + "): "
			for i, line := range block {
				if i == 0 {
					line = strings.TrimPrefix(line, head)
				}
				if n := len([]rune(line)); n > 80 {
					t.Errorf("the refusal's line is %d characters long, which is a paragraph and not a line: %q", n, line)
				}
				for _, addr := range []string{"module.", "google_"} {
					if strings.Contains(line, addr) {
						t.Errorf("the refusal prints %q, which is Terraform's own address and not Fugaro's words: %q", addr, line)
					}
				}
			}
			// And it is the PLAN refusal and not the unjudged one: the two
			// are opposite promises, so a classifier that collapsed to the
			// other answer would leave this test green while the owner was
			// told the run had failed rather than that a shape is missing
			// from Fugaro's own tables (and the other way round: the unjudged
			// text says nothing about an issue, which is the promise this arm
			// makes).
			if !strings.Contains(refused, "a person files an issue with this line") {
				t.Errorf("the refusal is not the plan's own, which is what a cover's refusal leaves:\n%s", refused)
			}
			if !strings.Contains(refused, "refused by ") {
				t.Errorf("the refusal does not name the rule that refused, in the gate's own words:\n%s", refused)
			}
			if strings.Contains(refused, "did not judge this step") {
				t.Errorf("a plan the cover judged is left as a step the gate reached no verdict on:\n%s", refused)
			}
			for _, bad := range []string{"type the project's name", "fugaro update"} {
				if strings.Contains(refused, bad) {
					t.Errorf("the refused step tells the person at the terminal to %q, which cannot help them:\n%s", bad, refused)
				}
			}
			// The gate's own sentence, and the rest of the argument, are the
			// log's: the step's own line there carries the whole reason, and
			// the block above is what the person reads.
			line := stepLineInLog(t, got, markFailed+" "+initflow.Installation+":")
			if !strings.Contains(line, managedmode.NotConverged) {
				t.Errorf("the step's line in the log does not hold the gate's own sentence:\n%s", line)
			}
			if strings.Contains(got, "left for you ("+initflow.Installation+", prompt)") {
				t.Errorf("the refused installation step printed the stage's own prompt:\n%s", got)
			}
		})
	}

	// The control for the projection arm: the same plan and the same terminal
	// on an installation whose managed fact is gone. No gate stands there, and
	// nothing needs one: TN1's stop (T3 of docs/managed-flag-ergonomics) reads
	// the fact at the head of the command and refuses the run before the first
	// step (D1541), so the plan the gate refuses above is never offered to a
	// gate here either — no gate sentence, no confirmation, and no apply. That
	// is the second promise about an installation that is not managed, and the
	// one this door keeps now: the step's own confirmation is reachable only
	// where a run reaches a step at all, which is a managed installation.
	r := updateRig(t)
	r.unmarkedInstallation(t)
	fakeTerminal(t)
	noAgentSession(t)
	updating(t, r)
	r.setPlan(t, anotherProject())
	got, _, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("a run converged an installation that is not managed:\n%s", got)
	}
	all := got + ErrorText(err)
	if !strings.Contains(all, initProject+" is not managed") {
		t.Errorf("the run was not stopped by the managed fact's own read:\n%s", got)
	}
	if strings.Contains(all, managedmode.NotConverged) {
		t.Errorf("a project that is not managed stopped in the managed gate's sentence, so the control does not witness what the refusal above holds back:\n%s", all)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("%d terraform apply(s) in the control run, want none: the door refuses before the first step:\n%s", n, got)
	}
}

// A person's own run on a project that is NOT managed is refused at the head of
// `fugaro update`, and the count of reads is where that is measured.
//
// TN1's stop (T3 of docs/managed-flag-ergonomics) reads the managed fact before
// the first step of `fugaro update` and refuses the run there (D1541), so this
// owner's run reads the creation fact exactly once — the head's own read, which
// is the one that answers — and reads it for no step at all: the gate reads the
// marks per gated step (D1015), and no stage of this run is reached for one to
// be read. Nothing is applied on a read, and no record is written about a
// decision this design never made (D1025). A run that reached the gate would
// read the object once per gated step — an ordinary update has two, the
// installation stage's own and installation-2's — and one that applied anything
// would show up as an apply here.
func TestUpdateStopsAnUnmanagedOwnersRunAtTheHead(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"
	r := updateRig(t)
	r.unmarkedInstallation(t)
	fakeTerminal(t)
	updating(t, r)
	r.setPlan(t, change(additive, "create"))

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("an owner's run on an unmanaged project converged it:\n%s", got)
	}
	if !strings.Contains(got, initProject+" is not managed") {
		t.Errorf("the run was not stopped by the managed fact's own read:\n%s", got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("an unmanaged project applied %d step(s):\n%s", n, got)
	}
	if n := markReads(r); n != 1 {
		t.Errorf("an owner's run read the managed marker %d time(s), want one: the head's own read of the creation fact, which is the read that stops it", n)
	}
	if strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("a person's run printed the coding agent's own sentence:\n%s", got)
	}
	if recs := audits(t, r); len(recs) != 0 {
		t.Errorf("an unmanaged project left %+v: a record is about a managed project's step (D1025)", recs)
	}
}

// The owner's own terminal on a managed project takes no confirmation either,
// and this is the ruling of 2026-11-01 in one test: "the whole point of a
// managed project is that YOU manage it on my behalf without all these
// prompts". The marks are read because this is exactly the session the run's
// one confirmation would have stopped, the gate judges each document as the
// stage reaches it, and the verdict is what applies it — the plan the stages
// print is still printed, and the admission is in the owner's own bucket.
//
// Nothing is typed and nothing is on the input for a question to read: the
// terminal's stdin is empty, so a run that asked at all would stop where it
// asked, and no apply would run.
func TestUpdateManagedTerminalAsksNothing(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	fakeTerminal(t)
	updating(t, r)
	r.setPlan(t, change(additive, "create"))

	got, err := updateRun(t, r, "update")
	if err != nil {
		t.Fatalf("a managed project's own terminal was refused: %v\n%s", err, got)
	}
	if n := len(r.ran(t, "apply")); n == 0 {
		t.Errorf("no apply ran, so the gate's verdict did not stand in for the confirmation:\n%s", got)
	}
	for _, no := range []string{"Type " + initProjectName + " to apply all of the above", "confirmed by --yes", "Type " + initProjectName + " to confirm"} {
		if strings.Contains(got, no) {
			t.Errorf("a managed project's own terminal printed the question %q:\n%s", no, got)
		}
	}
	// The step's own record is the whole of what the owner reads: the sentence
	// accounting for the confirmation the verdict replaced is what made a
	// finished step read as a question (the owner's run of 2026-11-27/28).
	if strings.Contains(got, initflow.GateProceeded()) {
		t.Errorf("a step that needs no answer read the sentence of a confirmation:\n%s", got)
	}
	// The review is the run's own account of what it would do, and the gate
	// stands in for the confirmation it used to precede: the screen is the
	// steps (§9.2), so it is read from the log the run keeps, and -v brings it
	// back to the terminal.
	whole := got + newestLog(t, "update")
	if !strings.Contains(whole, "Review: project ") {
		t.Errorf("the run took no confirmation and printed no review of what it would do:\n%s", whole)
	}
	recs := audits(t, r)
	if len(recs) == 0 {
		t.Fatal("a managed project's own terminal applied a step and filed nothing: the record is the half of the safety the prompt used to carry")
	}
	admitted := 0
	for _, rec := range recs {
		if rec.Verdict == managedmode.AuditAdmitted {
			admitted++
		}
		if rec.AgentMarker != "" {
			t.Errorf("a record of a person's own run names the marker %q", rec.AgentMarker)
		}
	}
	if admitted == 0 {
		t.Errorf("the day holds no admission for a step that applied: %+v", recs)
	}
}

// TestUpdateManagedDefaultViewShowsTheStepsOnly: the owner's third word on the
// subject (2026-11-13) is what §9.2 promised all along — one line per step and
// the closing line. In a managed project nothing else of the run's own account
// reaches the screen: not the review it would print for a confirmation, not the
// goal sentence, not the shared config's publish, not the plugin stage's claude
// subprocess. Every one of them is in the log the run keeps, which is what makes
// the screen's silence the routing's doing and not a run that printed none of
// it, and -v is what brings them back (initRun.stageDetail).
//
// The rig is a checkout with a plugin to install and the owner's own terminal:
// the session the review is printed for, and the one where the gate stands in
// for the confirmation the review used to precede.
func TestUpdateManagedDefaultViewShowsTheStepsOnly(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	fakeTerminal(t)
	updating(t, r)
	r.setPlan(t, change(additive, "create"))
	dir := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", initProjectName, ""))
	t.Chdir(dir)
	checkoutFile(t, filepath.Join(dir, ".claude", "settings.json"), wiredAt("v0.5.0"))
	f := testutil.NewClaudePluginFake(t, "[]", "[]")
	f.On(t, "plugins", userInstall("0.2.0"), argsInstall...)
	useFakeClaude(t, f)

	out, errOut, _ := executeScreen(t, "", "update")
	got := out + errOut
	log := newestLog(t, "update")
	for _, prose := range []string{"Review: project ", "Who gets access", "will do (project ", "published the shared config", "running: "} {
		if strings.Contains(got, prose) {
			t.Errorf("the default view of a managed update printed %q:\n%s", prose, got)
		}
		if !strings.Contains(log, prose) {
			t.Errorf("the run printed no %q at all: the screen's silence about it is not the routing's doing, so this arm proves nothing\n%s", prose, log)
		}
	}
	// The other half of the promise: the steps and the closing line are what is
	// left on the screen.
	lines := reportLines(out)
	if l := stepLineOf(lines, initflow.Installation); !strings.HasPrefix(l, markDone+" "+initflow.DisplayName(initflow.Installation)+" ") {
		t.Errorf("the applied step is not on the screen: %q\n%s", l, got)
	}
	// The preflight writes nothing, so its line is the log's alone (D4441).
	if l := stepLineOf(reportLines(log), initflow.Preflight); !strings.HasPrefix(l, markUnchanged+" "+initflow.Preflight) {
		t.Errorf("the run's first step is not in the log: %q\n%s", l, log)
	}
	if l := stepLineOf(lines, initflow.Preflight); l != "" {
		t.Errorf("a step that changed nothing is on the screen: %q\n%s", l, got)
	}
	if last := lines[len(lines)-2]; !strings.HasPrefix(last, "Log: ") || !isRule(lines[len(lines)-1]) {
		t.Errorf("the screen does not end on the summary's log line and its rule: %q\n%s", last, got)
	}
}

// catalogEntryPlan is the plan an added catalog entry leaves on the
// installation root, as check 292's log holds it (the owner's, 2026-11-26): the
// catalog check job's configuration — the env the catalog is read out of, which
// is what the entry moved — and a project child's job, the repository the
// entry's own jobs run from. Both are the module's `google_cloud_run_v2_job`,
// and both are in the cover's tables.
func catalogEntryPlan() []planChange {
	return []planChange{
		jobUpdate("module.installation.google_cloud_run_v2_job.catalog_check[0]"),
		jobUpdate(`module.project["fugaro-p-acme-0123456789ab"].google_cloud_run_v2_job.this`),
	}
}

// jobUpdate is one Cloud Run job's in-place update with its configuration
// moved: the before/after views the plan carries, shaped as the modules write
// them (a one-element template list, the container's env among its fields), so
// the changed path is the sensitive location the step's warning line names.
func jobUpdate(addr string) planChange {
	job := func(catalog string) map[string]any {
		return map[string]any{"template": []any{map[string]any{"template": []any{map[string]any{
			"containers": []any{map[string]any{
				"image": "us-east5-docker.pkg.dev/" + initProject + "/fugaro/fugaro@sha256:0000",
				"env": []any{
					map[string]any{"name": "FUGARO_PROJECT", "value": initProject},
					map[string]any{"name": "FUGARO_IMAGE_CATALOG", "value": catalog},
				},
			}},
		}}}}}
	}
	return planChange{"address": addr, "type": "google_cloud_run_v2_job",
		"change": map[string]any{"actions": []string{"update"},
			"before": job(`{"version":2,"catalog":{"entries":[{"name":"tools"}]}}`),
			"after":  job(`{"version":2,"catalog":{"entries":[{"name":"tools"},{"name":"chk292"}]}}`)}}
}

// TestUpdateManagedAppliesInASessionNobodyIsAt is check 292's own case: a
// managed project, a session nobody is at — no coding agent's marker, no
// terminal, no --json and no --non-interactive, which is the pipe a script, a
// cron or a sandbox check drives the command in — and the plan an added catalog
// entry leaves (catalogEntryPlan).
//
// The step applies and nothing is confirmed. What answers for it is the run's
// own confirmation — the read of the two marks, which is the same answer the
// owner's own terminal gets on a managed project (D1016, the ruling of
// 2026-11-01) — because there is no one to put a question to: a run that asked
// here would be asking a person who is not there, which is the prompt the
// managed case exists to remove. What check 292 read instead was "CONFIRM
// (project …): 0 imports, 0 creates, 7 updates applied …" and then "the
// confirmation of this step needs a real terminal": the session rule answered
// for the marks at the terminal only, a pipe carries no marker and is no
// terminal, and the step kept a confirmation it asked of nobody.
//
// The plan is one the run's own cover covers (tf.Cover, whose tables name the
// job and the paths an entry moves), so the step is one the run may take
// silently; a plan outside it — a delete, a replace, an IAM binding — asks its
// own question and refuses in this session, which is the half that must not
// move.
//
// The plugin stage is current in this rig — Claude Code's own record of the
// installed plugin, at this release's version — which is the machine a by-hand
// update leaves behind: a stage with work of its own still stops the run, and
// that stop is the stage's own and not this plan's.
func TestUpdateManagedAppliesInASessionNobodyIsAt(t *testing.T) {
	r := updateManagedRig(t)
	clearAgentMarkers(t)
	noTerminal(t)
	updating(t, r)
	r.setPlan(t, catalogEntryPlan()...)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	checkoutFile(t, filepath.Join(cfg, "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"fugaro@fugaro":[{"scope":"user","version":"0.2.0"}]}}`)

	got, err := updateRun(t, r, "update")
	if err != nil {
		t.Fatalf("a managed project's update stopped in a session nobody is at: %v\n%s", err, got)
	}
	for _, asked := range []string{"CONFIRM", "needs a real terminal", "[y/N]"} {
		if strings.Contains(got, asked) {
			t.Errorf("the run put a confirmation to a session nobody is at (%q):\n%s", asked, got)
		}
	}
	// The installation stage's own apply, and installation-2's behind it: the
	// stage that re-applies the root once the images stage has moved the base
	// image the scheduled jobs run FROM (R7). Both are the one document.
	if n := len(r.ran(t, "apply")); n != 2 {
		t.Errorf("%d terraform apply(s) ran, want the two the run covered:\n%s", n, got)
	}
	// The sentence the covered step prints is the run's own account of it and
	// goes where that account goes (initRun.stageDetail): the log, which is
	// where a run that is not --verbose keeps it.
	if log := newestLog(t, "update"); !strings.Contains(log, initflow.GateOrdinary()) {
		t.Errorf("the applied step does not say what covered it, so nothing reads as the run's own account:\n%s", log)
	}
	recs := audits(t, r)
	if len(recs) != 2 || recs[0].Verdict != managedmode.AuditAdmitted {
		t.Fatalf("%d record(s) after an admitted plan, want two admitted: %+v", len(recs), recs)
	}
	if recs[0].AgentMarker != "" {
		t.Errorf("the record names a coding agent's marker (%q), and this session carries none: %+v", recs[0].AgentMarker, recs[0])
	}
}

// TestUpdateManagedImagesStageAppliesInACodingAgentsSession is #7127 through
// the whole run: a managed project, a coding agent's session (a marker, no
// terminal, nothing typed, no --json — the release canary's own call,
// scripts/release-canary.sh) and an images stage with the release's base image
// really to pin, which is what puts the stage's own confirmation in front of
// the gate at all. The pin is an ordinary step, the run's one confirmation
// covered it at a person's terminal, and on a managed project the gate stands
// in for it in this session exactly as it does at that terminal and in a
// session nobody is at: the stage applies, and the stages behind it run.
//
// The mutation it catches is a step that refuses the session before it asks
// whether the gate stands in: it leaves images for the owner, the stages that
// need it read "waits for images" and do not run, and the run exits 1 with 22
// steps not run — the canary red.
//
// The run still ends at the policy stage, and that is the step's own refusal
// and not this one's: the node is a document no plan gate judges (D1026), so a
// session may not write it (the same one the canary's own project, with a
// published node under this release, has nothing to do in). The rig is the
// converge one because it is the world where the images stage has the pin to
// make; the marks are its own.
func TestUpdateManagedImagesStageAppliesInACodingAgentsSession(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	currentRelease(t)
	t.Setenv(agentMarkers[0], "1")

	out, errOut, _ := executeStdin(t, "", "update")
	got := out + errOut
	if left := leftFor(got, initflow.Images, initflow.LeftPrompt); left != "" {
		t.Errorf("the images stage is the owner's own step in a session the gate opened: %s\n%s", left, got)
	}
	if strings.Contains(got, "not run (they need "+initflow.Images+")") {
		t.Errorf("the stages behind the images stage did not run:\n%s", got)
	}
	// The sentence the gate's own step prints goes where the run's account goes:
	// the log, which is where this session keeps it.
	if log := newestLog(t, "update"); !strings.Contains(log, initflow.AgentProceeded(agentMarkers[0])) {
		t.Errorf("the images step does not say what it proceeded on:\n%s", log)
	}
	// And the pin the stage is for is recorded at this release, which only an
	// applied images stage does.
	lc, lerr := localcfg.Load(installationConfigPath())
	if lerr != nil {
		t.Fatal(lerr)
	}
	if pin, want := lc.BaseImages["base"], r.pinnedBase("base", convergeRelease); pin != want {
		t.Errorf("the config records base %q, want the release's pin %q:\n%s", pin, want, got)
	}
}

// The control the whole rule is read against, in the shape T3 of
// docs/managed-flag-ergonomics leaves it: the same run on an installation the
// managed read answers is not managed. TN1's stop reads the fact at the head of
// `fugaro update` and refuses the run there (D1541) — and it is the fact that
// decides it, not the session: a person at the terminal and a session with
// nobody at it are answered the same way, nothing is applied, nothing is filed,
// and nothing reads the run's input.
//
// The promise the gate's own refusal used to be told apart from — "no gate
// stands on a project that is not managed, so the step asks its own
// confirmation and a person's being there is the answer to it" (T7) — is not
// reachable through this door any more: no step of `fugaro update` runs on a
// project that is not managed, so the step's own refusal never gets to be said.
// The mutations caught: a head stop that answered the session rather than the
// fact (one arm would then apply a step, or read the step's refusal), and
// initRun.gateUnderway answering true for every project.
func TestUpdateManagedTerminalControlKeepsTheRefusal(t *testing.T) {
	const additive = "module.installation.google_service_account.scheduler"
	for _, tc := range []struct {
		what     string
		terminal bool
	}{
		{"a person at the terminal: the fact is what stops the run", true},
		{"nobody at the terminal: the fact is what stops the run", false},
	} {
		t.Run(tc.what, func(t *testing.T) {
			r := updateRig(t)
			r.unmarkedInstallation(t)
			isolateGateCredentials(t)
			updating(t, r)
			r.setPlan(t, change(additive, "create"))

			spy := &readSpy{Reader: strings.NewReader("")}
			if tc.terminal {
				fakeTerminal(t)
			} else {
				noTerminal(t)
			}
			got, _, err := executeStdinReader(t, spy, "update")
			if err != nil {
				got += ErrorText(err)
			} else {
				t.Fatalf("a run converged an installation that is not managed:\n%s", got)
			}
			if !strings.Contains(got, initProject+" is not managed") {
				t.Errorf("the run was not stopped by the managed fact's own read:\n%s", got)
			}
			if spy.read {
				t.Errorf("a run in a project that is not managed read its own input: nothing is typed at a confirmation any more (T7):\n%s", got)
			}
			if strings.Contains(got, "Type "+initProjectName) || strings.Contains(got, "[y/N]") {
				t.Errorf("a project that is not managed asked a question:\n%s", got)
			}
			if strings.Contains(got, initflow.GateProceeded()) || strings.Contains(got, initflow.GateOrdinary()) {
				t.Errorf("a project that is not managed printed the managed gate's sentence:\n%s", got)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("a project that is not managed applied %d step(s):\n%s", n, got)
			}
			if strings.Contains(got, "needs a real terminal") {
				t.Errorf("the refusal is a step's own, so a stage ran on a project that is not managed:\n%s", got)
			}
			if recs := audits(t, r); len(recs) != 0 {
				t.Errorf("a project that is not managed filed %+v", recs)
			}
		})
	}
}

// The plugin stage asks nothing and reads nothing, in every world it can run
// in — managed or not, a person at the terminal or nobody. The question it used
// to ask was the settings write's ("Write this to .claude/settings.json?
// [y/N]"), and that write went with the merge (U2, D949): what is left is the
// install in Claude Code, which no terminal and no --yes decides, and the file
// an older fugaro left comes out of all four worlds byte for byte. The stage is
// called directly, which is the call the loop makes, and the stdin is EMPTY.
func TestUpdateManagedPluginStageAsksNothing(t *testing.T) {
	releaseBuild(t, "0.2.0")
	for _, tc := range []struct {
		name     string
		managed  bool
		terminal bool
	}{
		{"managed, a person at the terminal", true, true},
		{"managed, nobody at the terminal", true, false},
		{"not managed, a person at the terminal", false, true},
		{"not managed, nobody at the terminal", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testutil.NewClaudePluginFake(t, "[]", "[]")
			f.On(t, "plugins", userInstall("0.2.0"), argsInstall...)
			settings := wiringCheckout(t, settingsWithOthers)
			withTerminal(t, tc.terminal)
			e, out := stageEngine(t, "", &initOptions{})
			spy := &readSpy{Reader: strings.NewReader("")}
			e.r.in = bufio.NewReader(spy)
			e.r.cmd.SetIn(spy)
			if tc.managed {
				e.r.gate = &initGate{managed: true}
			}
			useFakeClaude(t, f)
			s := newPluginStage(e)
			if _, err := s.Apply(t.Context(), initflow.Env{Interactive: tc.terminal}); err != nil {
				t.Fatalf("the plugin step was stopped (%v), and it has nothing to ask:\n%s", err, out.String())
			}
			if got, _ := os.ReadFile(settings); string(got) != settingsWithOthers {
				t.Errorf("the step wrote the checkout's settings:\n%s", got)
			}
			if spy.read {
				t.Errorf("the step read the input: nothing is typed at this step any more (U2, D949):\n%s", out.String())
			}
			for _, bad := range []string{"[y/N]", "extraKnownMarketplaces", initflow.GateOrdinary()} {
				if strings.Contains(out.String(), bad) {
					t.Errorf("the step says %q, and it writes nothing in the checkout:\n%s", bad, out.String())
				}
			}
			if calls := callArgs(f.Calls(t)); !slices.ContainsFunc(calls, func(a []string) bool { return slices.Equal(a, argsInstall) }) {
				t.Errorf("the machine's own install did not happen: %q\n%s", calls, out.String())
			}
		})
	}
}

// The secrets stage is never admitted (§3.2), whatever the project is: a step
// whose whole subject is a secret the user types has nothing a gate could read
// — no plan, no digest, no rule — so the gate does not name it. This is the
// gate's own narrowing (D1011's never-list) and the reason the map has no entry
// for it.
//
// What a coding agent's session gets instead is the line the stage's own door
// answers it with (D3425): the commands that store each missing name, and the
// update going on past the stage — no step left for the owner, because nobody
// was stopped on this one.
func TestUpdateManagedNeverAdmitsTheSecretsStage(t *testing.T) {
	if !gateNeverStages[initflow.Secrets] {
		t.Fatal("the gate names the secrets stage: a step whose document is a secret has nothing the gate could judge")
	}
	spy := &readerSpy{Reader: strings.NewReader("")}
	r := newSecretsRig(t, bitbucketOrigin, spy)
	t.Setenv("CLAUDECODE", "1")
	// The gate open and the project managed: the state a run is in when it
	// reaches this stage, so what the stage does here is the stage's own doing
	// and not the gate's absence.
	r.e.r.gate = &initGate{managed: true}
	r.e.r.o.door = updateDoor.name

	res, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if spy.read || r.store.setCalls() != 0 {
		t.Fatalf("the secrets stage read stdin (%v) or stored a secret (%d sets) with the gate open", spy.read, r.store.setCalls())
	}
	if stateOf(res, initflow.Secrets) != initflow.Skipped || len(res.Left) != 0 {
		t.Fatalf("the secrets stage is %s with %d step(s) left, want the session skipped and nothing left", stateOf(res, initflow.Secrets), len(res.Left))
	}
	if line := stageDetailOf(res, initflow.Secrets); !strings.Contains(line, "fugaro creds set") {
		t.Errorf("the session's skip names no command that stores the value: %q", line)
	}
	if len(r.store.secrets) != 0 {
		t.Errorf("a secret was stored: %v", r.store.secrets)
	}
}

// The stage that provisions money-bearing infrastructure reaches an agent's
// session through the gate like every other stage of an update (D3425), and no
// flag of this door may apply it: it is `noYes` in the stage table, so a clean
// plan verdict cannot reach it (D1026: the gate narrows, and a stage --yes
// never covered has nothing to narrow). What refuses it in a session is the
// stage's own fence, which is AG2b's to lift.
//
// The credentials service's own block is not a stage of its own (DON1, the
// owner's ruling of 2026-11-05): it is written by every installation's own
// confirmed apply now, and the service's own image is moved by the stage after
// the policy migration. What keeps both out of an agent's session is the guard
// they share (init_stages.go's ensureCredentialsService and moveCredentialsImage),
// which is tested where it lives (init_credentials_test.go,
// TestUpdateInAnAgentSessionPinsNoCredentialsImage).
func TestUpdateManagedLeavesComputeOwnerRun(t *testing.T) {
	name := initflow.Compute
	if initflow.YesCovers(name) || initflow.RunCovers(name) {
		t.Errorf("--yes covers the %s stage: it is money or permanent", name)
	}
	if gateNeverStages[name] {
		t.Errorf("the gate never names the %s stage: D3425's rule is that an agent's update reaches every stage, and this one's own fence is what refuses it", name)
	}

	r := updateManagedRig(t)
	updating(t, r)
	// The compute stage is not this door's to reach at all: the flag is
	// setup's, and the refusal says so before anything runs.
	r2 := updateManagedRig(t)
	updating(t, r2)
	got, err := updateRun(t, r2, "update", "--provision-batch")
	if err == nil || !strings.Contains(got, "fugaro update does not take --provision-batch") {
		t.Errorf("this door took --provision-batch (err %v):\n%s", err, got)
	}
	if n := len(r2.ran(t, "apply")); n != 0 {
		t.Errorf("the run applied %d plan(s) on its way to refusing the compute stage", n)
	}
}

// The credentials-service stage is one the gate opens, and this is the entry
// no other test can drop silently: a coding agent's session never reaches the
// gate here at all — the stage's own skip answers a marker first
// (init_stages.go's newCredentialsStage returns credentialsSessionHeld, and the
// loop checks every stage before it runs any), so the entry's whole answer is
// the one a PERSON at the terminal on a managed project gets.
//
// The shape is therefore that person: the installation root planned for a
// change §4.1 refuses to apply (an authoritative IAM resource, D1549's kind:
// a bucket removal now leaves the owner a command, T9), and the last read of
// its saved plan — the credentials stage's own, the third plan since D4443 — refused. The two arms are the
// entry's own answer and its mutation: under the gate the step is left for the
// owner and the run carries on, and with the entry dropped the same refusal
// stops the run instead and leaves the owner nothing.
func TestUpdateManagedGatesTheCredentialsServiceStage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove bool
	}{
		{"under the gate", false},
		{"entry dropped", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.remove {
				gateNeverStages[initflow.CredentialsService] = true
				t.Cleanup(func() { delete(gateNeverStages, initflow.CredentialsService) })
			}
			got, applies := credentialsStageRun(t)
			if tc.remove {
				// The run stops where the gate used to stand: the stage refuses
				// the plan itself either way — nothing applies a plan nothing
				// admitted — and what the entry decides is WHO answers that
				// refusal, the loop turning it into the owner's own step with
				// the entry and into a run failure without it.
				if stopped := stoppedStage(got); stopped != initflow.CredentialsService {
					t.Fatalf("the run stopped at %s, want the credentials-service stage:\n%s", stopped, got)
				}
				if strings.Contains(got, "left for you ("+initflow.CredentialsService+", ") {
					t.Errorf("a stage this door does not gate left the owner a step, which is the answer the entry exists to give:\n%s", got)
				}
				return
			}
			// The first apply carries what installation-2 and the audience fill
			// would have moved, both known before it here (D4443).
			if applies != 1 {
				t.Errorf("%d applies reached the fake, want the installation stage's one alone: the credentials stage's plan was refused and nothing of it may be applied:\n%s", applies, got)
			}
			if s := stoppedStage(got); s != "(the summary names no failed stage)" {
				t.Fatalf("the run failed at %s: the gate's refusal is the owner's step, not a failure:\n%s", s, got)
			}
			// LeftRefused and not LeftCommand: the plan carries no removal, so
			// the owner's --allow-delete admits nothing of it (gateDeleteLeft
			// finds no listable address) and what the gate leaves is D1012's
			// refusal step, a verdict with no command to run.
			left := leftFor(got, initflow.CredentialsService, initflow.LeftRefused)
			if left == "" {
				t.Fatalf("the credentials-service stage was not left for the owner:\n%s", got)
			}
			for _, want := range []string{"managed gate refused this step", "an authoritative IAM resource"} {
				if !strings.Contains(left, want) {
					t.Errorf("the step left for the owner does not name %q:\n%s", want, left)
				}
			}
		})
	}
}

// credentialsStageRun is one `fugaro update` at the owner's own terminal
// on a managed project, with the plan the gate refuses in front of the
// credentials-service stage. The installation root's saved plan is shown more
// than once in a run — every stage that judges that root reads it again — and
// the credentials stage's own read is the FOURTH of them (the installation stage's one folded apply reads its plan three times; installation-2 and the audience fill plan nothing since D4443), so the refused
// document is the last step of the ordered list (faketerraform's keyed script
// consumes a list in order and repeats its last step). A run that reads the
// root one more time before this stage leaves the list a step short, and the
// test then fails on the credentials stage being applied instead of left,
// rather than passing quietly.
//
// Returns the run's own output, and the applies that reached the fake.
func credentialsStageRun(t *testing.T) (string, int) {
	t.Helper()
	r := newConvergeRig(t, staleNode(t))
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
	r.script["show -json"] = r.script["show"]
	r.script["plan@installation"] = map[string]any{"exit": 2}
	admitted := map[string]any{"stdout": planJSON(t, change("module.installation.google_service_account.scheduler", "create"))}
	refused := map[string]any{"stdout": planJSON(t, iamBindingCreate())}
	r.script["show@installation"] = []any{admitted, admitted, admitted, refused}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		// The intake this run deploys: its block is written by the same stage,
		// and its audience comes back from the same outputs.
		"intake": intakeServiceOutput(),
	})}
	r.save(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	currentRelease(t)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		out += ErrorText(err)
	}
	return out + errOut, len(r.ran(t, "apply"))
}

// A run whose own arguments shape the installation is refused the gate, and it
// is refused it for the reason §3.2 gives those arguments: the cover's Listed
// members are read from THIS run's options (accessLists reads spec.Launchers,
// spec.Operators and the budget admins into tf.Cover.Listed), so a session that
// passed --operator, --admin or --budget-admin would have the gate judge a
// plan against the list it just wrote — §4.1's rules 4 and 5 refuse exactly the
// grant such a plan makes, and the flag would walk around both by making it
// covered. --budget with --billing-account sets the cover's Billing the same
// way, and the rest of initOptions.installationFlags changes what the
// installation is. The state bucket is the same answer
// (`shapesTheInstallation`); the owner's delete list is not one of them any
// more, because no argument writes it (D3431).
//
// Every row is therefore today's refusal, whole: the same plan that the
// widening flag would have had admitted is refused in the session's own words,
// nothing is applied, and — the property a flag asked beside the door has — the
// gate read nothing and no record exists, because no verdict was ever made. The
// plan grants a member the run's own --operator would have listed, which is the
// exact shape the hole was found with.
func TestUpdateManagedRefusesASessionWideningFlag(t *testing.T) {
	const outsider = "user:not-listed@example.com"

	for _, tc := range []struct {
		name string
		args []string
		// rig is the world the row runs in, when it is not the managed rig the
		// rows share: --budget-admin is the one flag here that only exists
		// beside another installation flag (--firebase-project, init.go's
		// check) and only reaches a stage at all in an installation whose local
		// config names its shared budget backend.
		rig func(t *testing.T) *initRig
	}{
		{"operator", []string{"--operator", outsider}, nil},
		{"admin", []string{"--admin", outsider}, nil},
		{"budget-admin", []string{"--firebase-project", fpID, "--budget-admin", outsider}, func(t *testing.T) *initRig {
			r := newFBRig(t)
			r.managedRuns(t, initProjectName, initProject)
			t.Setenv("CLAUDECODE", "1")
			isolateGateCredentials(t)
			return r.initRig
		}},
		{"budget and billing account", []string{"--budget", "1", "--budget-currency", "USD", "--billing-account", billingAcc}, nil},
		{"state bucket", []string{"--state-bucket", initStateBucket}, nil},
		// --region rewrites the persisted region (and the cover's region and
		// registry), --github-app-id the App ID the repository jobs carry: both
		// are written to the local config by an apply this gate would admit.
		// The region is the installation's own here, because another one is
		// refused before the gate is ever asked (LP8, D3088): the row is about
		// the flag a session may not pass, and that refusal is the flag's.
		{"region", []string{"--region", "us-east5"}, nil},
		{"github app id", []string{"--github-app-id", "123456"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := updateManagedRig(t)
			if tc.rig != nil {
				r = tc.rig(t)
			}
			updating(t, r)
			r.setPlan(t, grantChange("state", outsider, "roles/storage.objectViewer", "create"))

			got, err := updateRun(t, r, append([]string{"update"}, tc.args...)...)
			if err == nil {
				t.Fatalf("a session that shaped the installation ran to the end:\n%s", got)
			}
			if n := len(r.ran(t, "apply")); n != 0 {
				t.Errorf("%d terraform apply(s) ran under a flag no gate may open a stage for:\n%s", n, got)
			}
			// The log holds the refusal whole; the terminal's line is its first
			// clause (report.Brief). Both are read, because "a step was judged"
			// is a claim about a sentence that must appear nowhere at all.
			log := namedLog(t, got)
			if !strings.Contains(log, initflow.AgentRefusal("CLAUDECODE")) {
				t.Errorf("the session did not read the refusal it has always read:\n%s", log)
			}
			if strings.Contains(log, initflow.AgentProceeded("CLAUDECODE")) ||
				strings.Contains(log, managedmode.NotConverged) {
				t.Errorf("a step was judged under a flag that shapes the installation:\n%s", log)
			}
			if recs := audits(t, r); len(recs) != 0 {
				t.Errorf("a run no gate judged left %+v", recs)
			}
		})
	}
}

// The rules stage is the one judged step of this command whose document is not
// a Terraform plan (spec §4.2: "it is a document the binary carries, so the plan
// IS the generation"). In a managed project with a coding agent's session, a
// stale deployed generation is one the gate admits: the session deploys it, and
// the admission is recorded with the digest of the generation this binary
// carries — which is what an owner reads afterwards to check that the rules
// that landed are the release's own.
func TestUpdateManagedRulesStageUnderTheGate(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	// The rig's world plans an additive change (updating), which is what lets
	// the installation step run to its apply: a step that plans nothing has no
	// paper for the gate either, and the run would stop at the installation's
	// own local-config write — a file write of this machine, not a cloud write,
	// and one this task deliberately leaves asking.
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))

	out, errOut, err := executeStdin(t, "", "update")
	got := out + errOut
	if err != nil {
		t.Fatalf("a managed project's agent session did not deploy the rules generation (%v):\n%s", err, got)
	}
	if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the admitted rules step did not say it proceeded:\n%s", got)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	if !infra.SameJSON(db.Rules(), gen) {
		t.Errorf("the rules deployed are not this binary's generation:\n%s", got)
	}
	if want := strconv.Itoa(projectpolicy.RulesVersion); rulesMarkerOn(t, db) != want {
		t.Errorf("the deployed generation marker is %q, want %q:\n%s", rulesMarkerOn(t, db), want, got)
	}
	// One record per judged step and not one per run: the installation's plan
	// and the rules generation are two documents, and each carries its own
	// digest. The rules' own is the one this test is about.
	recs := audits(t, r)
	want := gateDigest(gen)
	found := false
	for _, rec := range recs {
		if rec.Verdict != managedmode.AuditAdmitted {
			t.Errorf("a step of this run left %+v, want every record admitted", rec)
		}
		if rec.Command != "fugaro update" {
			t.Errorf("the record names the command %q", rec.Command)
		}
		if rec.PlanDigest == want {
			found = true
		}
	}
	if !found {
		t.Errorf("no record carries the digest of the generation this binary carries (%s): %+v\n%s", want, recs, got)
	}
}

// --plan-only applies nothing, and the gate does not change that: the flag is
// asked before any mark is read, so an agent's plan-only run in a managed
// project is the read-only account it has always been — no apply, no record,
// and the step shown as one that would be applied.
func TestUpdateManagedPlanOnlyStillAppliesNothing(t *testing.T) {
	r := updateManagedRig(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))

	got, err := updateRun(t, r, "update", "--plan-only")
	if err != nil {
		t.Fatalf("--plan-only failed (%v):\n%s", err, got)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("--plan-only applied %d plan(s) in a managed project:\n%s", n, got)
	}
	if strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("a plan-only run read the coding agent's own admission sentence:\n%s", got)
	}
	if n := markReads(r); n != 1 {
		t.Errorf("--plan-only read the managed marker %d time(s), want the one read the installation has always made: the answer cannot change what a plan-only run does", n)
	}
	if recs := audits(t, r); len(recs) != 0 {
		t.Errorf("a plan-only run left %+v: it applied nothing to record", recs)
	}
	// The step is the read-only account it always was: the plan is shown, the
	// table says it would apply it, and the run ends by naming the plan file
	// instead of a write. A step that never reached its plan reads as left for
	// the user or as waiting, and both fail here.
	for _, want := range []string{"will do", "installation", "1 creates", "--plan-only: nothing applied; the plan is"} {
		if !strings.Contains(got, want) {
			t.Errorf("the step is not reported as one that would be applied, missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "left for you") {
		t.Errorf("a plan-only run in a managed project left a step for the owner, though it applies nothing:\n%s", got)
	}
}

// The policy stage is the other judged step of this command whose document is
// not a Terraform plan: the node the stage is about to publish, byte for byte
// (policyMigration.payload — the bytes its conditional write puts at the shared
// path). A node a release behind this binary is a node the gate admits in a
// managed project, and the record it leaves names the two questions the step
// asked before writing — the database is this installation's (D1017) and this
// machine's config is not behind the published node (D854) — rather than a
// value from the node.
func TestUpdateManagedPolicyStageUnderTheGate(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	// The rig's world plans an additive change, which is what lets the
	// installation step run to its apply (see the rules stage's test).
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	// A node a release before this binary's, with the ceiling the local config
	// states: the migration is the one write, and it loosens nothing.
	db.Set(projectpolicy.PathShared(), managedV3Node())

	out, errOut, err := executeStdin(t, "", "update")
	got := out + errOut
	if err != nil {
		t.Fatalf("a managed project's agent session did not publish the policy node (%v):\n%s", err, got)
	}
	if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the admitted policy step did not say it proceeded:\n%s", got)
	}
	if v := nodeVersionOn(t, db); v != projectpolicy.Version {
		t.Errorf("the published policy is version %d, want %d: the admitted step wrote nothing\n%s", v, projectpolicy.Version, got)
	}
	gen, err := rules.Generate()
	if err != nil {
		t.Fatal(err)
	}
	rulesDigest := gateDigest(gen)
	var policy []managedmode.AuditRecord
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "not behind the published node") {
				policy = append(policy, rec)
			}
		}
	}
	if len(policy) != 1 {
		t.Fatalf("%d record(s) say the policy node was judged, want one: %+v", len(policy), audits(t, r))
	}
	rec := policy[0]
	if rec.Verdict != managedmode.AuditAdmitted {
		t.Errorf("the policy node's record reads %q, want an admission", rec.Verdict)
	}
	if rec.Command != "fugaro update" {
		t.Errorf("the record names the command %q", rec.Command)
	}
	// The digest is of the node this step wrote and not of another step's
	// document: the rules generation is the one other document of this run whose
	// digest the test can compute itself.
	if rec.PlanDigest == "" || rec.PlanDigest == rulesDigest {
		t.Errorf("the record's digest is %q, which is no document of its own (the rules generation's is %s)", rec.PlanDigest, rulesDigest)
	}
}

// A publish that loosens a ceiling is the policy stage's Typed class (D846),
// and D1026 never admits one: the node keeps every confirmation it has, nothing
// is written and nothing is recorded about it. What the session reads is the
// gate's sentence and not its own: this step's document WAS admitted by the
// rules the stage answered before the write, so the class is what refused it,
// and the sentence says which kind of step this is and that no flag reaches
// past the gate (D1023's "names the rule that refused, and the fact that a
// person is not being asked") rather than telling a session it is a session.
func TestUpdateManagedPolicyStageRefusesTheTypedLoosening(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	// The node states 3 and the local config states 5 (updateBudgetRig): the
	// publish would raise what every run of the project is admitted by.
	db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(3))

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session published a looser node:\n%s", got)
	}
	// The step's own line is what is read here and not the whole account: this
	// run also notes that the shared config was not published, which is another
	// step's refusal in the session's words and has nothing to do with the node.
	line := reachedLeftStep(t, got, initflow.Policy)
	if !strings.Contains(line, managedmode.NotConverged) {
		t.Errorf("the policy step is the user's in a sentence that is not the gate's: %s", line)
	}
	if !strings.Contains(line, "the step is one no plan gate judges, whatever the document says (D1026)") {
		t.Errorf("the refusal does not name the class rule that refused the node: %s", line)
	}
	if strings.Contains(line, initflow.AgentRefusal("CLAUDECODE")) {
		t.Errorf("the policy step reads the session's own refusal rather than what about the node the gate would not admit: %s", line)
	}
	// And what it leaves the owner is the command they run themselves (spec
	// §4.3): this refusal is about the step's CLASS and not about the plan, so
	// the step is theirs — at their own terminal, where the publish proceeds on
	// the note (the ruling of 2026-11-06). A commandless refusal here would
	// send an owner reading an agent's report to file a Fugaro issue for a
	// publish that is theirs to make, and would lose the one command the HARD
	// RULE says must work.
	want := "left for you (" + initflow.Policy + ", " + string(initflow.LeftCommand) + "): " + selfCommand() + " update"
	if !strings.Contains(got, want) {
		t.Errorf("the class refusal does not leave the owner the command they run themselves (%q):\n%s", want, got)
	}
	if got := ceilingOn(t, db); got != 3 {
		t.Errorf("the published ceiling is %v, want the 3 it had: the refused step wrote the local config's 5", got)
	}
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "not behind the published node") {
				t.Errorf("a step the gate never judged left a record: %+v", rec)
			}
		}
	}
}

// TestUpdateManagedPolicyStageRefusesTheAccountChoiceKeys: the account-choice
// members are the second thing a publish can widen that is not a ceiling, and
// the gate refuses them by the same rule. Setting one names the credential a
// mixed run's review goes out on (docs/mixed-credentials/spec.md §11), which
// is the project's decision and not a coding agent's session's, so the step
// takes the Typed class (D846) and D1026 admits no plan gate's answer for it:
// the node keeps what it had, nothing is written, and nothing is recorded.
//
// This is B7's second half. Carrying the keys into the node without classifying
// them would hand an agent's session the one publish nobody was asked about:
// the drift closes on `fugaro update`, and the run that closes it is the
// operator's own at a terminal.
func TestUpdateManagedPolicyStageRefusesTheAccountChoiceKeys(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	// This machine's file names the account for the project and for the review
	// stage; the node published below carries neither member. The ceiling is the
	// one thing the node DOES state differently, and it states a HIGHER one, so
	// the publish narrows it: what refuses this step is the account and nothing
	// else, which is why the node's ceiling is asserted to be unchanged rather
	// than read as the reason.
	r.appendConfig(t, accountChoiceConfigYAML)
	r.save(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	db.Set(projectpolicy.PathShared(), staleBudgetNode())

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session set the accounts the review credential goes out on:\n%s", got)
	}
	line := reachedLeftStep(t, got, initflow.Policy)
	if !strings.Contains(line, managedmode.NotConverged) {
		t.Errorf("the policy step is the user's in a sentence that is not the gate's: %s", line)
	}
	if !strings.Contains(line, "the step is one no plan gate judges, whatever the document says (D1026)") {
		t.Errorf("the refusal does not name the class rule that refused the node: %s", line)
	}
	account, stages := accountMembersOn(t, db)
	if account != "" || len(stages) != 0 {
		t.Errorf("the refused step wrote the account members anyway: %q / %v", account, stages)
	}
	if got := ceilingOn(t, db); got != 9 {
		t.Errorf("the published ceiling is %v, want the 9 it had: the refused step wrote the local config's 5", got)
	}
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "not behind the published node") {
				t.Errorf("a step the gate never judged left a record: %+v", rec)
			}
		}
	}
}

// TestUpdateManagedPolicyStageRefusesTheCraftGrants: the craft members are the
// third thing a publish can widen that is not a ceiling, and MC18's publish is
// what makes them reachable at all — `craft_credentials`, `craft_pools` and
// `crafts` are written from the installation's config now, so a config that
// states one hands every run of the project a token a run's calls go out on, a
// pool of them, and the crafts that name them (F12/D1628). The gate refuses it
// by the rule the account keys are refused by: the step takes the Typed class
// (D846), D1026 admits no plan gate's answer for a step that decides who is
// admitted, and a coding agent's session is left the node as it was.
//
// The file states the three blocks and changes nothing else: the node's ceiling
// is HIGHER than the local config's, so this publish narrows it, and the members
// that move are the craft grants alone.
func TestUpdateManagedPolicyStageRefusesTheCraftGrants(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	// The publish of craftMembersYAML writes all three blocks, which is the
	// widening this test is about. The node below carries one credential of its
	// own, so "the refused step wrote nothing" is read against a block that is
	// there and unchanged rather than against an absent one.
	r.appendConfig(t, craftMembersYAML)
	r.save(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	node := staleBudgetNode()
	node["craft_credentials"] = []any{map[string]any{"name": "other-main", "type": "anthropic"}}
	db.Set(projectpolicy.PathShared(), node)
	before := craftMembersOn(t, db)

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session published the crafts' credentials and pools:\n%s", got)
	}
	line := reachedLeftStep(t, got, initflow.Policy)
	if !strings.Contains(line, managedmode.NotConverged) {
		t.Errorf("the policy step is the user's in a sentence that is not the gate's: %s", line)
	}
	if !strings.Contains(line, "the step is one no plan gate judges, whatever the document says (D1026)") {
		t.Errorf("the refusal does not name the class rule that refused the node: %s", line)
	}
	if after := craftMembersOn(t, db); after != before {
		t.Errorf("the refused step wrote the craft members anyway: %s, want the %s it had", after, before)
	}
	if got := ceilingOn(t, db); got != 9 {
		t.Errorf("the published ceiling is %v, want the 9 it had: the refused step wrote the local config's 5", got)
	}
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "not behind the published node") {
				t.Errorf("a step the gate never judged left a record: %+v", rec)
			}
		}
	}
}

// TestUpdateManagedRefusesTheFirstPolicyPublish: the first node of a managed
// project is the owner's to write, whichever door the session came through —
// a first publish has no published list for its allow-list to be unchanged or
// narrower than, so every repository it names would be admitted where none was
// (M3, spec §4.1 rule 5). The policy stage's own publish makes one now (#1656),
// and the gate refuses this one exactly as it refuses the explicit door's: no
// admission, no record, and the node still absent when the run is over.
func TestUpdateManagedRefusesTheFirstPolicyPublish(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	// This machine's config states a catalog and nothing is published, which is
	// the state the stage now leaves to do. The catalog has a built entry, so
	// the catalog check job needs this installation's base image to run from.
	r.appendConfig(t, catalogConfigYAML+"base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc}\n")

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session wrote the first policy node:\n%s", got)
	}
	if !strings.Contains(got, markLeft+" "+initflow.DisplayName(initflow.Policy)+":") {
		t.Fatalf("the run did not stop at the policy stage, so nothing here was judged:\n%s", got)
	}
	if v := db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the refused first publish wrote the node: %v", v)
	}
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "not behind the published node") {
				t.Errorf("a step the gate never admitted left a record: %+v", rec)
			}
		}
	}
}

// The one failure this step has of its own: a node write with no bytes to write
// is a step whose document does not exist, and a document nobody could read is
// never applied (D1012's direction, the same one managed.Gate takes for a plan
// terraform cannot read). The step stops in the gate's sentence rather than
// being published empty, and it stops before M6's helper is asked anything at
// all: no verdict is left held afterwards and no record is written.
//
// The migration the command itself builds never has an empty payload — it is
// rendered from the node and this machine's config — so the step is driven
// directly with the one field that makes its own contract true, which is what
// makes this a check of the contract rather than of a state a run can reach.
func TestUpdateManagedPolicyStageRefusesAnEmptyNode(t *testing.T) {
	r := updateManagedRig(t)
	run := &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, cmd: NewRootCmd()}
	run.gate = &initGate{managed: true}
	s := &policyMigrateStage{e: &initEngine{r: run}}
	admitted, err := s.gateStep(context.Background(), &policyMigration{moved: []byte{}})
	if !admitted {
		t.Errorf("a step with no document was left to its own confirmation: an empty node would be published")
	}
	var ge *initflow.GatedError
	if !errors.As(err, &ge) {
		t.Fatalf("the refusal is %v, want the gate's own sentence", err)
	}
	if ge.Reason != gateUnreadable {
		t.Errorf("the refusal reads %q, want %q", ge.Reason, gateUnreadable)
	}
	if ge.Refusal != initflow.GateRefusedUnread {
		t.Errorf("the refusal is classified %v, want %v: there was no document for a cover to refuse, so the left-for-you must not blame one", ge.Refusal, initflow.GateRefusedUnread)
	}
	if run.gate.g.judged != nil {
		t.Errorf("the gate judged a document that does not exist: %+v", *run.gate.g.judged)
	}
	for _, rec := range audits(t, r) {
		t.Errorf("a step that was never judged left a record: %+v", rec)
	}
}

// The workspace stage is a stage of the managed gate, like the policy one: its
// document is the node it publishes (docs/workspaces/spec.md §6 — W2's publish
// "runs under the gate update already opens"), and in a coding agent's session
// the run therefore converges here rather than stopping with needs-you. The
// record is the owner's own table in the local config and the gate's questions
// are the policy stage's two, so what the mark stands in for is the ordinary
// y/N and never the owner's word about the group itself.
//
// The write here removes a member the node carries and the table does not: that
// is the ordinary write this step is — the two writes it never converges, the
// group's first record and a widening, are the class rule's own tests below.
func TestUpdateManagedWorkspaceStageUnderTheGate(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	// The policy node is a release behind, so that stage's own write is the
	// migration it admits: this test is about the stage after it, and a first
	// publish there is the one write a session is never admitted (D854).
	db.Set(projectpolicy.PathShared(), managedV3Node("github/owner/repo-a", "github/owner/repo-b", "github/owner/repo-d"))
	appendWorkspaceConfig(t, r, wsOwnerTable+wsOwnerCap)
	// The node the table replaces: member-b as the table declares it (and no
	// widening anywhere in it) plus a member this table does not declare, so
	// this publish removes rather than admits.
	db.Set(projectpolicy.PathWorkspace(initProjectName), map[string]any{
		"version": projectpolicy.WorkspaceVersion,
		"name":    initProjectName,
		"members": []any{
			wsPublishedMember("member-b", "owner/repo-a", "owner/repo-b"),
			wsPublishedMember("member-c", "owner/repo-c"),
		},
		"cap": map[string]any{"monthly_micros": 25_000_000},
	})

	out, errOut, err := executeStdin(t, "", "update")
	got := out + errOut
	if err != nil {
		t.Fatalf("a managed project's agent session did not publish the workspace node (%v):\n%s", err, got)
	}
	if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the admitted workspace step did not say it proceeded:\n%s", got)
	}
	node := wsNode(t, db, initProjectName)
	if v := wsNumber(t, node["version"]); v != projectpolicy.WorkspaceVersion {
		t.Errorf("the published workspace is version %d, want %d: the admitted step wrote nothing\n%s", v, projectpolicy.WorkspaceVersion, got)
	}
	if got := wsMembers(t, db, initProjectName); !slices.Equal(got, []string{"member-b"}) {
		t.Errorf("the published members are %v, want [%s]", got, "member-b")
	}
	// The record is of the node THIS step wrote and not of another step's
	// document: the rules the stage answered before the write are what tells
	// the two records apart, both of which a run under the gate leaves.
	var workspace []managedmode.AuditRecord
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "the published node is one this binary's own may write over") {
				workspace = append(workspace, rec)
			}
		}
	}
	if len(workspace) != 1 {
		t.Fatalf("%d record(s) say the workspace node was judged, want one: %+v", len(workspace), audits(t, r))
	}
	if rec := workspace[0]; rec.Verdict != managedmode.AuditAdmitted {
		t.Errorf("the workspace node's record reads %q, want an admission", rec.Verdict)
	}
}

// TestUpdateManagedPublishesTheCredentialsNodeForAPublishedRecord is the state
// every workspace owner is in when they upgrade from the release that published
// the record, and the state every later change to the pool alone leaves them in:
// the record at workspaces/<name> already carries what this installation
// declares, so this run's whole write is the credentials node beside it — which
// is absent, because the release behind wrote the record and nothing else.
//
// The gate has to judge that write, and the document it judges is the node's
// bytes: the record has none to write, and a gate that refused the step for the
// absent document would leave it to the owner on every run (the loop's needs-you
// sentence), so the node would never be published for a record that is already
// right and the workspace's own service would have nothing to resolve a caller
// by. This is that run, end to end, on a managed project in a coding agent's
// session: the node is written, the record is not touched, and the record the
// gate leaves names the credentials node as the document it judged.
func TestUpdateManagedPublishesTheCredentialsNodeForAPublishedRecord(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	// The policy node is a release behind, so that stage's own write is the
	// migration it admits, and the stage after it is the one this test is about.
	db.Set(projectpolicy.PathShared(), managedV3Node("github/owner/repo-a", "github/owner/repo-b", "github/owner/repo-d"))
	appendWorkspaceConfig(t, r, wsOwnerTable+wsOwnerCap)
	// The record this installation declares, already published and nothing else:
	// the table's one member with its repositories sorted as the record builds
	// them, the same ceiling, and no credentials node at all.
	db.Set(projectpolicy.PathWorkspace(initProjectName), map[string]any{
		"version": projectpolicy.WorkspaceVersion,
		"name":    initProjectName,
		"members": []any{wsPublishedMember("member-b", "owner/repo-a", "owner/repo-b")},
		"cap":     map[string]any{"monthly_micros": 25_000_000},
	})
	if v := db.Value(projectpolicy.PathWorkspaceCredentials(initProjectName)); v != nil {
		t.Fatalf("the fixture seeded the credentials node this run is supposed to write: %v", v)
	}

	out, errOut, err := executeStdin(t, "", "update")
	got := out + errOut
	if err != nil {
		t.Fatalf("a managed project's agent session did not publish the credentials node over a record that was already right (%v):\n%s", err, got)
	}
	// The lines the stage reports itself with are the node-only arms of its two
	// sentences: the record's half of the diff says it writes nothing there, and
	// the step's own detail says the credentials node is what this run published.
	// That is the state this test is for, and not a record this run happened to
	// rewrite identically. (The step's detail is asserted up to the words the
	// report elides a long line at.)
	recordLine := "workspaces/" + initProjectName + ": the published record already carries what this installation declares; this run writes nothing to it"
	if !strings.Contains(got, recordLine) {
		t.Errorf("the run did not leave the published record alone (%q):\n%s", recordLine, got)
	}
	nodeLine := "published the workspace credentials node this installation declares"
	if !strings.Contains(got, nodeLine) {
		t.Errorf("the run did not report the node-only write (%q):\n%s", nodeLine, got)
	}
	if !strings.Contains(got, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the admitted workspace step did not say it proceeded:\n%s", got)
	}
	node := wsCredsNode(t, db, initProjectName)
	if len(node.Members) != 1 || node.Members[0].Project != "member-b" {
		t.Errorf("the credentials node this run published resolves %+v, want the table's one member member-b:\n%s", node.Members, got)
	}
	// The audit record is of the document the gate judged, and that document is
	// the credentials node: the rule the stage answered before the write names
	// the node's own version rather than the record's, which this run does not
	// write at all.
	var workspace []managedmode.AuditRecord
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "the published credentials node is one this binary's own may write over") {
				workspace = append(workspace, rec)
			}
		}
	}
	if len(workspace) != 1 {
		t.Fatalf("%d record(s) say the credentials node was judged, want one: %+v", len(workspace), audits(t, r))
	}
	if rec := workspace[0]; rec.Verdict != managedmode.AuditAdmitted {
		t.Errorf("the credentials node's record reads %q, want an admission", rec.Verdict)
	}
}

// TestWorkspaceMemberPublishRefusesInAnAgentSession is the fence itself, one
// step below the run that test above drives: a publish that ADMITS something to
// the group is refused in a coding agent's session whatever the document says
// of it (D1555, the same fence as D1552's), and what refuses it is the widening
// (p.allWidens()) read beside the session's own marker rather than any verdict
// about the node. The refusal is classified GateRefusedUnjudged, because the
// step is one no plan gate judges whatever the document looks like (D1026), and
// what stands beside it is the stage's own command (Left) — the one thing an
// agent's report to its owner can act on.
//
// The control at the end is the same gate, the same session and a write that
// admits nothing: the gate has no sentence for that one and leaves it to its own
// confirmation, which is where the other half of this fence lives
// (TestWorkspaceRemovalAsksNothingOfACodingAgentsSession).
func TestWorkspaceMemberPublishRefusesInAnAgentSession(t *testing.T) {
	run := &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, cmd: NewRootCmd()}
	run.gate = &initGate{managed: true}
	s := &workspaceStage{e: &initEngine{r: run}}
	t.Setenv("CLAUDECODE", "1")

	admitted, err := s.gateStep(context.Background(), &workspacePublication{
		body:   []byte(`{"name":"workspace-alpha","version":1}`),
		widens: []string{"member-d is admitted to the workspace"},
	})
	if !admitted {
		t.Error("a member publish in a coding agent's session was left to its own confirmation, and nothing in that session can answer for the group")
	}
	var ge *initflow.GatedError
	if !errors.As(err, &ge) {
		t.Fatalf("the refusal is %v, want the gate's own sentence", err)
	}
	if ge.Refusal != initflow.GateRefusedUnjudged {
		t.Errorf("the refusal is classified %v, want %v: the step is one no plan gate judges, so what is left for the owner is the step's own command and not an issue about a plan", ge.Refusal, initflow.GateRefusedUnjudged)
	}
	if !strings.Contains(ge.Reason, managedmode.NotConverged) {
		t.Errorf("the refusal does not carry the gate's sentence: %q", ge.Reason)
	}
	if !strings.Contains(ge.Reason, "no plan gate judges") {
		t.Errorf("the refusal does not name what refused the node: %q", ge.Reason)
	}
	if got, want := s.Left().Text, selfCommand()+" update"; got != want {
		t.Errorf("the refusal's own command is %q, want %q: the owner runs this themselves", got, want)
	}

	admitted, err = s.gateStep(context.Background(), &workspacePublication{body: []byte(`{"name":"workspace-alpha","version":1}`)})
	if admitted || err != nil {
		t.Errorf("a publish that admits nothing: admitted=%v, err=%v, want it left to its own confirmation", admitted, err)
	}
}

// TestWorkspacePoolPublishRefusesInAnAgentSession is that fence for the other
// half of the class rule, and the state the record's own list cannot see: the
// published record already carries what this installation declares, so the run's
// whole write is the credentials node (p.widens is empty — no member is admitted)
// and what the node puts in is its pool — a credential offered to a caller of a
// member where nobody could be served one, or offered to more of them. That is
// the workspace's own money spent by a caller, which is why the rule the fence
// reads is the confirmation's own list (p.allWidens()) and not the record's
// widening: a gate that admitted this step would let a coding agent's session put
// a credential in a member's reach behind nothing but a mark.
func TestWorkspacePoolPublishRefusesInAnAgentSession(t *testing.T) {
	run := &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, cmd: NewRootCmd()}
	run.gate = &initGate{managed: true}
	s := &workspaceStage{e: &initEngine{r: run}}
	t.Setenv("CLAUDECODE", "1")

	admitted, err := s.gateStep(context.Background(), &workspacePublication{
		creds: &workspaceCredentialsPublication{
			body: []byte(`{"version":2,"name":"workspace-alpha","members":[],"shared":[]}`),
			pool: []string{"claude-oauth-token is offered to a caller of member-b where nobody could be served it"},
		},
	})
	if !admitted {
		t.Error("a pool publish in a coding agent's session was left to its own confirmation, and nothing in that session can answer for what the workspace's callers are served")
	}
	var ge *initflow.GatedError
	if !errors.As(err, &ge) {
		t.Fatalf("the refusal is %v, want the gate's own sentence", err)
	}
	if ge.Refusal != initflow.GateRefusedUnjudged {
		t.Errorf("the refusal is classified %v, want %v: the step is one no plan gate judges", ge.Refusal, initflow.GateRefusedUnjudged)
	}
	if !strings.Contains(ge.Reason, "no plan gate judges") {
		t.Errorf("the refusal does not name what refused the node: %q", ge.Reason)
	}

	// The control is the same node write with an empty pool: a run that migrates
	// the node or rewrites it with what the pool already carried admits nothing,
	// and it is the ordinary step the gate may stand in for.
	admitted, err = s.gateStep(context.Background(), &workspacePublication{
		creds: &workspaceCredentialsPublication{body: []byte(`{"version":2,"name":"workspace-alpha","members":[],"shared":[]}`)},
	})
	if admitted || err != nil {
		t.Errorf("a pool publish that puts nothing new in: admitted=%v, err=%v, want it left to its own confirmation", admitted, err)
	}
}

// And the one write the gate never admits: a publish that puts a project in the
// group the published node does not carry. The record decides who is in the
// workspace, so the step is one no plan gate judges (D846's widening read as
// D1026's unjudged step, whatever the mark says): the node keeps what it had,
// nothing is written, and nothing is recorded about it. The session reads the
// gate's sentence and not the session's own — the step's own widening is what
// refused it, and not the fact that a coding agent is running it.
func TestUpdateManagedWorkspaceStageRefusesTheTypedWidening(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	db.Set(projectpolicy.PathShared(), managedV3Node("github/owner/repo-a", "github/owner/repo-b", "github/owner/repo-d"))
	// The local table declares a member the published node does not carry.
	appendWorkspaceConfig(t, r, wsOwnerTwoMembers+wsOwnerCap)
	db.Set(projectpolicy.PathWorkspace(initProjectName), map[string]any{
		"version": projectpolicy.WorkspaceVersion,
		"name":    initProjectName,
		"members": []any{wsPublishedMember("member-b", "owner/repo-a", "owner/repo-b")},
		"cap":     map[string]any{"monthly_micros": 25_000_000},
	})

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session admitted a member to the workspace:\n%s", got)
	}
	line := reachedLeftStep(t, got, initflow.Workspace)
	if !strings.Contains(line, managedmode.NotConverged) {
		t.Errorf("the workspace step is the user's in a sentence that is not the gate's: %s", line)
	}
	if !strings.Contains(line, "the step is one no plan gate judges, whatever the document says (D1026)") {
		t.Errorf("the refusal does not name the class rule that refused the node: %s", line)
	}
	if strings.Contains(line, initflow.AgentRefusal("CLAUDECODE")) {
		t.Errorf("the workspace step reads the session's own refusal rather than what about the node the gate would not admit: %s", line)
	}
	// What stands beside that sentence: a Typed step is the owner's own (D1026
	// refuses the plan gate's answer for it, and the record's rule for a
	// widening is the class), so the refusal keeps the stage's own command — the
	// one thing an agent's report to its owner can act on. The Kind is the
	// assertion, not the text: the plan refusal's text carries the gate's
	// sentence too, so a stage that left this field unset would read as the
	// right answer in the line above and hand the owner "a person files an
	// issue" instead.
	if left := leftFor(got, initflow.Workspace, initflow.LeftCommand); !strings.Contains(left, selfCommand()+" update") {
		t.Errorf("the class refusal did not keep the workspace stage's own command (%q): the step is the owner's to run themselves, and a refusal that sends them to an issue about it leaves the loop it opened unclosed:\n%s", left, got)
	}
	if got := wsMembers(t, db, initProjectName); !slices.Equal(got, []string{"member-b"}) {
		t.Errorf("the published members are %v, want [%s]: the refused step wrote the local table", got, "member-b")
	}
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "the published node is one this binary's own may write over") {
				t.Errorf("a step the gate never judged left a record: %+v", rec)
			}
		}
	}
}

// TestUpdateManagedRefusesTheFirstWorkspacePublish: the group's first record is
// the owner's to write, whichever door the session came through. A workspace
// with nothing published has no node for the write to be narrower than, so the
// whole membership is chosen by it — every member it names is admitted where
// none was — and a table edited by hand is exactly the document a mark would
// otherwise publish (workspaceWidening, the policy stage's M3 reading of its own
// first node). The gate refuses it as it refuses the policy stage's: no
// admission, no record, and the node still absent when the run is over.
func TestUpdateManagedRefusesTheFirstWorkspacePublish(t *testing.T) {
	r, db := updateBudgetRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	db.Set(projectpolicy.PathShared(), managedV3Node("github/owner/repo-a", "github/owner/repo-b", "github/owner/repo-d"))
	appendWorkspaceConfig(t, r, wsOwnerTable+wsOwnerCap)

	got, err := updateRun(t, r, "update")
	if err == nil {
		t.Fatalf("a managed project's agent session wrote the workspace's first record:\n%s", got)
	}
	line := reachedLeftStep(t, got, initflow.Workspace)
	if !strings.Contains(line, "the step is one no plan gate judges, whatever the document says (D1026)") {
		t.Errorf("the refusal does not name the class rule that refused the first record: %s", line)
	}
	if v := db.Value(projectpolicy.PathWorkspace(initProjectName)); v != nil {
		t.Errorf("the refused first publish wrote the node: %v", v)
	}
	for _, rec := range audits(t, r) {
		for _, rule := range rec.Rules {
			if strings.Contains(rule, "the published node is one this binary's own may write over") {
				t.Errorf("a step the gate never admitted left a record: %+v", rec)
			}
		}
	}
}

// TestUpdateManagedWorkspaceStageRefusesAnEmptyNode is the same guard the policy
// stage has: a node write with no bytes to write is the stage's contract broken,
// and it is refused before the gate ever judges it rather than handed to a write
// (the policy stage's own test, for the second document this command puts in a
// database).
func TestUpdateManagedWorkspaceStageRefusesAnEmptyNode(t *testing.T) {
	r := updateManagedRig(t)
	run := &initRun{o: &initOptions{door: updateDoor.name}, w: io.Discard, cmd: NewRootCmd()}
	run.gate = &initGate{managed: true}
	s := &workspaceStage{e: &initEngine{r: run}}
	admitted, err := s.gateStep(context.Background(), &workspacePublication{})
	if !admitted {
		t.Errorf("a step with no document was left to its own confirmation: an empty node would be published")
	}
	var ge *initflow.GatedError
	if !errors.As(err, &ge) {
		t.Fatalf("the refusal is %v, want the gate's own sentence", err)
	}
	if ge.Reason != gateUnreadable {
		t.Errorf("the refusal reads %q, want %q", ge.Reason, gateUnreadable)
	}
	if run.gate.g.judged != nil {
		t.Errorf("the gate judged a document that does not exist: %+v", *run.gate.g.judged)
	}
	for _, rec := range audits(t, r) {
		t.Errorf("a step that was never judged left a record: %+v", rec)
	}
}

// TestUpdateFirebaseProjectKeepsItsOwnConfirmationOnAManagedProject: what a
// managed project's member actually meets when their own `fugaro update` plans
// the workspace grant. W7's Terraform half binds the workspace's account to
// firebasedatabase.instances.get in each member's own project, and the plan
// that carries it is the FIREBASE root's — planned only by `fugaro update
// --firebase-project` (the Firebase stage skips without the flag). That flag
// shapes the installation rather than converging it as it is, and a shaped run
// keeps no gate at all (initRun.gateable), so:
//
//   - the managed cover never judges this plan, on a world whose marks say the
//     project is managed: the run writes no audit record, and what refuses the
//     step is not the gate's sentence. TestTheWorkspaceBindingIsNotCovered
//     (internal/infra/tf) holds the cover's answer to a plan it IS handed; this
//     holds that no run hands it this one.
//   - the step is left to the member's OWNER and not applied: the binding is
//     the Firebase stage's own typed confirmation's to apply, once per member,
//     at the owner's own terminal, which a coding agent's session cannot give.
func TestUpdateFirebaseProjectKeepsItsOwnConfirmationOnAManagedProject(t *testing.T) {
	// The world the other managed tests use — the run's marks say managed, so a
	// gate that judged anything would have written a record — with the Firebase
	// project's own clients, because --firebase-project is what plans the root
	// the binding lives in.
	r := newFBRigFor(t, initProject)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	updating(t, r.initRig)
	r.appendConfig(t, wsPin)
	r.setPlan(t, change("module.installation.google_service_account.scheduler", "create"))
	r.setPlanAt(t, "firebase", change("module.firebase.google_project_iam_member.workspace_read[0]", "create"))

	got, err := updateRun(t, r.initRig, "update", "--firebase-project", initProject)
	if err == nil {
		t.Fatalf("a coding agent's session ran the Firebase step that binds the workspace's account:\n%s", got)
	}
	// The flag is the whole of the cause, and it is asserted rather than told:
	// the same options without it are gateable, in this very world.
	shaped := &initRun{o: &initOptions{door: updateDoor.name, firebase: initProject}}
	if shaped.gateable() {
		t.Errorf("a run whose own flag shapes the installation is gateable: the plan it writes would be judged by a gate that must never judge what an argument just wrote")
	}
	if plain := (&initRun{o: &initOptions{door: updateDoor.name}}); !plain.gateable() {
		t.Errorf("a plain update is not gateable, so this test's world is not the managed one its other assertions rest on")
	}
	// No step of the run was judged, so the cover's refusal is not what stopped
	// it.
	if recs := audits(t, r.initRig); len(recs) != 0 {
		t.Errorf("the run wrote %d audit record(s), want none: the run that plans this binding has no gate, so the managed cover never saw the plan and did not refuse it", len(recs))
	}
	// The coding agent's own refusal, the command the owner is left with, and no
	// apply of that root: the step is the member's owner's to take. The step's
	// line in the run's list is truncated (the whole sentence is in the log the
	// line prints the path of), so what is matched is the opening clause that
	// line always carries — initflow.AgentRefusal's first words.
	if !strings.Contains(got, "a coding agent's session is present") {
		t.Errorf("the session does not read the refusal a step it cannot confirm is left with:\n%s", got)
	}
	if strings.Contains(got, "no confirmation reaches past a refusal (D1012)") {
		t.Errorf("the run reads the gate's own refusal of a plan, so this plan was judged after all:\n%s", got)
	}
	if !strings.Contains(got, "fugaro update --firebase-project "+initProject) {
		t.Errorf("the owner is not left the command that applies the step:\n%s", got)
	}
	if applies := r.ran(t, "apply"); len(applies) != 0 {
		t.Errorf("%d terraform apply(s) ran, want none: this run applied a step a coding agent's session may not confirm", len(applies))
	}
}
