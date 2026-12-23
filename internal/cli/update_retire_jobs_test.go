package cli

//fugaro:labels update

// The shared project jobs issue #3686 retires, end to end through the one
// command the user runs: `fugaro update` deletes, through the Cloud Run API,
// the job of a (profile, provider, account) the configuration no longer
// declares, takes its instance out of Terraform's state before the plan that
// would otherwise be refused (the module hard-codes the job's
// deletion_protection, so no apply can delete it), and leaves the rest of the
// instance — its service account and its grants — to the apply that follows.
//
// The installation here is one at the release behind: its profile served
// team-a and now serves team-b, so the state still manages the team-a
// instance and the cloud still runs its job.

import (
	"encoding/json"
	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// retireJobsAccountYAML is the installation's own local config for these
// tests: two accounts that cover the one repository, and a profile that lists
// team-b alone. team-a is declared, keeps its own claude_accounts entry and its
// own token — what moved is which account the profile names, which is the whole
// of what retires a job.
const retireJobsAccountYAML = `claude_accounts:
  team-a: { allow_data_to: [acme/app] }
  team-b: { allow_data_to: [acme/app] }
credentials:
  - { name: team-a, type: claude-oauth }
  - { name: team-b, type: claude-oauth }
pools:
  - { name: cascade, members: [team-a, team-b], cascade: true }
routing: { claude: { via: cascade } }
profiles:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos: [github/acme/app]
    claude_accounts: [team-b]
`

// projectJobState is one instance the state holds: the job's Cloud Run name —
// the module's own for_each key — and the labels the module writes on the job
// (deploy/terraform/gcp/modules/project/job.tf:15-20), which is the set the API
// delete is checked against. Profile marks an instance of the job model's own
// module (J2b), which deploys the job alone: no service account and no grant,
// and its own module address. Review marks a review-only twin, the same module
// over the same triple under the other axis (module.project_review), whose job
// name carries the review suffix (J5a retires it with its coding job).
type projectJobState struct {
	Name    string
	Labels  map[string]string
	Profile bool
	Review  bool
}

// projectJobStateLabels is that set for a triple. Every test here writes it the
// way the module does, because a state row without labels is the one shape the
// retirement cannot judge a delete by.
func projectJobStateLabels(profile, provider, account string) map[string]string {
	return map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: profile,
		"fugaro_provider": provider, "fugaro_account": account,
	}
}

// profileJobStateLabels is the same for a profile job: the mark, the profile
// and the catalog entry (deploy/terraform/gcp/modules/profilejob/job.tf), and
// no triple — a profile job has no provider and no account.
func profileJobStateLabels(profile, entry string) map[string]string {
	return map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: profile, gcp.LabelEntry: entry,
	}
}

// projectJobStateDoc is the installation root's state with one module instance
// per entry: the job (with the deletion_protection the module hard-codes, and
// its labels), the service account it runs as, and one grant — or, for a
// profile job, the job alone. Nothing states which pair or triple an instance
// is for — the for_each key IS the job's Cloud Run name, which is what the
// retirement reads it from.
func projectJobStateDoc(t *testing.T, jobs ...projectJobState) string {
	t.Helper()
	var mods []map[string]any
	for _, j := range jobs {
		name := j.Name
		job := map[string]any{"name": name, "location": "us-east5", "deletion_protection": true}
		if len(j.Labels) > 0 {
			job["labels"] = j.Labels
		}
		mod := `module.project["` + name + `"]`
		owned := []struct {
			typ, nm string
			vals    map[string]any
		}{
			{"google_cloud_run_v2_job", "this", job},
			{"google_service_account", "job", map[string]any{"account_id": name}},
			{"google_project_iam_member", "vertex", map[string]any{"role": "roles/aiplatform.user"}},
		}
		if j.Profile {
			mod = `module.profile_job["` + name + `"]`
			owned = owned[:1]
		}
		if j.Review {
			mod = `module.project_review["` + name + `"]`
		}
		var res []map[string]any
		for _, r := range owned {
			res = append(res, map[string]any{
				"address": mod + "." + r.typ + "." + r.nm, "mode": "managed",
				"type": r.typ, "name": r.nm, "values": r.vals,
			})
		}
		mods = append(mods, map[string]any{"address": mod, "resources": res})
	}
	b, err := json.Marshal(map[string]any{
		"format_version": "1.0",
		"values":         map[string]any{"root_module": map[string]any{"child_modules": mods}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// stateRemovals is every address this run handed `terraform state rm`, in
// order and once each: the calls carry terraform's own flags beside the
// addresses, and what these tests are about is the addresses.
func stateRemovals(t *testing.T, r *convergeRig) []string {
	t.Helper()
	var out []string
	for _, c := range r.calls(t) {
		if len(c) < 2 || c[0] != "state" || c[1] != "rm" {
			continue
		}
		for _, a := range c[2:] {
			if strings.HasPrefix(a, "-") || slices.Contains(out, a) {
				continue
			}
			out = append(out, a)
		}
	}
	return out
}

// seedAccountTokens stores a value for each named account's token container, in
// the project's own copy: the update's secrets stage asks for one value per name
// a job mounts, and a rig that left them out would stop on `fugaro accounts add`
// rather than on the step these tests are about. It says nothing about the jobs
// — a container is what an account needs, the job is what the profile declares.
func seedAccountTokens(t *testing.T, r *convergeRig, names ...string) {
	t.Helper()
	for _, name := range names {
		secret := config.ClaudeAccountSecret(name)
		r.sm.Seed(gcp.ProjectSecretID(initProjectName, secret), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: initProjectName, gcp.LabelSecret: secret,
		}, []byte("token-"+name))
	}
}

// retireJobsRig is the installation of that shape: the state holds the instance
// of the job team-a's triple names and the one team-b's does, and the cloud runs
// both jobs, each wearing the labels modules/project/job.tf writes.
func retireJobsRig(t *testing.T) (r *convergeRig, gone, kept string) {
	t.Helper()
	r = newConvergeRigYAML(t, v7Node(), retireCopiesYAML)
	r.appendConfig(t, retireJobsAccountYAML)
	registerInstallation(t, r.initRig)
	seedAccountTokens(t, r, "team-a", "team-b")

	gone = testutil.ProjectJobNamed("standard", "github", "team-a")
	kept = testutil.ProjectJobNamed("standard", "github", "team-b")
	// One answer for every state read: the retirement removes the addresses
	// once, and a fixture whose second answer had them gone would say nothing
	// about the removal either way.
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: gone, Labels: projectJobStateLabels("standard", "github", "team-a")},
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")})}
	for name, account := range map[string]string{gone: "team-a", kept: "team-b"} {
		r.run.AddProjectJob(name, "standard", "github", account, "2", "8Gi")
		r.run.SetJob(name, projectJobStateLabels("standard", "github", account), "image")
	}
	r.save(t)
	return r, gone, kept
}

// TestUpdateRetiresOldJobs is J5a's own acceptance: on an installation whose
// switch is on, one `fugaro update` retires the old job families whole — the
// per-account coding job and its review twin — whether or not the
// configuration still names their triples, because nothing launches on them any
// more. The switch is the published mapping this run reads back (J4), and the
// fixture is an installation at the release that switched: its profile still
// declares team-a's and team-b's triples, and the cloud still runs both jobs.
//
// Before this task those jobs are kept ("they are kept": nothing retires a job
// the document still declares), which is the red step.
func TestUpdateRetiresOldJobs(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	deletes := r.run.JobDeletes()
	for _, name := range []string{j.gone, j.kept, j.goneReview, j.keptReview} {
		if !slices.Contains(deletes, name) {
			t.Errorf("deleted jobs = %v; want %s: the switch moved launches off it", deletes, name)
		}
		if r.run.HasJob(name) {
			t.Errorf("the %s job is gone from the cloud; want it retired", name)
		}
	}
	// The four instances' protected rows leave Terraform's state, so the plan
	// neither produces nor deletes them; the accounts and the grants are not
	// protected and stay for the ordinary apply, exactly as the rule this file
	// has always applied.
	removed := stateRemovals(t, r)
	jobAddresses := []string{
		`module.project["` + j.gone + `"].google_cloud_run_v2_job.this`,
		`module.project["` + j.kept + `"].google_cloud_run_v2_job.this`,
		`module.project_review["` + j.goneReview + `"].google_cloud_run_v2_job.this`,
		`module.project_review["` + j.keptReview + `"].google_cloud_run_v2_job.this`,
	}
	for _, addr := range jobAddresses {
		if !slices.Contains(removed, addr) {
			t.Errorf("terraform state rm was handed %v; want %s", removed, addr)
		}
	}
	for _, addr := range []string{
		`module.project["` + j.gone + `"].google_service_account.job`,
		`module.project["` + j.kept + `"].google_service_account.job`,
		`module.project_review["` + j.goneReview + `"].google_service_account.job`,
		`module.project_review["` + j.keptReview + `"].google_service_account.job`,
	} {
		if slices.Contains(removed, addr) {
			t.Errorf("terraform state rm was handed %v; want %s left: an ordinary apply deletes it", removed, addr)
		}
	}
	if !strings.Contains(out, "retired project jobs: 4 deleted, 0 left for a later update") {
		t.Errorf("the run did not report the retirement:\n%s", out)
	}
	// The document this run planned names none of the old keys — the review
	// twins' key included, or the plan would create the twins it has just taken
	// down — and a leftover key would have it create what was just removed.
	for _, key := range []string{infra.ProjectJobsKey, infra.ProjectReviewJobsKey} {
		if _, ok := r.tfvars(t)[key]; ok {
			t.Errorf("the document this run planned still declares %s: %v", key, r.tfvars(t)[key])
		}
	}
	if _, ok := r.tfvars(t)[infra.ProfileJobsKey]; !ok {
		t.Errorf("the document this run planned lost its profile jobs: %v", r.tfvars(t))
	}
}

// TestRetireSkipsJobInFlight: deleting a job cancels the executions on it, so
// the switch's retirement asks JobInFlight first and skips a job a run is on,
// naming the count it left in the same line as the one it deleted. The run is
// whole rather than half-taken: its state rows stay and its job goes back into
// the document, so the next update retires it once the execution has finished.
func TestRetireSkipsJobInFlight(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	r.run.Start(j.gone)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	deletes := r.run.JobDeletes()
	if slices.Contains(deletes, j.gone) {
		t.Errorf("deleted jobs = %v; want %s kept: a run in flight is on it", deletes, j.gone)
	}
	for _, name := range []string{j.kept, j.goneReview, j.keptReview} {
		if !slices.Contains(deletes, name) {
			t.Errorf("deleted jobs = %v; want %s deleted: nothing is running on it", deletes, name)
		}
	}
	if !r.run.HasJob(j.gone) {
		t.Errorf("the %s job is gone; want a job a run is on left exactly as it is", j.gone)
	}
	if !strings.Contains(out, "a run in flight is on it, so it is not destroyed; a later update retires it") {
		t.Errorf("the run did not say why the job stayed:\n%s", out)
	}
	if !strings.Contains(out, "retired project jobs: 3 deleted, 1 left for a later update") {
		t.Errorf("the run did not name the count it left:\n%s", out)
	}
	// Every row of the instance a run is on leaves Terraform's state (nothing
	// declares it any more), and nothing of it is destroyed: the plan produces no
	// address of it, and its service account and grants stay in the cloud.
	removed := stateRemovals(t, r)
	for _, typ := range []string{"google_cloud_run_v2_job.this", "google_service_account.job", "google_project_iam_member.vertex"} {
		if addr := `module.project["` + j.gone + `"].` + typ; !slices.Contains(removed, addr) {
			t.Errorf("terraform state rm was handed %v; want %s: nothing may destroy what a run is on", removed, addr)
		}
	}
	for _, key := range []string{infra.ProjectJobsKey, infra.ProjectReviewJobsKey} {
		if _, ok := r.tfvars(t)[key]; ok {
			t.Errorf("the document this run planned declares %s: %v; nothing carries a job back any more", key, r.tfvars(t)[key])
		}
	}
	for _, d := range r.run.JobDeletes() {
		if d == j.gone {
			t.Errorf("job %s was deleted under a run", d)
		}
	}
}

// TestRetireFindsTheJobARunWasOnOnTheNextUpdate: the busy instance left the
// state whole, so the next update finds its job by its labels alone and deletes
// it once the execution has finished; the update after that is quiet.
func TestRetireFindsTheJobARunWasOnOnTheNextUpdate(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	exec := r.run.Start(j.gone)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	if !r.run.HasJob(j.gone) {
		t.Fatalf("job %s is gone after the first update", j.gone)
	}

	// The second update reads a state with no row of the job, and the run has ended.
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t)}
	r.run.SetState(exec, backend.StateSucceeded)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the second update stopped: %v\n%s\n%s", err, out, errOut)
	}

	if r.run.HasJob(j.gone) {
		t.Errorf("job %s survives the second update:\n%s", j.gone, out)
	}
	if !strings.Contains(out, "retired project jobs: 1 deleted, 0 left for a later update") {
		t.Errorf("the second update did not report the retirement:\n%s", out)
	}
}

// TestKeptJobKeepsItsRowsWhenALaterListingFails: the update after the one that
// kept a job reads a state with no row of it, so only the listing can say a run
// is on it. When that listing fails the update cannot tell, and it drops no
// credentials row (the run in flight is still admitted) and writes no
// fingerprint (the next update reaches the sweep).
func TestKeptJobKeepsItsRowsWhenALaterListingFails(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	r.run.Start(j.kept)
	seedJobTableRecord(t, r, j)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	before, _, hadBefore := storedRootFingerprint(t, r.initRig)

	r.script["show -json@installation"] = map[string]any{"stdout": emptyInstallationStateDoc}
	r.run.FailListWith = 403
	r.save(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the second update stopped: %v\n%s\n%s", err, out, errOut)
	}

	if review := credentialsTable(t, r, "review_job_accounts"); !credentialRow(review, "team-b") {
		t.Errorf("the review table dropped team-b while a run is on %s: %v", j.keptReview, review)
	}
	if after, _, ok := storedRootFingerprint(t, r.initRig); ok && (!hadBefore || after.Hash != before.Hash) {
		t.Error("the update that could not list the jobs stored a fingerprint; want none")
	}
}

// TestKeptProjectJobStateRemovalFailureStopsTheUpdate: a kept instance whose
// rows cannot leave the state would be destroyed by the plan, so the update
// errors before any apply.
func TestKeptProjectJobStateRemovalFailureStopsTheUpdate(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	r.run.Start(j.gone)
	r.script["state rm@installation"] = map[string]any{"exit": 1, "stderr": "Error: boom\n"}
	r.save(t)
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)

	out, errOut, err := executeStdin(t, "aurora\n", "update")

	if err == nil || !strings.Contains(out+errOut+err.Error(), "could not leave Terraform's state") {
		t.Fatalf("the update ended with %v; want the state removal's refusal\n%s\n%s", err, out, errOut)
	}
	seenRm := false
	for _, c := range r.calls(t) {
		if len(c) >= 2 && c[0] == "state" && c[1] == "rm" {
			seenRm = true
		}
		if seenRm && len(c) > 0 && c[0] == "apply" {
			t.Errorf("terraform %v ran after the failed state removal", c)
		}
	}
	if !seenRm {
		t.Error("no state removal was attempted; this fixture is not the kept instance")
	}
}

// TestManagedAgentSessionLeavesProjectJobsRunning: a coding agent's session on
// a managed project removes the instances nothing declares from Terraform's
// state, as the owner's terminal does, and deletes nothing: the job a run is on
// keeps running and the update names what it left.
func TestManagedAgentSessionLeavesProjectJobsRunning(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	r.run.Start(j.gone)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)

	out, err := updateRun(t, r.initRig, "update")

	// The session's update may end with steps left for the owner (a flag that
	// shapes the installation); what matters is that it did not stop on the jobs.
	if err != nil && strings.Contains(err.Error(), "could not leave") {
		t.Fatalf("the session's update stopped on the jobs: %v\n%s", err, out)
	}
	removed := stateRemovals(t, r)
	for _, name := range []string{j.gone, j.kept} {
		if addr := `module.project["` + name + `"].google_service_account.job`; !slices.Contains(removed, addr) {
			t.Errorf("terraform state rm was handed %v; want %s", removed, addr)
		}
	}
	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; a session deletes nothing", d)
	}
	if !r.run.HasJob(j.gone) {
		t.Errorf("the job %s a run is on is gone", j.gone)
	}
	if !strings.Contains(out, "retired project jobs: ") || !strings.Contains(out, "left running, unmanaged") {
		t.Errorf("the update did not name the jobs it left:\n%s", out)
	}
}

// orphanAccountRig is an installation whose old project jobs are all orphans (the
// state holds no row of them), with the account the first one runs as.
func orphanAccountRig(t *testing.T, email, display string) (switchedJobs, *convergeRig) {
	t.Helper()
	j := switchedJobsRig(t)
	r := j.rig
	r.script["show -json@installation"] = map[string]any{"stdout": emptyInstallationStateDoc}
	r.run.SetJobAccount(j.gone, email)
	r.iam.AddServiceAccount(initProject, email, display)
	r.save(t)
	return j, r
}

const orphanProjectAccount = "fugaro-p-standard-github-team-a-aaaa@proj-1234.iam.gserviceaccount.com"

// TestSweepDeletesTheAccountOfAnOrphanedProjectJob: once the sweep has deleted
// an orphaned project job, the account that ran as it goes too, and no other.
func TestSweepDeletesTheAccountOfAnOrphanedProjectJob(t *testing.T) {
	j, r := orphanAccountRig(t, orphanProjectAccount, "Fugaro project job standard github team-a")
	other := "fugaro-p-other-bbbb@proj-1234.iam.gserviceaccount.com"
	r.iam.AddServiceAccount(initProject, other, "Fugaro project job other")

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if r.run.HasJob(j.gone) {
		t.Fatalf("job %s survives; this fixture wants it swept", j.gone)
	}
	if r.iam.HasServiceAccount(initProject, orphanProjectAccount) {
		t.Errorf("the account %s of the swept job survives", orphanProjectAccount)
	}
	if !r.iam.HasServiceAccount(initProject, other) {
		t.Errorf("an account no swept job ran as was deleted: %v", r.iam.DeletedAccounts())
	}
}

// TestSweepNeverDeletesAnAccountThatIsNotAProjectJobs: the job is swept, but an
// account without every mark of a project job's own is left alone — a profile
// job's shared account, another domain, a fugaro-p- name with another display.
func TestSweepNeverDeletesAnAccountThatIsNotAProjectJobs(t *testing.T) {
	for name, c := range map[string]struct{ email, display string }{
		"the profile jobs' shared account": {"fugaro-profile-job@proj-1234.iam.gserviceaccount.com", "Fugaro profile job"},
		"a name with another display":      {orphanProjectAccount, "Fugaro job of a repository"},
		"another project's domain":         {"fugaro-p-standard-github-team-a-aaaa@other.iam.gserviceaccount.com", "Fugaro project job x"},
		"a name outside the pattern":       {"deployer@proj-1234.iam.gserviceaccount.com", "Fugaro project job x"},
	} {
		t.Run(name, func(t *testing.T) {
			j, r := orphanAccountRig(t, c.email, c.display)

			convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

			if r.run.HasJob(j.gone) {
				t.Fatalf("job %s survives; this fixture wants it swept", j.gone)
			}
			if d := r.iam.DeletedAccounts(); len(d) != 0 {
				t.Errorf("deleted accounts = %v; want none for %s", d, name)
			}
		})
	}
}

// TestSweepKeepsTheAccountOfABusyJob: a job a run is on keeps its account.
func TestSweepKeepsTheAccountOfABusyJob(t *testing.T) {
	j, r := orphanAccountRig(t, orphanProjectAccount, "Fugaro project job standard github team-a")
	r.run.Start(j.gone)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if !r.run.HasJob(j.gone) || !r.iam.HasServiceAccount(initProject, orphanProjectAccount) {
		t.Errorf("job kept = %v, account kept = %v; want both", r.run.HasJob(j.gone), r.iam.HasServiceAccount(initProject, orphanProjectAccount))
	}
}

// TestSweepKeepsAnAccountAnotherJobRunsAs: the swept job's account is shared
// with a job a run keeps alive, so it stays.
func TestSweepKeepsAnAccountAnotherJobRunsAs(t *testing.T) {
	j, r := orphanAccountRig(t, orphanProjectAccount, "Fugaro project job standard github team-a")
	r.run.SetJobAccount(j.kept, orphanProjectAccount)
	r.run.Start(j.kept)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if r.run.HasJob(j.gone) {
		t.Fatalf("job %s survives; this fixture wants it swept", j.gone)
	}
	if d := r.iam.DeletedAccounts(); len(d) != 0 {
		t.Errorf("deleted accounts = %v; job %s still runs as it", d, j.kept)
	}
}

// TestSweepKeepsTheAccountWhenTheJobDeleteFails: the account goes only after its
// job is gone.
func TestSweepKeepsTheAccountWhenTheJobDeleteFails(t *testing.T) {
	j, r := orphanAccountRig(t, orphanProjectAccount, "Fugaro project job standard github team-a")
	r.run.SetJobFaults(gcpfake.JobFaults{DeletePolls: 0, DeleteOpError: "denied"})

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if !r.run.HasJob(j.gone) {
		t.Fatalf("job %s was deleted; this fixture wants the delete to fail", j.gone)
	}
	if d := r.iam.DeletedAccounts(); len(d) != 0 {
		t.Errorf("deleted accounts = %v; the job is still there", d)
	}
}

// TestSweepKeepsTheAccountOfAJobItCouldNotList: a listing that fails deletes
// nothing.
func TestSweepKeepsTheAccountOfAJobItCouldNotList(t *testing.T) {
	_, r := orphanAccountRig(t, orphanProjectAccount, "Fugaro project job standard github team-a")
	r.run.FailListWith = 403

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.iam.DeletedAccounts(); len(d) != 0 {
		t.Errorf("deleted accounts = %v; a listing that failed deletes nothing", d)
	}
}

// TestDoctorNamesAnOrphanedProjectAccount: an account with a project job's marks
// that no job runs as is one short line; one a job still runs as is none, and a
// profile job's shared account is never named.
func TestDoctorNamesAnOrphanedProjectAccount(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	r.iam.AddServiceAccount(initProject, orphanProjectAccount, "Fugaro project job standard github team-a")
	r.iam.AddServiceAccount(initProject, "fugaro-profile-job@proj-1234.iam.gserviceaccount.com", "Fugaro profile job")
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}

	checks := doctorOrphanProjectAccounts(t.Context(), lc)

	if len(checks) != 1 || !strings.HasPrefix(checks[0].Problem, orphanProjectAccount) || len(checks[0].Problem) > 140 {
		t.Fatalf("checks = %+v; want one short line naming %s alone", checks, orphanProjectAccount)
	}
	r.run.SetJobAccount(j.gone, orphanProjectAccount)
	if checks := doctorOrphanProjectAccounts(t.Context(), lc); len(checks) != 0 {
		t.Errorf("checks = %+v; a job still runs as the account", checks)
	}
}

// TestConvergesFromReleaseN: the whole-upgrade rule (CLAUDE.md), asked of the
// installation the switch has reached. One `fugaro update` at this release ends
// with doctor clean — no second command, no leftover step — and retires the old
// jobs in the same run, which is what D3602's "one release after the switch"
// means when the release that follows is this binary.
func TestConvergesFromReleaseN(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	for _, name := range []string{j.gone, j.kept, j.goneReview, j.keptReview} {
		if r.run.HasJob(name) {
			t.Errorf("an old job survives the converge: %s is still there", name)
		}
	}
	if !strings.Contains(out, "retired project jobs: 4 deleted, 0 left for a later update") {
		t.Errorf("the converge did not retire the old jobs:\n%s", out)
	}
	if !strings.Contains(out, convergeRelease) {
		t.Errorf("the run did not name the release it converged to:\n%s", out)
	}
}

// TestUpdateRetiresOldJobsWhenAWorkflowIsUnmapped: the mapping names acme/app's
// app workflow and leaves its api one alone, which used to hold the retirement
// back (D3604: the launcher still sent api to the per-account job). J5d-a
// removed that path — nothing launches on a per-account job any more, and a
// launch of the unmapped workflow is refused naming the migration — so the old
// jobs are retired whatever the mapping names, exactly as with a whole one.
func TestUpdateRetiresOldJobsWhenAWorkflowIsUnmapped(t *testing.T) {
	j := switchedJobsWithMapping(t, "workflow_images: {github/acme/app/app: base}\n")
	r := j.rig

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	for _, name := range []string{j.gone, j.kept, j.goneReview, j.keptReview} {
		if r.run.HasJob(name) {
			t.Errorf("the %s job survives: nothing launches on a per-account job any more, whatever the mapping names", name)
		}
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 4 {
		t.Errorf("deleted jobs = %v; want all four: an unmapped workflow no longer holds the retirement back", deletes)
	}
	if !strings.Contains(out, "retired project jobs: 4 deleted, 0 left for a later update") {
		t.Errorf("the run did not retire the old jobs:\n%s", out)
	}
	for _, key := range []string{infra.ProjectJobsKey, infra.ProjectReviewJobsKey} {
		if _, ok := r.tfvars(t)[key]; ok {
			t.Errorf("the document this run planned still declares %s: %v", key, r.tfvars(t)[key])
		}
	}
}

// switchedJobsRig is retireJobsRig with the job model's switch on: the
// installation carries the workflow-to-entry mapping the switch published (J4)
// and every piece D3604 sequences before it, so this run keeps the mapping and
// the old jobs are the ones with no caller left. Its profile declares both
// triples — release N's own shape — which is exactly what makes the retirement
// the switch's and not the config's.
// switchedJobs is what switchedJobsRig builds: the rig, the two per-account
// coding jobs a profile still declares, and their review-only twins — the two
// axes of the installation root J5a retires whole (module.project and
// module.project_review). A review twin's job name carries the review suffix
// over the same triple, and its labels are its coding job's: modules/project
// labels a job with the variant's own account, which the suffix does not change
// (infra.reviewVariant).
type switchedJobs struct {
	rig                    *convergeRig
	gone, kept             string
	goneReview, keptReview string
}

func switchedJobsRig(t *testing.T) switchedJobs {
	t.Helper()
	return switchedJobsWithMapping(t, "workflow_images: {github/acme/app/app: base, github/acme/app/api: base, bitbucket/acme/sandbox/web: base}\n")
}

// switchedJobsWithMapping is switchedJobsRig with the mapping the install
// carries spelled by the caller: the whole mapping for the tests that want the
// switch on, and one short of a workflow for the test that wants it held back.
func switchedJobsWithMapping(t *testing.T, mapping string) switchedJobs {
	t.Helper()
	r := newConvergeRigYAML(t, jobModelRoutedNodeRelease2(), retireCopiesYAML)
	r.appendConfig(t, strings.Replace(retireJobsAccountYAML, "claude_accounts: [team-b]", "claude_accounts: [team-a, team-b]", 1))
	// The mapping the switch publishes, and the App key list it needs: both are
	// records of a release that ran, not something this run derives.
	r.appendConfig(t, mapping)
	prev := config.ServiceHeldSecretNames
	config.ServiceHeldSecretNames = []string{config.GitHubAppKeySecret}
	t.Cleanup(func() { config.ServiceHeldSecretNames = prev })
	// The tfvars below carry no service block, so the run composes it from the
	// config at this release rather than plan the recorded service away.
	recordServicesAtThisRelease(t, r.imagesRig)
	registerInstallation(t, r.initRig)
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	key, err := gcp.CatalogLegacyRecordKey(slug, "base")
	if err != nil {
		t.Fatal(err)
	}
	records[key] = `{"entry":"base"}`
	seedAccountTokens(t, r, "team-a", "team-b")

	gone := testutil.ProjectJobNamed("standard", "github", "team-a")
	kept := testutil.ProjectJobNamed("standard", "github", "team-b")
	// The review twins of both, named the way the deployer derives them
	// (infra.ProjectReviewJobs over the same axis): the job name carries the
	// suffix, and the labels are their coding job's.
	goneReview := reviewVariantJob("standard", "github", "team-a")
	keptReview := reviewVariantJob("standard", "github", "team-b")
	// The record this machine holds of the installation, which is what the
	// carry of an instance a run is on writes back into the document the plan
	// is made from: release N's own tfvars named both jobs, and the
	// launcher-does-not-mint piece of the switch is the same record.
	writePrevVars(t, r, map[string]any{
		"people_minter": false,
		infra.ProjectJobsKey: map[string]any{
			gone: map[string]any{"profile": "standard", "provider": "github", "account": "team-a", "job": gone},
			kept: map[string]any{"profile": "standard", "provider": "github", "account": "team-b", "job": kept},
		},
	})
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: gone, Labels: projectJobStateLabels("standard", "github", "team-a")},
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: goneReview, Labels: projectJobStateLabels("standard", "github", "team-a"), Review: true},
		projectJobState{Name: keptReview, Labels: projectJobStateLabels("standard", "github", "team-b"), Review: true})}
	for name, account := range map[string]string{
		gone: "team-a", kept: "team-b", goneReview: "team-a", keptReview: "team-b",
	} {
		r.run.AddProjectJob(name, "standard", "github", account, "2", "8Gi")
		r.run.SetJob(name, projectJobStateLabels("standard", "github", account), "image")
	}
	r.save(t)
	return switchedJobs{rig: r, gone: gone, kept: kept, goneReview: goneReview, keptReview: keptReview}
}

// TestUpdateKeepsAProjectJobWhoseLabelsMovedOffTheStates: the delete is judged
// by the labels the STATE row carries and never by the ones the listing found
// the job by — those are the pairs the listing filtered on, so a delete judged
// by them is judged by nothing. A job whose labels have moved off the recorded
// set is not the job this run is finishing, and the API delete, which nothing
// takes back, does not run: the instance stays whole, and the next update asks
// again with the same refusal until someone looks at it.
func TestUpdateKeepsAProjectJobWhoseLabelsMovedOffTheStates(t *testing.T) {
	r, gone, _ := retireJobsRig(t)
	// The job is still the installation's own — the mark and the profile are
	// what the listing reads, and a job without them is not this installation's
	// at all — and the account it says it runs for is not the one the state
	// recorded for it.
	moved := projectJobStateLabels("standard", "github", "team-a")
	moved["fugaro_account"] = "hand-edited"
	r.run.SetJob(gone, moved, "image")

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); slices.Contains(d, gone) {
		t.Errorf("deleted jobs = %v; want not %s: the live job does not carry the labels its state row records", d, gone)
	}
	if !r.run.HasJob(gone) {
		t.Errorf("the %s job is gone: a job whose labels the state does not record is not this run's to delete", gone)
	}
	if !strings.Contains(out, "it does not carry") {
		t.Errorf("the run did not say the live job's labels are not the recorded ones:\n%s", out)
	}
	// The other job of the old axes has nothing on it, so it is retired.
	if !strings.Contains(out, "retired project jobs: 1 deleted, 1 left for a later update") {
		t.Errorf("the run did not report the job it left:\n%s", out)
	}
	// The instance stays whole in the cloud, and every row of it leaves the
	// state, so no plan can destroy what a delete was refused for.
	if addr := `module.project["` + gone + `"].google_service_account.job`; !slices.Contains(stateRemovals(t, r), addr) {
		t.Errorf("terraform state rm was handed %v; want %s: nothing may destroy what stayed", stateRemovals(t, r), addr)
	}
}

// TestUpdateKeepsEveryProjectJobWhenTheirListingFails: "could not look" and
// "nothing is there" must never be the same answer for a call that deletes a
// job. A listing this run could not make deletes nothing and leaves the whole
// instance — its job, account and grants stay in the cloud — one update older than the run that
// may be on one, and the names stay where they are for the next update to find
// again.
func TestUpdateKeepsEveryProjectJobWhenTheirListingFails(t *testing.T) {
	r, gone, kept := retireJobsRig(t)
	r.run.FailListWith = 403

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want nothing from a run that could not read the installation's jobs", d)
	}
	for _, name := range []string{gone, kept} {
		if !r.run.HasJob(name) {
			t.Errorf("the %s job is gone; want it left alone", name)
		}
	}
	if !strings.Contains(out, "the installation's shared Cloud Run jobs could not be listed") {
		t.Errorf("the run did not say the jobs could not be read:\n%s", out)
	}
	if !strings.Contains(out, "gcloud run jobs list") {
		t.Errorf("the run did not name the call that answers the read by hand:\n%s", out)
	}
	// The instances are kept running: every row of them leaves the state, or
	// the plan built while the jobs are out of sight would destroy what they
	// sit in, and the run says it kept them.
	for _, name := range []string{gone, kept} {
		if addr := `module.project["` + name + `"].google_service_account.job`; !slices.Contains(stateRemovals(t, r), addr) {
			t.Errorf("terraform state rm was handed %v; want %s", stateRemovals(t, r), addr)
		}
	}
	if !strings.Contains(out, "retired project jobs: 0 deleted, 2 left for a later update") {
		t.Errorf("the run did not report the jobs it left:\n%s", out)
	}
}

// TestUpdateLeavesAProjectJobItsConfigStillDeclares: the old project axes are
// retired whole (J5d-a), so a job whose triple the profile still names is
// retired too: nothing launches on it, whatever the configuration declares.
func TestUpdateLeavesAProjectJobItsConfigStillDeclares(t *testing.T) {
	r := newConvergeRigYAML(t, v7Node(), retireCopiesYAML)
	// The profile still serves team-a: the whole axis is declared, so no job of
	// it is an orphan.
	r.appendConfig(t, strings.Replace(retireJobsAccountYAML, "claude_accounts: [team-b]", "claude_accounts: [team-a, team-b]", 1))
	registerInstallation(t, r.initRig)
	seedAccountTokens(t, r, "team-a", "team-b")

	live := testutil.ProjectJobNamed("standard", "github", "team-a")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: live, Labels: projectJobStateLabels("standard", "github", "team-a")})}
	r.run.AddProjectJob(live, "standard", "github", "team-a", "2", "8Gi")
	r.run.SetJob(live, projectJobStateLabels("standard", "github", "team-a"), "image")
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); !slices.Contains(d, live) {
		t.Errorf("deleted jobs = %v; want %s: the old axes are retired even where the profile names the triple", d, live)
	}
	if removed := stateRemovals(t, r); len(removed) == 0 {
		t.Errorf("terraform state rm was handed nothing; want the row of %s", live)
	}
	if !strings.Contains(out, "retired project jobs: 1 deleted, 0 left for a later update") {
		t.Errorf("the run did not report the retirement:\n%s", out)
	}
}

// TestUpdateDropsStaleReviewRowsFromThePreviousRelease is requirement 6: an
// installation at the previous release whose credentials service still carries
// a review row for a job the installation no longer holds loses it at its next
// update, even though there is nothing left to retire. The row outlives its job
// because with the switch off the table was only ever unioned (D3472); the drop
// belongs to the retirement step, which runs the filter over the document it
// has just composed whether or not it retired anything.
func TestUpdateDropsStaleReviewRowsFromThePreviousRelease(t *testing.T) {
	r := staleRowsRig(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	// The stale row of team-a names no job the installation holds; team-b's job
	// is retired with the old axes, and both rows go.
	if d := r.run.JobDeletes(); slices.Contains(d, testutil.ProjectJobNamed("standard", "github", "team-a")) {
		t.Errorf("deleted jobs = %v; want nothing of team-a, whose job the installation never held", d)
	}
	review := credentialsTable(t, r, "review_job_accounts")
	if credentialRow(review, "team-a") {
		t.Errorf("the review job table still carries the stale row of team-a, whose job the installation no longer holds: %v", review)
	}
	if credentialRow(review, "team-b") {
		t.Errorf("the review job table still carries the stale row of team-b, whose job the old axes retired: %v", review)
	}
	if !strings.Contains(out, "of retired jobs: standard") {
		t.Errorf("the run did not say which stale row it forgot:\n%s", out)
	}
}

// staleRowsRig is the installation a release before this one left behind for
// TestUpdateDropsStaleReviewRowsFromThePreviousRelease: the state and the cloud
// hold team-b's job, which the update retires with the old axes, while the
// credentials service's table still carries a row for each account.
func staleRowsRig(t *testing.T) *convergeRig {
	t.Helper()
	r := newConvergeRigYAML(t, v7Node(), retireCopiesYAML)
	r.appendConfig(t, retireJobsAccountYAML)
	registerInstallation(t, r.initRig)
	seedAccountTokens(t, r, "team-a", "team-b")
	kept := testutil.ProjectJobNamed("standard", "github", "team-b")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")})}
	r.run.AddProjectJob(kept, "standard", "github", "team-b", "2", "8Gi")
	r.run.SetJob(kept, projectJobStateLabels("standard", "github", "team-b"), "image")
	r.save(t)
	seedSwitchOffReviewRows(t, r, "team-a", "team-b")
	return r
}

// TestUpdateDoesNotRetireAProjectJobInASession is the half of the rule D2097
// puts on every cloud write: a coding agent's session deletes no job. Its state
// removal (which destroys nothing, owner's ruling 2026-12-15) reaches the rows
// of the old project instances and no other address. The delete is the one call
// in this file nothing can take back, which is why it is asserted on its own.
func TestUpdateDoesNotRetireAProjectJobInASession(t *testing.T) {
	r, gone, _ := retireJobsRig(t)
	t.Setenv(agentMarkers[0], "1")

	execute(t, "update")
	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none from a session: %s is still there", d, gone)
	}
	if !r.run.HasJob(gone) {
		t.Errorf("the %s job is gone under a session", gone)
	}
	for _, a := range stateRemovals(t, r) {
		if !strings.HasPrefix(a, "module.project[") && !strings.HasPrefix(a, "module.project_review[") {
			t.Errorf("a session removed %s from the state; want the old project instances alone", a)
		}
	}
}

// TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring: the other family the
// same step retires (J2b). A profile job is one instance of modules/profilejob
// per (profile, catalog entry), its module hard-codes the same
// deletion_protection a project job's does, and the pair a configuration stops
// declaring — here a profile gone from the local config — is the same plan: the
// instance's addresses out of Terraform's state, the job through the Cloud Run
// API, in one update, with no refusal and no half-applied destroy.
//
// The old-axis project jobs are retired beside it (J5d-a); the profile family's
// own report is what is read.
func TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring(t *testing.T) {
	r, _, kept := retireJobsRig(t)
	registerInstallation(t, r.initRig)
	gone := gcp.ProfileJobName("legacy", "base")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: gone, Profile: true, Labels: profileJobStateLabels("legacy", "base")})}
	r.run.AddJob(gone, "2", "8Gi")
	r.run.SetJob(gone, profileJobStateLabels("legacy", "base"), "image")
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if deletes := r.run.JobDeletes(); !slices.Contains(deletes, gone) {
		t.Errorf("deleted jobs = %v; want %s, the job of the pair the config no longer declares", deletes, gone)
	}
	// A profile job owns nothing beside the job: the one profile address that
	// leaves the state is the job's own (the old-axis project job leaves too).
	wantGone := `module.profile_job["` + gone + `"].google_cloud_run_v2_job.this`
	if removed := stateRemovals(t, r); !slices.Contains(removed, wantGone) {
		t.Errorf("terraform state rm was handed %v; want %s among them", removed, wantGone)
	}
	if !strings.Contains(out, "removed 1 retired profile job from Terraform's state; nothing was destroyed") {
		t.Errorf("the run did not report the state removal:\n%s", out)
	}
	if !strings.Contains(out, "retired profile jobs: 1 deleted, 0 left for a later update") {
		t.Errorf("the run did not report the retirement:\n%s", out)
	}
}

// TestUpdateKeepsAProfileJobARunIsInFlightOn: the rule both families rest on,
// asked of the job model's own (J2b): deleting a job cancels the executions on
// it, so a profile job with a run on it is left exactly as it is — its state
// row stays and its job goes back into the document this run plans, whole, out
// of the machine's own record — and the next update retires it once the
// execution has finished.
func TestUpdateKeepsAProfileJobARunIsInFlightOn(t *testing.T) {
	r, _, kept := retireJobsRig(t)
	registerInstallation(t, r.initRig)
	gone := gcp.ProfileJobName("legacy", "base")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: gone, Profile: true, Labels: profileJobStateLabels("legacy", "base")})}
	r.run.AddJob(gone, "2", "8Gi")
	r.run.SetJob(gone, profileJobStateLabels("legacy", "base"), "image")
	// The release behind left the record this machine carries: the job in the
	// document of the installation's own tfvars, which is what the carry puts
	// back (infra.Workdir.PrevVars).
	writePrevVars(t, r, map[string]any{infra.ProfileJobsKey: map[string]any{
		gone: map[string]any{"profile": "legacy", "entry": "base", "job": gone},
	}})
	r.save(t)
	r.run.Start(gone)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); slices.Contains(d, gone) {
		t.Errorf("deleted jobs = %v; want not %s: a run in flight is on it", d, gone)
	}
	if !r.run.HasJob(gone) {
		t.Errorf("the %s job is gone; want a job a run is on left exactly as it is", gone)
	}
	if !strings.Contains(out, "a run in flight is on it, so it is not destroyed; a later update retires it") {
		t.Errorf("the run did not say why the job stayed:\n%s", out)
	}
	if !strings.Contains(out, "retired profile jobs: 0 deleted, 1 left for a later update") {
		t.Errorf("the run did not report the job it left:\n%s", out)
	}
	for _, addr := range stateRemovals(t, r) {
		if strings.Contains(addr, gone) {
			t.Errorf("terraform state rm was handed %v; want nothing of %s: the row of an instance a run is on stays", addr, gone)
		}
	}
}

// TestUpdateRetiresAnOrphanedProfileJob: a profile job the state holds no row
// of — an earlier update removed the instance's address and its own delete did
// not land, or a hand-delete left the job behind — is found by the labels the
// module writes and deleted, once nothing is executing on it. The listing is
// the whole of what this run has to go on (deleteRetiredJobs's orphan branch):
// the document declares no pair of it and the state no row, so the job's own
// marks are what the API delete is judged by.
func TestUpdateRetiresAnOrphanedProfileJob(t *testing.T) {
	r, _, _ := retireJobsRig(t)
	registerInstallation(t, r.initRig)
	orphan := gcp.ProfileJobName("standard", "tools")
	// The state is the rig's own — no row names the orphan — so the listing is
	// the only thing that can find it.
	r.run.AddJob(orphan, "2", "8Gi")
	r.run.SetJob(orphan, profileJobStateLabels("standard", "tools"), "image")
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); !slices.Contains(d, orphan) {
		t.Errorf("deleted jobs = %v; want the orphaned profile job %s: nothing is executing on it", d, orphan)
	}
	if r.run.HasJob(orphan) {
		t.Errorf("the orphaned %s job is still there; want it retired", orphan)
	}
	if !strings.Contains(out, "retired profile jobs: 1 deleted, 0 left for a later update") {
		t.Errorf("the run did not report the orphan's retirement:\n%s", out)
	}
	// Nothing of it is in the state, so nothing of it is there to remove.
	for _, addr := range stateRemovals(t, r) {
		if strings.Contains(addr, orphan) {
			t.Errorf("terraform state rm was handed %v; want nothing of %s: the state holds no row of it", addr, orphan)
		}
	}
}

// TestUpdateKeepsAProfileJobWhoseEntryThePolicyStoppedNaming: the other half of
// the carry, asked of the pair rather than the profile. The entry is the second
// half of a profile job's name (F13), and the entry set is the effective
// policy's — this machine's catalog and maps when it states them, the published
// node's otherwise — so an entry the resolved policy no longer names drops the
// job exactly as a dropped profile does. A run in flight is on it, so this
// update leaves it whole and says so; the update after the run has ended is the
// one that retires it, which is what "waits for the next update" means.
func TestUpdateKeepsAProfileJobWhoseEntryThePolicyStoppedNaming(t *testing.T) {
	r, _, kept := retireJobsRig(t)
	registerInstallation(t, r.initRig)
	gone := gcp.ProfileJobName("standard", "tools")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: gone, Profile: true, Labels: profileJobStateLabels("standard", "tools")})}
	r.run.AddJob(gone, "2", "8Gi")
	r.run.SetJob(gone, profileJobStateLabels("standard", "tools"), "image")
	// The release behind left the record this machine carries: the job in the
	// document of the installation's own tfvars, which is what the carry puts
	// back (infra.Workdir.PrevVars).
	writePrevVars(t, r, map[string]any{infra.ProfileJobsKey: map[string]any{
		gone: map[string]any{"profile": "standard", "entry": "tools", "job": gone},
	}})
	r.save(t)
	exec := r.run.Start(gone)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); slices.Contains(d, gone) {
		t.Errorf("deleted jobs = %v; want not %s: a run in flight is on it", d, gone)
	}
	if !r.run.HasJob(gone) {
		t.Errorf("the %s job is gone; want a job a run is on left exactly as it is", gone)
	}
	if !strings.Contains(out, "retired profile jobs: 0 deleted, 1 left for a later update") {
		t.Errorf("the run did not report the job it left:\n%s", out)
	}
	for _, addr := range stateRemovals(t, r) {
		if strings.Contains(addr, gone) {
			t.Errorf("terraform state rm was handed %v; want nothing of %s: the row of an instance a run is on stays", addr, gone)
		}
	}

	// The run has ended and its row has left the state: the update finds the job
	// by its labels alone and retires it, in one update.
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t)}
	r.run.SetState(exec, backend.StateSucceeded)
	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the update after the run ended stopped: %v\n%s\n%s", err, out, errOut)
	}
	if r.run.HasJob(gone) {
		t.Errorf("job %s survives the update after its run ended:\n%s", gone, out)
	}
	if !strings.Contains(out, "retired profile jobs: 1 deleted, 0 left for a later update") {
		t.Errorf("the update after the run ended did not report the retirement:\n%s", out)
	}
}

// TestAdmissionDropsOnlyForGoneJobs is J5b's acceptance: the update that
// retires the per-account jobs and their review twins leaves the credentials
// service's two legacy tables naming no account of a job that is gone, and
// keeps the account of a job it could not retire — a run in flight is on it, so
// the job is still there and so is its admission.
//
// The third table follows the same rule (J5c): a per-repository job this step
// retires takes its row with it, and a row of a job whose root the update HELD
// stays, because the job is still deployed and the run executing on it must
// still be admitted (ForgetRetiredRepoJobAccounts; the drop itself is pinned
// by TestRetireForgetsTheRetiredReposCredentialsRows and repo_test's
// TestNoPerRepoJobPlannedDropsTheRetiredCredentialsRows). This fixture is the
// held half: the published policy serves no repository at all, so both of its
// roots are held whole and the table keeps every row it carries.
//
// The tables are the whole of an account's admission: the deployment renders
// them into the service's own environment (FUGARO_REVIEW_JOB_ACCOUNTS, deploy/terraform/gcp/modules/installation/
// credentials.tf), and credsvc's ticket route admits a caller of either class
// by its row and by nothing else (ticketAccountAdmitted). A row that survives
// is an account the service still admits.
//
// The harder half is the installation that has nothing left to retire — the
// state an update reaches once release N+1 has taken its old jobs away — and
// it is the harder half because the document prepare writes is rebuilt from
// the config, which still derives the old jobs' accounts, and their
// declarations leave that document only later, in the retirement step. So the
// refresh that runs before the strip keeps every row, and only the retirement
// step's own refresh — the one that has to run even when it retires nothing —
// can forget them.
func TestAdmissionDropsOnlyForGoneJobs(t *testing.T) {
	j := switchedJobsRig(t)
	r := j.rig
	// One job of each axis is left for a later update, which is the case the
	// admission has to follow the JOB rather than the switch: a job that is
	// still there keeps its row, and a job that is gone loses it.
	r.run.Start(j.kept)
	r.run.Start(j.keptReview)
	seedJobTableRecord(t, r, j)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	for _, name := range []string{j.gone, j.goneReview} {
		if r.run.HasJob(name) {
			t.Fatalf("%s is still there; this fixture wants it retired", name)
		}
	}
	if !strings.Contains(out, "retired project jobs: 2 deleted, 2 left for a later update") {
		t.Errorf("the run did not retire the two quiet jobs and leave the two a run is on:\n%s", out)
	}
	review := credentialsTable(t, r, "review_job_accounts")
	if !credentialRow(review, "team-b") {
		t.Errorf("the review job table dropped team-b, the account of %s, a job a run is on: %v", j.keptReview, review)
	}
	if credentialRow(review, "team-a") {
		t.Errorf("the review job table still admits team-a, whose job %s this update retired: %v", j.goneReview, review)
	}
	// The per-repository table is this step's other half (J5c), and here it is
	// the held half: no profile serves either repository, so neither root is
	// retired, every job they deploy is still there, and the table changes
	// none of its rows.
	assertHeldRepoJobRows(t, r)

	// The other update is the one with nothing left to retire: the installation
	// whose old jobs are all gone — release N+1's own update took them, and the
	// state holds no instance of either axis — while the document prepare writes
	// still names team-b's shared and review jobs, because the config still
	// derives them. The retirement retires nothing, and the tables must still
	// name no account of a job the installation does not hold. It is the empty
	// retirement set, and not the carry, that has to reach the refresh: prepare's
	// own ran over the document before the old declarations were stripped out of
	// it.
	k := switchedJobsRig(t)
	kr := k.rig
	kr.script["show -json@installation"] = map[string]any{"stdout": emptyInstallationStateDoc}
	kr.save(t)
	seedJobTableRecord(t, kr, k)

	convergeOn(t, kr, []string{"policy-rules-skew", "repo-plugin-pin"})

	for _, key := range []string{"review_job_accounts"} {
		if rows := credentialsTable(t, kr, key); len(rows) != 0 {
			t.Errorf("the %s table still admits %v, though the installation holds no old job whose account it could be: %v", key, accountsOf(rows), rows)
		}
	}
	// The same rule one table over: this run holds both repository roots too,
	// so the per-repository table keeps every row it carries — the repository
	// rows and the row of the legacy job the held root still deploys.
	assertHeldRepoJobRows(t, kr)
}

// assertHeldRepoJobRows is the per-repository table of a switched installation
// whose repository roots this update HELD (J5c): one row per repository the
// config names a workflow for, plus the row of the legacy job that repository
// still deploys and the service still admits — sorted, and nothing dropped. The
// drop belongs to the root's retirement and runs only there, so a root the
// update holds keeps every row of its jobs, which is what keeps a run in flight
// on one of them admitted (ForgetRetiredRepoJobAccounts).
func assertHeldRepoJobRows(t *testing.T, r *convergeRig) {
	t.Helper()
	rows := credentialsTable(t, r, "job_accounts")
	want := []map[string]any{
		{"provider": "bitbucket", "repo": "acme/sandbox", "workflow": ""},
		{"provider": "github", "repo": "acme/app", "workflow": ""},
		{"provider": "github", "repo": "acme/app", "workflow": "app"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("the per-repository job table is %v, want %v: a root this update held keeps every row of its jobs, and a retired one drops them where it is retired", rows, want)
	}
}

// emptyInstallationStateDoc is the installation root's state with no instance
// of a job module: the state an installation reaches once its old jobs are
// retired, and the one an update that has nothing left to retire reads. It
// holds one resource beside them, because a state that manages nothing at all
// is an installation `fugaro update --forget` left behind and stops the run
// before the step under test (tf.State.Managed).
const emptyInstallationStateDoc = `{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"module.installation.google_service_account.credentials[0]","mode":"managed","type":"google_service_account","name":"credentials","values":{"account_id":"fugaro-credentials"}}],"child_modules":[]}}}`

// accountsOf is the account axis of a table's rows, for an error that names
// what is still admitted rather than printing whole rows.
func accountsOf(rows []map[string]any) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if a, ok := row["account"].(string); ok {
			out = append(out, a)
		}
	}
	return out
}

// seedJobTableRecord plants the credentials service's block, with both
// accounts in both legacy tables, and the review twins' own declarations, in
// the installation's record: the state a release before this one leaves behind,
// and the half of the fixture that says whether the tables forget a retired
// job's account. The record's own keys are what the refresh holds every row to
// (a job a run in flight kept is carried back into them), so a job the record
// does not name is a job this installation does not hold.
func seedJobTableRecord(t *testing.T, r *convergeRig, j switchedJobs) {
	t.Helper()
	path := filepath.Join(r.initRig.root(), infra.VarsFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the installation's record: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the installation's record is not readable: %v", err)
	}
	row := func(account string) map[string]any {
		return map[string]any{"profile": "standard", "provider": "github", "account": account}
	}
	twin := func(name, account string) map[string]any {
		return map[string]any{"profile": "standard", "provider": "github", "account": account, "job": name}
	}
	doc[infra.ProjectReviewJobsKey] = map[string]any{
		j.goneReview: twin(j.goneReview, "team-a"),
		j.keptReview: twin(j.keptReview, "team-b"),
	}
	doc["credentials_service"] = map[string]any{
		"url": credentialsServiceURL,
		// This release's image: a block with none is one the run composes anew
		// from the config, and the tables below would not be the ones it reads.
		"image":               r.credentialsRef(),
		"review_job_accounts": []any{row("team-a"), row("team-b")},
		"job_accounts":        []any{map[string]any{"provider": "github", "repo": "acme/app", "workflow": "app"}},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	// And the intake beside it with its audience, as a converged installation
	// holds it (seedConvergedInstallation).
	if b, err = infra.SetIntake(b, infra.Intake(r.credentialsRef())); err != nil {
		t.Fatal(err)
	}
	if b, err = infra.SetIntakeURL(b, intakeServiceURL); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tfvarsRig is a rig whose installation root's tfvars a test reads back: the
// converge rig the retirement's tests build on and the accounts rig the
// non-retiring door's guard is made of.
type tfvarsRig interface {
	tfvars(*testing.T) map[string]any
}

// credentialsTable is one of the credentials service's three job tables as the
// run left it: the rows the deployment renders into the service's environment.
func credentialsTable(t *testing.T, r tfvarsRig, key string) []map[string]any {
	t.Helper()
	doc := r.tfvars(t)
	svc, _ := doc["credentials_service"].(map[string]any)
	if svc == nil {
		t.Fatalf("the document this run planned carries no credentials service: %v", doc)
	}
	raw, err := json.Marshal(svc[key])
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("the credentials service's %s is not a list of rows: %v", key, err)
	}
	return rows
}

// credentialRow is whether a table holds the account's row, which is the
// question an admission asks: the account axis of both legacy tables is the
// member the service looks a caller up by.
func credentialRow(rows []map[string]any, account string) bool {
	for _, row := range rows {
		if row["account"] == account {
			return true
		}
	}
	return false
}

// writePrevVars plants the installation root's terraform.tfvars.json as the
// workdir held it before this run (infra.Workdir.PrevVars): the record a carry
// answers out of, for a test that has to stand in for the release behind rather
// than run it.
func writePrevVars(t *testing.T, r *convergeRig, doc map[string]any) {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.initRig.root(), infra.VarsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// seedSwitchOffReviewRows plants the credentials service's block — and the
// config that records the service — on a rig whose job model switch is OFF: one
// review row per named account, the state a release before this one leaves
// behind. The block is written on THIS release's credentials image so the run
// carries it as it is found rather than redeploying it from the config: a block
// with no image is rebuilt, and the table would then be the config's own and
// the row assertions vacuous. The switch-off retirement drops a retired job's
// row from the same table the switched fixture's seedJobTableRecord does.
func seedSwitchOffReviewRows(t *testing.T, r *convergeRig, accounts ...string) {
	t.Helper()
	rewriteRigConfig(t, r.imagesRig, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
	})
	registerInstallation(t, r.initRig)
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	// Both service blocks are seeded, not the credentials service alone: the
	// audience fill returns early only when the document's two URLs are the ones
	// its outputs report, and an installation whose credentials_service is
	// seeded while its intake is not is a half-carried state the fill plans for
	// and then refuses as a plan that carries nothing (seedConvergedInstallation).
	seedConvergedInstallation(t, r, r.credentialsRefAt(convergeRelease))
	credentialsOutputs(t, r.imagesRig)
	path := filepath.Join(r.initRig.root(), infra.VarsFile)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	rows := make([]any, 0, len(accounts))
	for _, a := range accounts {
		rows = append(rows, map[string]any{
			"profile": "standard", "provider": "github", "account": a,
		})
	}
	doc["credentials_service"].(map[string]any)["review_job_accounts"] = rows
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// unbuiltProfileJobRig is the installation the failed 0.43/0.44 converge left:
// the state holds the profile job of an entry whose image no build produced, the
// cloud holds no Ready job and the runs bucket holds no record.
func unbuiltProfileJobRig(t *testing.T) (r *convergeRig, job string) {
	t.Helper()
	r, _, kept := retireJobsRig(t)
	r.appendConfig(t, "image_catalog:\n  entries:\n    - name: tools\n      default: true\n      source: { kind: inline, inline: \"FROM example.invalid/base\\n\" }\n")
	registerInstallation(t, r.initRig)
	job = gcp.ProfileJobName("standard", "tools")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: job, Profile: true, Labels: profileJobStateLabels("standard", "tools")})}
	r.save(t)
	return r, job
}

// TestUpdateConvergesAfterTheFailedProfileJobCreate: `fugaro update` alone, at
// the owner's terminal, takes the row the failed create left out of the state
// and plans no job over the missing image, and says which build comes next.
func TestUpdateConvergesAfterTheFailedProfileJobCreate(t *testing.T) {
	r, job := unbuiltProfileJobRig(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if jobs, _ := r.tfvars(t)[infra.ProfileJobsKey].(map[string]any); jobs[job] != nil {
		t.Errorf("the tfvars plan %s over an image no build produced", job)
	}
	if removed := stateRemovals(t, r); !slices.Contains(removed, `module.profile_job["`+job+`"].google_cloud_run_v2_job.this`) {
		t.Errorf("terraform state rm was handed %v; want the failed create's row", removed)
	}
	// The mapping's own line names the build first (one line per entry per run).
	if !strings.Contains(out, "image build tools") || strings.Contains(out, "jobs of catalog entry tools not deployed") {
		t.Errorf("want the build named once, by the first line to reach the entry:\n%s", out)
	}
}

// TestRefinedJobsSkipInAnAgentSession: a managed agent session takes the row of
// a job the converge dropped out of the state and deletes nothing.
func TestRefinedJobsSkipInAnAgentSession(t *testing.T) {
	r, job := unbuiltProfileJobRig(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)

	out, err := updateRun(t, r.initRig, "update")

	if err != nil && strings.Contains(err.Error(), "could not leave") {
		t.Fatalf("the session's update stopped on the job: %v\n%s", err, out)
	}
	if removed := stateRemovals(t, r); !slices.Contains(removed, `module.profile_job["`+job+`"].google_cloud_run_v2_job.this`) {
		t.Errorf("terraform state rm was handed %v; want the dropped job's row", removed)
	}
	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; a session deletes nothing", d)
	}
	if !strings.Contains(out, "retired profile jobs: 1 left out of the plan") {
		t.Errorf("the update did not name the job it left:\n%s", out)
	}
}

// TestAgentSessionStillRefusesAReadyProfileJobTheConfigDropped: a Ready profile
// job the config stopped declaring is not the session's to take out of the
// state, as before.
func TestAgentSessionStillRefusesAReadyProfileJobTheConfigDropped(t *testing.T) {
	r, _, kept := retireJobsRig(t)
	gone := gcp.ProfileJobName("legacy", "base")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")},
		projectJobState{Name: gone, Profile: true, Labels: profileJobStateLabels("legacy", "base")})}
	r.run.SetJobJSON(gone, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+gone+`","labels":{"`+gcp.LabelManaged+`":"`+gcp.ManagedValue+`","`+gcp.LabelProfile+`":"legacy","`+gcp.LabelEntry+`":"base"},"terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"}}`)
	r.save(t)
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)

	updateRun(t, r.initRig, "update")

	for _, a := range stateRemovals(t, r) {
		if strings.Contains(a, gone) {
			t.Errorf("a session removed %s from the state", a)
		}
	}
}

// leftoverRig is the installation after `fugaro image build`: the profile's job
// of the prebuilt default entry is declared, the state holds no row of it, and
// the cloud holds the object a failed create left, in the condition given.
func leftoverRig(t *testing.T, condition string, withRow bool) (r *convergeRig, job string) {
	t.Helper()
	r, _, kept := retireJobsRig(t)
	job = gcp.ProfileJobName("standard", "base")
	rows := []projectJobState{{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")}}
	if withRow {
		rows = append(rows, projectJobState{Name: job, Profile: true, Labels: profileJobStateLabels("standard", "base")})
	}
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t, rows...)}
	body := `{"name":"projects/proj-1234/locations/us-east5/jobs/` + job + `","labels":{"` + gcp.LabelManaged + `":"` + gcp.ManagedValue + `","` + gcp.LabelProfile + `":"standard","` + gcp.LabelEntry + `":"base"}`
	if condition != "" {
		body += `,"terminalCondition":{"type":"Ready","state":"` + condition + `"}`
	}
	r.run.SetJobJSON(job, body+`}`)
	r.save(t)
	return r, job
}

func leftoverUpdate(t *testing.T, r *convergeRig, session bool) string {
	t.Helper()
	if !session {
		return convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	}
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")
	isolateGateCredentials(t)
	out, _ := updateRun(t, r.initRig, "update")
	return out
}

func TestUpdateDeletesAFailedCreateLeftover(t *testing.T) {
	for _, session := range []bool{false, true} {
		name := "owner terminal"
		if session {
			name = "agent session"
		}
		t.Run(name, func(t *testing.T) {
			r, job := leftoverRig(t, "CONDITION_FAILED", false)
			out := leftoverUpdate(t, r, session)
			if !slices.Contains(r.run.JobDeletes(), job) {
				t.Errorf("deleted jobs = %v; want the leftover %s", r.run.JobDeletes(), job)
			}
			if !strings.Contains(out, "removed 1 leftover job of a failed create") {
				t.Errorf("the update did not say it:\n%s", out)
			}
		})
	}
}

func TestUpdateLeavesAReadyLeftoverAlone(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_SUCCEEDED", false)
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || strings.Contains(out, "leftover") {
		t.Errorf("a Ready job was touched: %v\n%s", r.run.JobDeletes(), out)
	}
}

func TestUpdateLeavesALeftoverWithAnExecutionAlone(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	r.run.Start(job)
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || !r.run.HasJob(job) || strings.Contains(out, "removed 1 leftover") {
		t.Errorf("a job with an execution was deleted: %v\n%s", r.run.JobDeletes(), out)
	}
}

func TestUpdateLeavesAJobWithAStateRowAlone(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", true)
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || strings.Contains(out, "removed 1 leftover") {
		t.Errorf("a job the state manages was deleted: %v\n%s", r.run.JobDeletes(), out)
	}
}

func TestUpdateLeavesAJobThatIsNotAProfileJobAlone(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	r.run.SetJobJSON(job, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+job+`","labels":{"`+gcp.LabelProfile+`":"standard","`+gcp.LabelEntry+`":"base"},"terminalCondition":{"type":"Ready","state":"CONDITION_FAILED"}}`)
	leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) {
		t.Errorf("a job without the managed mark was deleted")
	}
}

func TestUpdateWarnsWhenTheLeftoverCannotBeRead(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	r.run.FailListWith = 403
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || !strings.Contains(out, "leftover jobs of a failed create not checked") {
		t.Errorf("want a warning and no delete: %v\n%s", r.run.JobDeletes(), out)
	}
}

// A job the document does not declare is the retirement's, never the leftover
// step's: an agent session deletes nothing of it.
func TestUpdateSessionLeavesAnUndeclaredNotReadyJobAlone(t *testing.T) {
	r, _ := leftoverRig(t, "CONDITION_FAILED", false)
	other := gcp.ProfileJobName("standard", "other")
	r.run.SetJobJSON(other, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+other+`","labels":{"`+gcp.LabelManaged+`":"`+gcp.ManagedValue+`","`+gcp.LabelProfile+`":"standard","`+gcp.LabelEntry+`":"other"},"terminalCondition":{"type":"Ready","state":"CONDITION_FAILED"}}`)
	r.save(t)
	leftoverUpdate(t, r, true)
	if slices.Contains(r.run.JobDeletes(), other) {
		t.Errorf("a session deleted %s, which the document does not declare", other)
	}
}

func TestUpdateLeavesAJobThatIsNotFailedAlone(t *testing.T) {
	for _, cond := range []string{"", "CONDITION_RECONCILING", "CONDITION_PENDING", "CONDITION_UNKNOWN"} {
		t.Run(cond, func(t *testing.T) {
			r, job := leftoverRig(t, cond, false)
			out := leftoverUpdate(t, r, true)
			if slices.Contains(r.run.JobDeletes(), job) || strings.Contains(out, "removed 1 leftover") {
				t.Errorf("a job still being created was deleted: %v\n%s", r.run.JobDeletes(), out)
			}
		})
	}
}

func TestUpdateDeletesNothingOnAnEmptyState(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	r.script["show -json@installation"] = map[string]any{"stdout": `{"format_version":"1.0","values":{"root_module":{}}}`}
	r.save(t)
	leftoverUpdate(t, r, true)
	if slices.Contains(r.run.JobDeletes(), job) {
		t.Error("a job was judged leftover from a state with no rows")
	}
}

func TestUpdateLeavesAFailedJobWithAFinishedExecutionAlone(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	r.run.SetState(r.run.Start(job), backend.StateSucceeded)
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || strings.Contains(out, "removed 1 leftover") {
		t.Errorf("a job that has run was deleted: %v\n%s", r.run.JobDeletes(), out)
	}
}

func TestUpdateKeepsTheLeftoverWhenItsExecutionsCannotBeRead(t *testing.T) {
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	r.run.FailExecutionsListWith = 500
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || !strings.Contains(out, "executions not read") {
		t.Errorf("want the job kept and one warning: %v\n%s", r.run.JobDeletes(), out)
	}
}

func TestUpdateLeftoverReadIsBounded(t *testing.T) {
	prev := profileJobReadTimeout
	profileJobReadTimeout = time.Nanosecond
	t.Cleanup(func() { profileJobReadTimeout = prev })
	r, job := leftoverRig(t, "CONDITION_FAILED", false)
	out := leftoverUpdate(t, r, false)
	if slices.Contains(r.run.JobDeletes(), job) || !strings.Contains(out, "not checked") {
		t.Errorf("an expired bound must delete nothing: %v\n%s", r.run.JobDeletes(), out)
	}
}

func TestLeftoversAreLookedForOncePerRun(t *testing.T) {
	r := &initRun{leftoversDone: true}
	svc, err := run.NewService(t.Context(), option.WithEndpoint("http://127.0.0.1:1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	// A nil terraform would panic on the first read the guard must prevent.
	r.deleteFailedCreateLeftovers(t.Context(), &infra.Clients{Run: svc}, nil, infra.InstallationSpec{ProfileJobs: map[string]infra.ProfileJob{"j": {}}})
}

func leftoverFake(t *testing.T, condition string) (*gcpfake.Run, *infra.Clients, string, map[string]string) {
	t.Helper()
	fake := gcpfake.NewRun(t)
	svc, err := run.NewService(t.Context(), option.WithEndpoint(fake.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	job := gcp.ProfileJobName("standard", "base")
	fake.SetJobJSON(job, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+job+`","labels":{"`+gcp.LabelManaged+`":"`+gcp.ManagedValue+`","`+gcp.LabelProfile+`":"standard","`+gcp.LabelEntry+`":"base"},"terminalCondition":{"type":"Ready","state":"`+condition+`"}}`)
	want := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: "standard", gcp.LabelEntry: "base"}
	return fake, &infra.Clients{Run: svc}, job, want
}

// The delete is conditional on the job as the delete's own read sees it: one
// that became Ready after the listing judged it Failed is left alone.
func TestLeftoverDeleteLeavesAJobThatBecameReady(t *testing.T) {
	fake, c, job, want := leftoverFake(t, "CONDITION_SUCCEEDED")
	if err := deleteOrphanedJobIf(t.Context(), c, "proj-1234", "us-east5", job, want, failedCreate); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(fake.JobDeletes(), job) || !fake.HasJob(job) {
		t.Errorf("a Ready job was deleted: %v", fake.JobDeletes())
	}
}

func TestLeftoverDeleteDeletesAJobStillFailed(t *testing.T) {
	fake, c, job, want := leftoverFake(t, "CONDITION_FAILED")
	if err := deleteOrphanedJobIf(t.Context(), c, "proj-1234", "us-east5", job, want, failedCreate); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fake.JobDeletes(), job) {
		t.Error("a Failed leftover was kept")
	}
}

// A job gone between the listing and the delete is not counted as removed.
func TestLeftoverDeleteOfAGoneJobIsNotJudged(t *testing.T) {
	fake, c, job, want := leftoverFake(t, "CONDITION_FAILED")
	fake.RemoveJob(job)
	asked := false
	err := deleteOrphanedJobIf(t.Context(), c, "proj-1234", "us-east5", job, want, func(*run.GoogleCloudRunV2Job) bool { asked = true; return true })
	if err != nil || asked || slices.Contains(fake.JobDeletes(), job) {
		t.Errorf("err=%v asked=%v deletes=%v; a gone job is skipped silently", err, asked, fake.JobDeletes())
	}
}

// Only the update deletes leftovers: a nil terraform panics if another door
// gets past the guard.
func TestLeftoversAreLeftToTheUpdateDoor(t *testing.T) {
	r := &initRun{o: &initOptions{door: accountsSwitchDoor}}
	svc, err := run.NewService(t.Context(), option.WithEndpoint("http://127.0.0.1:1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	r.deleteFailedCreateLeftovers(t.Context(), &infra.Clients{Run: svc}, nil, infra.InstallationSpec{ProfileJobs: map[string]infra.ProfileJob{"j": {}}})
}
