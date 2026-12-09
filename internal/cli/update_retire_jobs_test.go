package cli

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
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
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

	gone = gcp.ProjectJobName("standard", "github", "team-a")
	kept = gcp.ProjectJobName("standard", "github", "team-b")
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
	// Nothing of the instance a run is on leaves Terraform's state, and its job
	// goes back into the document, whole: the plan produces no address of it.
	removed := stateRemovals(t, r)
	if slices.Contains(removed, `module.project["`+j.gone+`"].google_cloud_run_v2_job.this`) {
		t.Errorf("terraform state rm was handed %v; want nothing of the instance a run is on", removed)
	}
	if _, ok := r.tfvars(t)[infra.ProjectJobsKey].(map[string]any)[j.gone]; !ok {
		t.Errorf("the document this run planned does not name %s again: %v", j.gone, r.tfvars(t)[infra.ProjectJobsKey])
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

// TestUpdateKeepsOldJobsWhenAWorkflowIsUnmapped is the one workflow short of a
// switch: the mapping names acme/app's app workflow and leaves its api one
// alone, so the launcher still sends api to the repository's per-account job
// (project_job.go) and the plan declines mixing the two job models inside one
// repository (D3604). Nothing is retired, no state row leaves, and the run says
// why — the alternative is deleting a job a launch still needs, which no later
// update could undo.
func TestUpdateKeepsOldJobsWhenAWorkflowIsUnmapped(t *testing.T) {
	j := switchedJobsWithMapping(t, "workflow_images: {github/acme/app/app: base}\n")
	r := j.rig

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	for _, name := range []string{j.gone, j.kept, j.goneReview, j.keptReview} {
		if !r.run.HasJob(name) {
			t.Errorf("the %s job is gone: an unmapped workflow still launches on the per-account jobs", name)
		}
	}
	if deletes := r.run.JobDeletes(); len(deletes) > 0 {
		t.Errorf("deleted jobs = %v; want none: a switch one workflow short is not a switch", deletes)
	}
	if removed := stateRemovals(t, r); len(removed) > 0 {
		t.Errorf("terraform state rm was handed %v; want nothing: no instance is retired", removed)
	}
	if !strings.Contains(out, "the job switch does not name every workflow") {
		t.Errorf("the run did not say why the old jobs stay:\n%s", out)
	}
	for _, key := range []string{infra.ProjectJobsKey, infra.ProjectReviewJobsKey} {
		if _, ok := r.tfvars(t)[key]; !ok {
			t.Errorf("the document this run planned lost %s, which still has launchable instances: %v", key, r.tfvars(t))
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
	rewriteRigConfig(t, r.imagesRig, func(lc *localcfg.Config) {
		lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
		for _, name := range []string{"acme/app", "acme/sandbox"} {
			repo := lc.Repos[name]
			repo.ProviderKeysServed = localcfg.RecordSwitch(true)
			lc.Repos[name] = repo
		}
	})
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

	gone := gcp.ProjectJobName("standard", "github", "team-a")
	kept := gcp.ProjectJobName("standard", "github", "team-b")
	// The review twins of both, named the way the deployer derives them
	// (infra.ProjectReviewJobs over the same axis): the job name carries the
	// suffix, and the labels are their coding job's.
	goneReview := credsvc.ReviewJobName("standard", "github", "team-a")
	keptReview := credsvc.ReviewJobName("standard", "github", "team-b")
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

// TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring is the acceptance end
// to end: one `fugaro update` on an installation whose profile moved from
// team-a to team-b deletes the team-a job through the Cloud Run API, takes its
// three addresses out of Terraform's state (the job alone is protected, so it
// is the job alone that leaves — the account and the grant are the apply's),
// leaves the team-b job and its own state rows exactly as they were, and says
// both halves in one line each.
func TestUpdateRetiresAProjectJobTheConfigStoppedDeclaring(t *testing.T) {
	r, gone, kept := retireJobsRig(t)
	seedSwitchOffSharedRows(t, r, "team-a", "team-b")

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	deletes := r.run.JobDeletes()
	if !slices.Contains(deletes, gone) {
		t.Errorf("deleted jobs = %v; want %s, the job of the triple the profile no longer names", deletes, gone)
	}
	if slices.Contains(deletes, kept) {
		t.Errorf("deleted jobs = %v; want %s kept: the configuration still declares its triple", deletes, kept)
	}
	if !r.run.HasJob(kept) {
		t.Errorf("the %s job is gone: a job the configuration still declares is not this step's to delete", kept)
	}

	// The state removal names the job's address alone: the service account and
	// the grant are not protected, so an ordinary apply deletes them and an
	// address taken out of the state is an address nothing destroys.
	wantGone := `module.project["` + gone + `"].google_cloud_run_v2_job.this`
	if removed := stateRemovals(t, r); !slices.Equal(removed, []string{wantGone}) {
		t.Errorf("terraform state rm was handed %v; want %s alone", removed, wantGone)
	}

	if !strings.Contains(out, "removed 1 retired project job from Terraform's state; nothing was destroyed") {
		t.Errorf("the run did not report the state removal:\n%s", out)
	}
	if !strings.Contains(out, "retired project jobs: 1 deleted, 0 left for a later update") {
		t.Errorf("the run did not report the retirement:\n%s", out)
	}
	// The credentials service forgets the retired job's account with the switch
	// OFF too (R1): the row of the triple the profile no longer names leaves the
	// shared job table, the row of the job the configuration still declares
	// stays, and the run says which row it forgot.
	shared := credentialsTable(t, r, "shared_job_accounts")
	if credentialRow(shared, "team-a") {
		t.Errorf("the shared job table still admits team-a, whose job %s this update retired: %v", gone, shared)
	}
	if !credentialRow(shared, "team-b") {
		t.Errorf("the shared job table dropped team-b, whose job %s the configuration still declares: %v", kept, shared)
	}
	if !strings.Contains(out, "the credentials service forgot 1 row of retired jobs: standard") {
		t.Errorf("the run did not say which row it forgot:\n%s", out)
	}
}

// TestUpdateKeepsAProjectJobARunIsInFlightOn is the rule the whole step rests
// on: deleting a job cancels the executions on it, and the run behind one is a
// person's work going away with no report anywhere. So a job with an execution
// that has not finished is left exactly as it is — its labels, its state rows
// and the job itself — and because its name is out of the document this run
// writes, the next update finds it in the cloud by those labels and retires it
// then.
//
// "Exactly as it is" is the whole instance, and the state rows are the half a
// reader cannot see from the cloud: an apply is free to destroy anything the
// plan produces and the state does not hold, and what the instance owns beside
// the job — the service account, and the runs-bucket and Vertex grants — is
// what the run in flight reaches through. So no row of it leaves the state and
// its job goes back into the document this run plans, whole, out of the record
// this machine holds of the installation (carryKeptProjectJobs); the plan then
// produces no address of it at all.
//
// The installation here is the one the step meets in the field: the release
// behind declared team-a's triple and its record names the job, and what this
// run is handed is a profile that moved to team-b alone.
func TestUpdateKeepsAProjectJobARunIsInFlightOn(t *testing.T) {
	r, gone, kept := retireJobsRig(t)
	seedSwitchOffSharedRows(t, r, "team-a", "team-b")
	declaring(t, r, "team-a", "team-b")
	fakeTerminal(t)
	if out, errOut, err := executeStdin(t, "aurora\n", "update"); err != nil {
		t.Fatalf("the update that deployed both jobs was refused: %v\n%s\n%s", err, out, errOut)
	}
	recorded, _ := r.tfvars(t)[infra.ProjectJobsKey].(map[string]any)[gone].(map[string]any)
	if recorded == nil {
		t.Fatalf("the first update recorded no %s job: %v", gone, r.tfvars(t)[infra.ProjectJobsKey])
	}
	// The run that onboarded the repository left its anchor in the checkout's
	// working tree, and a checkout whose fugaro.yaml is not the default
	// branch's is the one thing the repository stage stops for. Committing the
	// anchor and moving origin/main onto it is what merging that pull request
	// does, and the second run below is a run over such a checkout.
	enrolLanded(t)

	// The profile moves to team-b alone: team-a's triple is no longer declared,
	// so its instance is a retirement — and a run is on that job, which is the
	// one thing that stops it.
	declaring(t, r, "team-b")
	r.run.Start(gone)

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update with a run on %s was refused: %v\n%s", gone, err, s)
	}

	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none: a run in flight is on %s", d, gone)
	}
	for _, name := range []string{gone, kept} {
		if !r.run.HasJob(name) {
			t.Errorf("the %s job is gone; want a job a run is on left exactly as it is", name)
		}
	}
	if !strings.Contains(out, "a run in flight is on it, so it is not destroyed; a later update retires it") {
		t.Errorf("the run did not say why the job stayed:\n%s", out)
	}
	if !strings.Contains(out, "retired project jobs: 0 deleted, 1 left for a later update") {
		t.Errorf("the run did not report the job it left:\n%s", out)
	}
	// Nothing of the instance leaves Terraform's state, the job's own row
	// included: the row is what the plan below stops producing, and an apply
	// whose plan produces the service account and the grants of an instance the
	// job still sits in destroys what the run in flight reads and writes
	// through.
	if removed := stateRemovals(t, r); len(removed) != 0 {
		t.Errorf("terraform state rm was handed %v; want nothing: every row of an instance a run is on stays", removed)
	}
	// And the document this run plans names the job again, whole, as the
	// installation's own record states it: the plan produces no address of the
	// instance at all.
	if doc, _ := r.tfvars(t)[infra.ProjectJobsKey].(map[string]any)[gone].(map[string]any); !reflect.DeepEqual(doc, recorded) {
		t.Errorf("the document this run planned holds %v for %s; want the installation's own record of it, %v\n%s", doc, gone, recorded, s)
	}
	// And a job a run is on keeps its admission too: the carry puts the job back
	// into the document, so the row the credentials service admits it by stays
	// (R3). Its review twin is a job of its own, with no run on it and no longer
	// declared, so that row goes — the one row this update forgets, which is the
	// review table's half of the same rule (CR11).
	shared := credentialsTable(t, r, "shared_job_accounts")
	if !credentialRow(shared, "team-a") {
		t.Errorf("the shared job table dropped team-a, the account of %s, a job a run is on: %v", gone, shared)
	}
	if !credentialRow(shared, "team-b") {
		t.Errorf("the shared job table dropped team-b, whose job %s the configuration still declares: %v", kept, shared)
	}
	review := credentialsTable(t, r, "review_job_accounts")
	if credentialRow(review, "team-a") {
		t.Errorf("the review job table still admits team-a, whose twin of %s no configuration declares any more: %v", gone, review)
	}
	if !credentialRow(review, "team-b") {
		t.Errorf("the review job table dropped team-b, whose twin of %s the configuration still declares: %v", kept, review)
	}
	if !strings.Contains(s, "the credentials service forgot 1 row of retired jobs: standard") {
		t.Errorf("the run did not say which row it forgot:\n%s", s)
	}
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

	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none: the live job does not carry the labels its state row records", d)
	}
	if !r.run.HasJob(gone) {
		t.Errorf("the %s job is gone: a job whose labels the state does not record is not this run's to delete", gone)
	}
	if !strings.Contains(out, "it does not carry") {
		t.Errorf("the run did not say the live job's labels are not the recorded ones:\n%s", out)
	}
	if !strings.Contains(out, "retired project jobs: 0 deleted, 1 left for a later update") {
		t.Errorf("the run did not report the job it left:\n%s", out)
	}
	if removed := stateRemovals(t, r); len(removed) != 0 {
		t.Errorf("terraform state rm was handed %v; want nothing: the instance whose delete was refused stays whole", removed)
	}
}

// declaring writes the profile's claude_accounts to names: the one act of the
// local config that decides which triples the installation declares, and so
// which of its jobs a run retires. The project's config is the file the update
// reads (localcfg.ProjectPath, which the rig registers from its own), so the
// edit is copied there too.
func declaring(t *testing.T, r *convergeRig, names ...string) {
	t.Helper()
	rewriteRigConfig(t, r.imagesRig, func(lc *localcfg.Config) {
		p := lc.Profiles["standard"]
		p.ClaudeAccounts = names
		lc.Profiles["standard"] = p
	})
	registerInstallation(t, r.initRig)
}

// TestUpdateKeepsEveryProjectJobWhenTheirListingFails: "could not look" and
// "nothing is there" must never be the same answer for a call that deletes a
// job. A listing this run could not make deletes nothing and leaves the whole
// instance — its state rows with its job — one update older than the run that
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
	// The instance is one this run keeps, so it is left whole: the removal that
	// makes the plan stop producing it belongs to the run that can see the cloud
	// — a plan built while the job is out of sight is a plan that destroys what
	// the job still sits in — and the run says it kept it.
	if removed := stateRemovals(t, r); len(removed) != 0 {
		t.Errorf("terraform state rm was handed %v; want nothing from a run that could not read the installation's jobs", removed)
	}
	if !strings.Contains(out, "retired project jobs: 0 deleted, 1 left for a later update") {
		t.Errorf("the run did not report the job it left:\n%s", out)
	}
}

// TestUpdateLeavesAProjectJobItsConfigStillDeclares: the other direction, and
// the one a step that read the cloud alone would get wrong. Both instances are
// in the state, both jobs are running, and the document declares team-b's
// triple — so nothing is deleted and nothing leaves the state. Without this a
// retirement that fired on every live job would read as the feature.
func TestUpdateLeavesAProjectJobItsConfigStillDeclares(t *testing.T) {
	r := newConvergeRigYAML(t, v7Node(), retireCopiesYAML)
	// The profile still serves team-a: the whole axis is declared, so no job of
	// it is an orphan.
	r.appendConfig(t, strings.Replace(retireJobsAccountYAML, "claude_accounts: [team-b]", "claude_accounts: [team-a, team-b]", 1))
	registerInstallation(t, r.initRig)
	seedAccountTokens(t, r, "team-a", "team-b")

	live := gcp.ProjectJobName("standard", "github", "team-a")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: live, Labels: projectJobStateLabels("standard", "github", "team-a")})}
	r.run.AddProjectJob(live, "standard", "github", "team-a", "2", "8Gi")
	r.run.SetJob(live, projectJobStateLabels("standard", "github", "team-a"), "image")
	r.save(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none: the profile names that triple", d)
	}
	if !r.run.HasJob(live) {
		t.Errorf("the %s job is gone: the configuration still declares its triple", live)
	}
	for _, c := range r.calls(t) {
		if len(c) > 1 && c[0] == "state" && c[1] == "rm" {
			t.Errorf("terraform was handed %v; want no state removal for a job the config declares", c)
		}
	}
	if strings.Contains(out, "retired project jobs:") {
		t.Errorf("the run reported a retirement with nothing to retire:\n%s", out)
	}
}

// TestUpdateDropsStaleSharedRowsFromThePreviousRelease is requirement 6: an
// installation at the previous release whose credentials service still carries
// a shared row for a job the installation no longer holds loses it at its next
// update, even though there is nothing left to retire. The row outlives its job
// because with the switch off the table was only ever unioned (D3472); the drop
// belongs to the retirement step, which runs the filter over the document it
// has just composed whether or not it retired anything.
func TestUpdateDropsStaleSharedRowsFromThePreviousRelease(t *testing.T) {
	r, kept := staleRowsRig(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	// Nothing is retired: the job of the stale row left the installation on an
	// earlier update, so neither the state nor the cloud holds an instance of
	// it, and the drop must not depend on one being there.
	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none: the installation holds no job of the stale row", d)
	}
	if removed := stateRemovals(t, r); len(removed) != 0 {
		t.Errorf("terraform state rm was handed %v; want nothing", removed)
	}
	shared := credentialsTable(t, r, "shared_job_accounts")
	if credentialRow(shared, "team-a") {
		t.Errorf("the shared job table still carries the stale row of team-a, whose job the installation no longer holds: %v", shared)
	}
	if !credentialRow(shared, "team-b") {
		t.Errorf("the shared job table dropped team-b, whose job %s the installation still declares: %v", kept, shared)
	}
	if !strings.Contains(out, "the credentials service forgot 1 row of retired jobs: standard") {
		t.Errorf("the run did not say which stale row it forgot:\n%s", out)
	}
}

// staleRowsRig is the installation a release before this one left behind for
// TestUpdateDropsStaleSharedRowsFromThePreviousRelease: the state and the cloud
// hold the job the profile still declares and nothing else — an earlier update
// already retired team-a's — while the credentials service's table still
// carries a row for team-a's account, the leftover that outlived its job.
func staleRowsRig(t *testing.T) (r *convergeRig, kept string) {
	t.Helper()
	r = newConvergeRigYAML(t, v7Node(), retireCopiesYAML)
	r.appendConfig(t, retireJobsAccountYAML)
	registerInstallation(t, r.initRig)
	seedAccountTokens(t, r, "team-a", "team-b")
	kept = gcp.ProjectJobName("standard", "github", "team-b")
	r.script["show -json@installation"] = map[string]any{"stdout": projectJobStateDoc(t,
		projectJobState{Name: kept, Labels: projectJobStateLabels("standard", "github", "team-b")})}
	r.run.AddProjectJob(kept, "standard", "github", "team-b", "2", "8Gi")
	r.run.SetJob(kept, projectJobStateLabels("standard", "github", "team-b"), "image")
	r.save(t)
	seedSwitchOffSharedRows(t, r, "team-a", "team-b")
	return r, kept
}

// TestUpdateDoesNotRetireAProjectJobInASession is the half of the rule D2097
// puts on every cloud write: a coding agent's session runs no update at all, so
// the job stays, the state rows stay, and the refusal comes before either is
// read. The delete is the one call in this file nothing can take back, which is
// why it is asserted on its own here.
func TestUpdateDoesNotRetireAProjectJobInASession(t *testing.T) {
	r, gone, _ := retireJobsRig(t)
	t.Setenv(agentMarkers[0], "1")

	out, errOut, err := execute(t, "update")
	if err == nil {
		t.Fatalf("an update ran in a coding agent's session:\n%s\n%s", out, errOut)
	}
	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none from a session: %s is still there", d, gone)
	}
	if !r.run.HasJob(gone) {
		t.Errorf("the %s job is gone under a refused run", gone)
	}
	for _, c := range r.calls(t) {
		if len(c) > 1 && c[0] == "state" && c[1] == "rm" {
			t.Errorf("terraform was handed %v under a refused run", c)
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
// The project jobs are all declared here, so the profile job is the only
// retirement and the run's own report of it is the whole of what it says.
func TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring(t *testing.T) {
	r, _, kept := retireJobsRig(t)
	declaring(t, r, "team-a", "team-b")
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
	if !r.run.HasJob(kept) {
		t.Errorf("the %s job is gone: the configuration still declares its triple", kept)
	}
	// A profile job owns nothing beside the job: the one address that leaves
	// the state is the job's own.
	wantGone := `module.profile_job["` + gone + `"].google_cloud_run_v2_job.this`
	if removed := stateRemovals(t, r); !slices.Equal(removed, []string{wantGone}) {
		t.Errorf("terraform state rm was handed %v; want %s alone", removed, wantGone)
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
	declaring(t, r, "team-a", "team-b")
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

	if d := r.run.JobDeletes(); len(d) != 0 {
		t.Errorf("deleted jobs = %v; want none: a run in flight is on %s", d, gone)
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
	if removed := stateRemovals(t, r); len(removed) != 0 {
		t.Errorf("terraform state rm was handed %v; want nothing: the row of an instance a run is on stays", removed)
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
// them into the service's own environment (FUGARO_SHARED_JOB_ACCOUNTS and
// FUGARO_REVIEW_JOB_ACCOUNTS, deploy/terraform/gcp/modules/installation/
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
	shared := credentialsTable(t, r, "shared_job_accounts")
	if !credentialRow(shared, "team-b") {
		t.Errorf("the shared job table dropped team-b, the account of %s, a job a run is on: %v", j.kept, shared)
	}
	if credentialRow(shared, "team-a") {
		t.Errorf("the shared job table still admits team-a, whose job %s this update retired: %v", j.gone, shared)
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

	for _, key := range []string{"shared_job_accounts", "review_job_accounts"} {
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
	row := func(account string, repos bool) map[string]any {
		m := map[string]any{"profile": "standard", "provider": "github", "account": account}
		if repos {
			m["repos"] = []any{"github/acme/app"}
		}
		return m
	}
	twin := func(name, account string) map[string]any {
		return map[string]any{"profile": "standard", "provider": "github", "account": account, "job": name}
	}
	doc[infra.ProjectReviewJobsKey] = map[string]any{
		j.goneReview: twin(j.goneReview, "team-a"),
		j.keptReview: twin(j.keptReview, "team-b"),
	}
	doc["credentials_service"] = map[string]any{
		"url":                 credentialsServiceURL,
		"shared_job_accounts": []any{row("team-a", true), row("team-b", true)},
		"review_job_accounts": []any{row("team-a", false), row("team-b", false)},
		"job_accounts":        []any{map[string]any{"provider": "github", "repo": "acme/app", "workflow": "app"}},
	}
	b, err := json.Marshal(doc)
	if err != nil {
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

// seedSwitchOffSharedRows plants the credentials service's block — and the
// config that records the service — on a rig whose job model switch is OFF: one
// shared row per named account, the state a release before this one leaves
// behind. The block is written on THIS release's credentials image so the run
// carries it as it is found rather than redeploying it from the config: a block
// with no image is rebuilt, and the table would then be the config's own and
// the row assertions vacuous. The switch-off retirement drops a retired job's
// row from the same table the switched fixture's seedJobTableRecord does.
func seedSwitchOffSharedRows(t *testing.T, r *convergeRig, accounts ...string) {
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
			"repos": []any{"github/acme/app"},
		})
	}
	doc["credentials_service"].(map[string]any)["shared_job_accounts"] = rows
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}
