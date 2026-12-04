package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/task"
)

// The retirement's own shape: a repository whose fugaro.yaml deploys the
// workflow's default variant only, while the state and the cloud still hold
// the named account's variant and an OAuth container the configuration no
// longer mounts.
const (
	retireVariant  = "app_bmb"
	retireJobName  = "fugaro-acme-sandbox-app-bmb"
	retireKeptName = "claude-oauth-token-bmb"

	retireJobAddr  = `module.repo.module.workflow["app_bmb"].google_cloud_run_v2_job.this[0]`
	retireSvcAddr  = `module.repo.module.workflow["app_bmb"].google_service_account.job`
	retireKeptAddr = `module.repo.google_secret_manager_secret.this["claude-oauth-token-bmb"]`
	// The variant's own grant on the secret its job mounted (modules/workflow/
	// sa.tf:196): a derived address that holds nothing, which is what a
	// managed project's own retirement reaches beyond a job and an account.
	retireMemberAddr = `module.repo.module.workflow["app_bmb"].google_secret_manager_secret_iam_member.job["claude-oauth-token-bmb"]`
	// The repository's registry: the configuration still produces it, so it
	// is never a retirement. Its module declaration carried a
	// lifecycle.prevent_destroy until ground-rules DG3 took it off every
	// registry of the tree (D3430); what protects a retirement of the address
	// is infra's own promise (infra.KeptRegistry).
	retireRegistryAddr = `module.repo.google_artifact_registry_repository.images[0]`
	// retireBucketAddr is a repository bucket the configuration stopped
	// producing: the data-holding case the ruling names, and the one address
	// here whose stop is the allowlist's decision alone.
	retireBucketAddr = `module.repo.google_storage_bucket.this["acme-sandbox-cache"]`
	// retireForeignAddr is the installation root's own address in the
	// repository's state, of a type the allowlist allows (an identity): what
	// stops it is that it is not the repository's, not what it is.
	retireForeignAddr = `module.installation.google_service_account.deployer`
)

// updateNextCommand is the command the retirement's summary and its refusals
// name since UO4a (D3421): the plain update, the flag --retire having gone. It
// is the test's own name for the literal, and not a constant the CLI keeps --
// retireNextCommand, which named `fugaro update --repo . --retire`, is deleted.
const updateNextCommand = "fugaro update"

// retireKeptSecretID is the container's Secret Manager ID as a real state's
// own values carry it: the derived name (gcp.SecretID), not the logical name
// repeated. With the two equal the confirmation's "logical (id)" line and the
// golden's KEPT row read "claude-oauth-token-bmb (claude-oauth-token-bmb)",
// which no real repository's state holds (review round 2, nit).
func retireKeptSecretID(t *testing.T) string {
	t.Helper()
	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	return gcp.SecretID(slug, retireKeptName)
}

// retireOpts are the rig's knobs.
type retireOpts struct {
	// loosen adds a create the cover does not admit (an owner binding for a
	// stranger) to the retirement's plan.
	loosen bool
	// protection is what the state says the orphaned job's
	// deletion_protection is: the one attribute the refusal gate reads.
	protection bool
	// noJobInState is a resume: an earlier run's state removal already took
	// the job's address out, so only the labels remember it.
	noJobInState bool
	// stateEmpty is a project with nothing left in the state at all: every
	// retirement this rig knows is out of it, so only the labels can speak.
	stateEmpty bool
	// noOrphanJob leaves the cloud without the orphaned job, so the label
	// list has nothing to add either and the retirement set is empty.
	noOrphanJob bool
	// outside, when set, is an extra address the plan deletes that the
	// retirement set does not name.
	outside string
	// stateUnreadable makes the repository root's state read fail, the way
	// terraform fails when the backend holds no state it can read.
	stateUnreadable bool
	// planAbort, when set, is the stderr of a plan that fails with exit 1:
	// prevent_destroy_wrapped.txt for the §3.3 early abort, anything else
	// for a plan that simply failed after the state removal.
	planAbort string
	// deleteFails, when non-zero, is the HTTP status the Cloud Run API
	// answers a job delete with.
	deleteFails int
	// keptAsNote is the resume-after-a-failed-delete case: the kept
	// container is no longer in the state, and the label list is the only
	// thing that still knows about it.
	keptAsNote bool
	// keptLive is the union's own case (N4): the kept container is live in
	// Secret Manager carrying this repository's labels AND still in the
	// state, so Readiness unions it back into RepoSpec.Secrets, the plan
	// re-produces its address and adopts it. It is not a retirement.
	keptLive bool
	// jobNoName is a job the state holds whose own `name` attribute could
	// not be read: Protected keeps it in the removal set (the conservative
	// direction) and the API delete has no name to call.
	jobNoName bool
	// jobNoProtection is a job whose state carries no deletion_protection
	// attribute at all: Protected is still true (the conservative default
	// the removal set needs), but nothing was read, so the refusal gate may
	// not fire on it (design §3.1).
	jobNoProtection bool
	// stateRmFails makes the state removal succeed for its first address and
	// fail for its second: the midway failure M-D's naming rule is about.
	stateRmFails bool
	// planClean is the resume's own shape: an earlier run already removed the
	// addresses and applied, so terraform's plan changes nothing (exit 0,
	// -detailed-exitcode's own "no changes") and the API delete is the only
	// thing still owed (see noJobInState).
	planClean bool
	// deleteOpError is the delete's operation ending in error: the API
	// accepted the delete, the operation finished badly, and the job is
	// still there -- the run must not report it deleted.
	deleteOpError string
	// deletePolls holds the delete's operation open for that many reads of
	// it, so the run's third outcome ("the job delete is still running") is
	// reached end to end rather than only in deleteOrphanedJob's own test.
	deletePolls int
	// member adds the gone variant's own grant on the secret its job mounted
	// to the state and to the plan: a derived address beside the job and the
	// account, which is the set a managed project's own update retires.
	member bool
	// bucket adds a repository bucket the configuration no longer produces to
	// the state and to the plan: a data-holding address, which is what stops a
	// managed project's own retirement (it is a type the allowlist retained,
	// not one it left undecided).
	bucket bool
	// foreign adds an address of another root -- the installation's -- that
	// the repository's configuration never produced, of a type the allowlist
	// allows: the stop it makes is the module bound's and not the type's.
	foreign bool
	// apiKey is the checkout's own agent.auth: an `api-key` repository mounts
	// the Anthropic key's container, which is the one model credential the copy
	// enters under a marker naming a container of the repository's own
	// (copyRepositoryKeys) — so it is the credential a run of KS15's class can
	// release, and the rig that pins the release is this one.
	apiKey bool
}

// retireRig is an onboarded repository ready to plan, with the retirement's
// state and cloud in place. The state read (`show -json` with no plan file)
// is scripted apart from the plan's, so a test can tell what the run did
// with each.
type retireRig struct {
	*initRig
	label string // the repository's label, as the spec and the cloud carry it
	auth  string // the checkout's agent.auth, which is what its jobs mount
}

// newRetireRig builds the rig, in the checkout of acme/sandbox.
func newRetireRig(t *testing.T, o retireOpts) *retireRig {
	t.Helper()
	fakeTerminal(t)
	for _, k := range agentMarkers {
		t.Setenv(k, "") // this session may be a coding agent's
	}
	r := newInitRig(t)
	r.repoReady(t)

	slug, err := task.Slug("bitbucket", "acme/sandbox")
	if err != nil {
		t.Fatal(err)
	}
	label, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	// Both of the repository root's reads are scripted under "repo" -- the
	// root terraform runs in -- so the plain "show" key keeps answering the
	// installation root the way repoReady left it: a state, not a plan.
	r.script["show -json@repo"] = map[string]any{"stdout": retireStateDoc(t, o)}
	if o.stateUnreadable {
		r.script["show -json@repo"] = map[string]any{"exit": 1, "stderr": "Failed to load state: no such file or directory"}
	}
	plan := []planChange{
		retireChange(retireSvcAddr, "google_service_account", "delete"),
		retireJobUpdate(),
		retireChange(retireRegistryAddr, "google_artifact_registry_repository", "create"),
	}
	if o.member {
		plan = append(plan, retireChange(retireMemberAddr, "google_secret_manager_secret_iam_member", "delete"))
	}
	if o.outside != "" {
		plan = append(plan, retireChange(o.outside, "google_storage_bucket_iam_member", "delete"))
	}
	if o.loosen {
		c := retireChange(`module.repo.google_project_iam_member.probe`, "google_project_iam_member", "create")
		c["change"].(map[string]any)["after"] = map[string]any{"role": "roles/owner", "member": "user:probe@example.invalid"}
		plan = append(plan, c)
	}
	if o.bucket {
		plan = append(plan, retireChange(retireBucketAddr, "google_storage_bucket", "delete"))
	}
	if o.foreign {
		plan = append(plan, retireChange(retireForeignAddr, "google_service_account", "delete"))
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.2", "resource_changes": plan})
	if err != nil {
		t.Fatal(err)
	}
	r.script["show@repo"] = map[string]any{"stdout": string(b)}
	r.script["plan"] = map[string]any{"exit": 2} // the plan changes something
	if o.planClean {
		// -detailed-exitcode: 0 is "no changes", and a resume whose apply
		// already happened is exactly that.
		r.script["plan"] = map[string]any{"exit": 0}
	}
	if o.planAbort != "" {
		r.script["plan"] = map[string]any{"exit": 1, "stderr": o.planAbort}
	}
	if o.stateRmFails {
		r.script["state rm"] = []map[string]any{
			{"exit": 0},
			{"exit": 1, "stderr": "Error: Cannot remove object from state: the backend refused the write"},
		}
	}
	r.save(t)
	if o.deleteFails != 0 {
		r.run.FailDeleteWith = o.deleteFails
	}
	if o.deleteOpError != "" || o.deletePolls != 0 {
		r.run.SetJobFaults(gcpfake.JobFaults{DeletePolls: o.deletePolls, DeleteOpError: o.deleteOpError})
	}
	if o.keptAsNote || o.keptLive {
		// The container an earlier run released: out of the state (keptAsNote)
		// or still in it (keptLive), in both cases live in Secret Manager with
		// its labels, which is the only record left.
		r.sm.Seed(retireKeptSecretID(t), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: retireKeptName,
		}, []byte("v"))
	}

	// The cloud: the orphaned job carrying this variant's labels. The kept
	// container is deliberately NOT in it unless keptLive asks for the
	// union's case -- discovery adopts a live labelled container back into
	// the spec (the project's own layer), so the plain retirement is one the
	// cloud no longer holds: the state still manages it and fugaro.yaml no
	// longer mounts it.
	if !o.noOrphanJob {
		r.run.SetJob(retireJobName, map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelWorkflow: retireVariant,
		}, "us-east5-docker.pkg.dev/proj-1234/fugaro/app:1")
	}

	auth := "oauth"
	if o.apiKey {
		auth = "api-key"
	}
	t.Chdir(repoCheckout(t, "https://bitbucket.org/acme/sandbox.git", checkoutYAML("bitbucket", auth, "aurora", "")))
	return &retireRig{initRig: r, label: label, auth: auth}
}

// retireChange is one plan entry, with the type the address really has (the
// rig's own change() guesses it from a prefix, which these addresses do not
// carry).
func retireChange(addr, typ string, actions ...string) planChange {
	return planChange{"address": addr, "type": typ,
		"change": map[string]any{"actions": actions, "before": map[string]any{}, "after": map[string]any{}}}
}

// retireStateDoc is the repository's state: the retired variant's job (with
// the deletion_protection the state carries) and service account, and the
// OAuth container no workflow mounts any more.
func retireStateDoc(t *testing.T, o retireOpts) string {
	t.Helper()
	workflow := []any{}
	if !o.stateEmpty {
		workflow = append(workflow, map[string]any{"address": retireSvcAddr, "mode": "managed", "type": "google_service_account", "name": "job",
			"values": map[string]any{"account_id": retireJobName}})
	}
	if !o.noJobInState && !o.stateEmpty {
		values := map[string]any{"name": retireJobName, "location": "us-east5", "deletion_protection": o.protection}
		if o.jobNoName {
			delete(values, "name")
		}
		if o.jobNoProtection {
			delete(values, "deletion_protection")
		}
		workflow = append(workflow, map[string]any{"address": retireJobAddr, "mode": "managed", "type": "google_cloud_run_v2_job", "name": "this",
			"values": values})
	}
	if o.member && !o.stateEmpty {
		workflow = append(workflow, map[string]any{"address": retireMemberAddr, "mode": "managed",
			"type": "google_secret_manager_secret_iam_member", "name": "job",
			"values": map[string]any{"secret_id": retireKeptSecretID(t), "role": "roles/secretmanager.secretAccessor"}})
	}
	root := []any{}
	if o.bucket && !o.stateEmpty {
		root = append(root, map[string]any{"address": retireBucketAddr, "mode": "managed", "type": "google_storage_bucket", "name": "this",
			"values": map[string]any{"name": "acme-sandbox-cache"}})
	}
	if o.foreign && !o.stateEmpty {
		root = append(root, map[string]any{"address": retireForeignAddr, "mode": "managed", "type": "google_service_account", "name": "deployer",
			"values": map[string]any{"account_id": "fugaro-deployer"}})
	}
	if !o.keptAsNote {
		root = append(root, map[string]any{"address": retireKeptAddr, "mode": "managed", "type": "google_secret_manager_secret", "name": "this",
			"values": map[string]any{"secret_id": retireKeptSecretID(t)}})
	}
	doc := map[string]any{
		"format_version": "1.0",
		"values": map[string]any{"root_module": map[string]any{
			"resources": root,
			"child_modules": []any{map[string]any{
				"address":       "module.repo",
				"child_modules": []any{map[string]any{"address": `module.repo.module.workflow["app_bmb"]`, "resources": workflow}},
			}},
		}},
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// callIndex is where the first invocation of sub appears in the recorded
// terraform calls, or -1.
func (r *retireRig) callIndex(t *testing.T, sub string) int {
	t.Helper()
	for i, c := range r.calls(t) {
		name := c[0]
		if name == "state" && len(c) > 1 {
			name += " " + c[1]
		}
		if name == sub {
			return i
		}
	}
	return -1
}

// retireClients is the run's own clients, built the way the run builds them.
func retireClients(t *testing.T, r *initRig) *infra.Clients {
	t.Helper()
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := newInitClients(t.Context(), lc)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// retireText is a retire run's whole account: what the terminal printed, the
// error a refusal carries, and the log. The terminal gets one line and the log
// the whole summary (printRetirements, retireLine), so a test about what the
// summary says reads the log beside the screen.
func retireText(t *testing.T, before map[string]bool, out, errOut string, err error) string {
	t.Helper()
	return readOut(out, errOut, err) + logsAdded(t, before, "setup")
}

// The reading flags still exclude one another, and the retirement has left
// their company (UO4a): a --plan-only run is no longer refused for a
// retirement, it reports the set and changes nothing (that is
// TestInitRepoPlanOnlyRemovesNothing, which is where --retire and --plan-only
// used to be refused).
func TestInitRepoReadingFlagsExcludeOneAnother(t *testing.T) {
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	_, _, err := executeStdin(t, "", "setup", "--repo", "--plan-only", "--print-vars")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "exclude one another") {
		t.Fatalf("exit %d, err %v; want the flags refused", ExitCode(err), err)
	}
}

// The gate's own rule, on its own: a job is blocking only when the state
// both holds it and says its protection is on -- a value, not the
// conservative default (ProtectedRead). Protected alone cannot tell the two
// apart, and the refusal may not put words in the state's mouth (design
// §3.1, review round 3).
func TestBlockingJobsReadsTheStatesOwnProtection(t *testing.T) {
	rets := []infra.Retirement{
		{Address: retireJobAddr, Kind: "workflow job", Protected: true, ProtectedRead: true},
		{Address: retireSvcAddr, Kind: "service account", Protected: true},
	}
	if got := blockingJobs([]string{retireJobAddr, retireSvcAddr}, rets); len(got) != 1 || got[0].Address != retireJobAddr {
		t.Errorf("blockingJobs = %v, want only the protected job", got)
	}
	if got := blockingJobs([]string{retireSvcAddr}, rets); len(got) != 0 {
		t.Errorf("blockingJobs = %v, want nothing: the state does not hold the job", got)
	}
	open := []infra.Retirement{{Address: retireJobAddr, Kind: "workflow job", Protected: false, ProtectedRead: true}}
	if got := blockingJobs([]string{retireJobAddr}, open); len(got) != 0 {
		t.Errorf("blockingJobs = %v, want nothing for a job the state says is not protected", got)
	}
	// The conservative default: a job whose protection could not be read is
	// protected for the removal set, and not blocking for the gate.
	unread := []infra.Retirement{{Address: retireJobAddr, Kind: "workflow job", Protected: true}}
	if got := blockingJobs([]string{retireJobAddr}, unread); len(got) != 0 {
		t.Errorf("blockingJobs = %v, want nothing for a job whose deletion_protection the state does not carry", got)
	}
	if !unread[0].Protected {
		t.Error("an unread attribute must still leave the job protected: the removal set may not guess it unprotected")
	}
}

// The set splits by what actually happens to each row, and nothing deletes
// a kept row (I3).
func TestRetireSplitIsWhatHappensToEachRow(t *testing.T) {
	const goneByLabel = `module.repo.module.workflow["gone"].google_cloud_run_v2_job.this[0]`
	const goneByLabel2 = `module.repo.module.workflow["gone2"].google_cloud_run_v2_job.this[0]`
	spec := infra.RepoSpec{Name: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	inState := []string{retireJobAddr, retireSvcAddr, retireKeptAddr, goneByLabel}
	rets := []infra.Retirement{
		// The state holds it, its protection is off: the plan's own delete
		// finishes it, and calling the API on it would delete twice.
		{Address: retireJobAddr, Kind: "workflow job", Job: retireJobName},
		{Address: retireSvcAddr, Kind: "service account"},
		{Address: retireKeptAddr, Kind: "secret container", Logical: retireKeptName, Kept: infra.KeptSecret},
		// The state still holds it and says its protection is on: no apply
		// can finish it.
		{Address: goneByLabel, Kind: "workflow job", Job: "fugaro-acme-sandbox-gone", Protected: true},
		// The labels found it and the state never had it.
		{Address: goneByLabel2, Kind: "workflow job", Job: "fugaro-acme-sandbox-gone2"},
	}
	api, apply, kept := infra.RetireSplit(inState, spec, rets)
	got := func(rs []infra.Retirement) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Address)
		}
		return out
	}
	if want := []string{goneByLabel, goneByLabel2}; !slices.Equal(got(api), want) {
		t.Errorf("api = %v, want %v", got(api), want)
	}
	if want := []string{retireJobAddr, retireSvcAddr}; !slices.Equal(got(apply), want) {
		t.Errorf("apply = %v, want %v", got(apply), want)
	}
	if want := []string{retireKeptAddr}; !slices.Equal(got(kept), want) {
		t.Errorf("kept = %v, want %v", got(kept), want)
	}
}

// retireLogSink is a log a retirement test can read: the run's own output goes
// to it (report.Reporter.Stream, whose Sink this is), and Path is what the
// terminal's one line names.
type retireLogSink struct {
	strings.Builder
	path string
}

func (s *retireLogSink) Path() string { return s.path }
func (s *retireLogSink) Close() error { return nil }

// The terminal gets one line for a retirement however many addresses it has,
// and the log gets the lists (the owner's run of 2026-11-28: a 53-address
// retirement filled the screen with the Going away, KEPT and Order of
// operations lists). The one line counts what goes and what is kept and names
// the log; the confirmation is one line too, without a secret in it.
func TestRetireTerminalIsOneLineAndTheListsAreInTheLog(t *testing.T) {
	spec := infra.RepoSpec{Name: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	var rets []infra.Retirement
	for i := range 45 {
		rets = append(rets, infra.Retirement{
			Address: fmt.Sprintf(`module.repo.module.workflow["gone%d"].google_cloud_run_v2_job.this[0]`, i),
			Kind:    "workflow job", Job: fmt.Sprintf("fugaro-acme-sandbox-gone%d", i),
			Cause: "the configuration no longer deploys this variant",
		})
	}
	for i := range 8 {
		rets = append(rets, infra.Retirement{
			Address: fmt.Sprintf(`module.repo.google_secret_manager_secret.this["token-%d"]`, i),
			Kind:    "secret container", Kept: infra.KeptSecret, Logical: fmt.Sprintf("token-%d", i),
		})
	}
	log := &retireLogSink{path: "/home/u/.local/state/fugaro/logs/update-20261128061527-4242.log"}
	var out strings.Builder
	r := &initRun{w: &out, rep: report.New(report.Options{Sink: log}), repLog: log,
		projectName: "aurora", gcpProject: initProject, retireSet: rets}
	if err := r.printRetirements(spec, rets); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if n := len([]rune(text)); n > 300 {
		t.Errorf("the terminal gets %d characters for a 53-address retirement, want under 300:\n%s", n, text)
	}
	for _, want := range []string{"retires 53 addresses", "45 go away", "8 kept", log.path} {
		if !strings.Contains(text, want) {
			t.Errorf("the one line does not say %q:\n%s", want, text)
		}
	}
	for _, list := range []string{"Going away", "KEPT —", "Order of operations", "Next command", rets[0].Address} {
		if strings.Contains(text, list) {
			t.Errorf("the terminal carries the %q list rather than the log:\n%s", list, text)
		}
	}
	// The log holds the lists whole: every address, the reasons, what is kept
	// and what to do next.
	for _, want := range []string{
		"Going away (45, predicted from the state and the labels)",
		"KEPT — Fugaro never deletes a secret or a secret version:",
		"Order of operations:", "Next command:", updateNextCommand,
		rets[0].Address, rets[44].Address, rets[52].Logical,
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log does not hold %q:\n%s", want, log.String())
		}
	}
	// The confirmation is one line, and it names no secret: the kept
	// containers are the log's KEPT list.
	what := r.retireWhat(spec, rets)
	if strings.ContainsAny(what, "\r\n") {
		t.Errorf("the confirmation is not one line: %q", what)
	}
	if n := len([]rune(what)); n > 200 {
		t.Errorf("the confirmation is %d characters, too long to read as a question: %q", n, what)
	}
	for _, secret := range []string{rets[52].Logical, rets[52].Address} {
		if strings.Contains(what, secret) {
			t.Errorf("the confirmation lists the kept secret %q: %s", secret, what)
		}
	}
}

// A protected job of a workflow variant that is still deployed is the row
// nothing deletes: the state removal takes it out (its protection is on),
// the plan then cannot see it at all, and the API delete refuses that kind
// by rule -- the job of a deployed variant must never be a candidate for it
// (M3). The summary used to list it under "Going away ... the plan will
// delete", which is false the moment it leaves the state; it belongs to the
// removal list alone (review round 2, M-D).
func TestPrintRetirementsCountsALiveVariantsJobAsRemoved(t *testing.T) {
	const liveJob = `module.repo.module.workflow["app"].google_cloud_run_v2_job.this[0]`
	spec := infra.RepoSpec{
		Name: "acme-sandbox", GCPProject: initProject, Region: "us-east5",
		Workflows: map[string]infra.WorkflowSpec{"app": {}},
	}
	rets := []infra.Retirement{
		{Address: liveJob, Kind: "job", Job: "fugaro-acme-sandbox-app", Protected: true,
			Cause: "the configuration no longer produces this job, though the workflow variant app is still deployed"},
		{Address: retireJobAddr, Kind: "workflow job", Job: retireJobName, Protected: true},
	}
	var out strings.Builder
	r := &initRun{w: &out, projectName: "aurora", gcpProject: initProject,
		retireState: []string{liveJob, retireJobAddr}, retireSet: rets}
	if err := r.printRetirements(spec, rets); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	// The variant's job is the API's; the live variant's is nobody's, so the
	// "going away" count is one and the plan deletes none of them.
	if !strings.Contains(text, "1 go away.") {
		t.Errorf("the summary does not count the live variant's job as going away by a delete:\n%s", text)
	}
	if !strings.Contains(text, "Going away (1, predicted from the state and the labels) — 0 the plan will delete, 1 deleted through the Cloud Run API after it:") {
		t.Errorf("the summary still promises the plan will delete it:\n%s", text)
	}
	if !strings.Contains(text, "Removed from Terraform's state, and never deleted (1):\n  "+liveJob+"\n") {
		t.Errorf("the summary does not list it under the removal:\n%s", text)
	}
	// The API job is not in the removal list: it goes away by its own delete.
	if strings.Contains(text, "and never deleted (1):\n  "+retireJobAddr) {
		t.Errorf("the API-deleted job is listed as never deleted:\n%s", text)
	}
}

// A run that applied its retirement and then ended before the API delete --
// a failure in the secret versions, the build resolution, the builds or the
// re-plan -- owes the user the addresses the state removal took out: they
// are alive in GCP with nothing managing them, and the delete is the step
// that never ran. Saying nothing there is what design §6 forbids (review
// round 2, M-B). A run that never applied prints nothing at all.
func TestRetireLeftoverNamesWhatAStopBeforeTheAPIDeleteOwes(t *testing.T) {
	spec := infra.RepoSpec{Name: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	boom := errors.New("the secret versions could not be read")
	var out strings.Builder
	r := &initRun{w: &out, retireApplied: true, retireRemoved: []string{retireJobAddr},
		retireSet: []infra.Retirement{{Address: retireJobAddr, Kind: "workflow job", Job: retireJobName, Region: "us-east5"}}}
	if err := r.retireLeftover(spec, boom); err != boom {
		t.Fatalf("retireLeftover = %v, want the failure it was given", err)
	}
	text := out.String()
	for _, want := range []string{
		retireJobAddr, "this address is alive in GCP with nothing managing it",
		"gcloud run jobs delete " + retireJobName, updateNextCommand,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the stop before the API delete does not say %q:\n%s", want, text)
		}
	}
	// Nothing applied: nothing is alive and unmanaged, so nothing is said.
	var quiet strings.Builder
	if err := (&initRun{w: &quiet}).retireLeftover(spec, boom); err != boom {
		t.Errorf("retireLeftover = %v, want the failure it was given", err)
	}
	if quiet.Len() != 0 {
		t.Errorf("a run that never applied named a residue: %s", quiet.String())
	}
}

// The classification reads the configuration, not the shape of an address:
// while the variant is still in fugaro.yaml no row of it is called a
// workflow job, because that kind is what the API delete keys on and the
// job of a deployed workflow must never be a candidate for it (M3).
func TestRetirementNeedsTheVariantToHaveLeftTheConfig(t *testing.T) {
	spec := infra.RepoSpec{Workflows: map[string]infra.WorkflowSpec{retireVariant: {}}}
	live := infra.Retirements([]string{retireJobAddr}, spec)
	if len(live) != 1 {
		t.Fatalf("rets = %+v, want the one address", live)
	}
	if live[0].Kind == "workflow job" {
		t.Errorf("%s was called a workflow job while %s is still in the configuration", live[0].Address, retireVariant)
	}
	if _, ok := infra.JobDeleteLabels(spec, live[0]); ok {
		t.Error("JobDeleteLabels accepted a job of a variant that is still deployed")
	}
	if !strings.Contains(live[0].Cause, retireVariant) {
		t.Errorf("cause = %q, want the variant it belongs to named", live[0].Cause)
	}
	// With the variant gone it is one, and the cause says which config edit
	// took it away.
	gone := infra.Retirements([]string{retireJobAddr}, infra.RepoSpec{})
	if len(gone) != 1 || gone[0].Kind != "workflow job" {
		t.Fatalf("rets = %+v, want one workflow job", gone)
	}
	if _, ok := infra.JobDeleteLabels(infra.RepoSpec{}, gone[0]); !ok {
		t.Error("JobDeleteLabels refused the job of a variant that is gone")
	}
	if !strings.Contains(gone[0].Cause, "fugaro.yaml") {
		t.Errorf("cause = %q, want the configuration change named", gone[0].Cause)
	}
}

// The retirement's own set is the plan's deletes of the retired addresses, plus
// the re-pointed grants the step leaves behind (RepointedGrantAllowDelete), and
// no session flag takes part in it: --allow-delete is gone (D3431), and what a
// caller narrows the plan by is this set and nothing else.
func TestRetireAllowDeleteIsTheRetirementsOwnDeletes(t *testing.T) {
	const a, b, c = "module.repo.a", "module.repo.b", "module.repo.c"
	plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		{Address: a, Change: tf.Change{Actions: []string{"delete"}}},
		{Address: b, Change: tf.Change{Actions: []string{"update"}}},
		{Address: c, Change: tf.Change{Actions: []string{"delete"}}},
	}}
	rets := []infra.Retirement{{Address: a}, {Address: b}}
	// The plan deletes two addresses and the set carries one row: a delete of an
	// address the retirement does not carry is never named, and an update of one
	// it does is not a delete and needs no permission.
	if got := retireAllowDelete(plan, rets); !slices.Equal(got, []string{a}) {
		t.Errorf("retireAllowDelete = %q, want [%s]", got, a)
	}
	// A delete of the retirement's own address the plan does not carry anywhere
	// else is named too, whatever the plan's order.
	both := &tf.Plan{ResourceChanges: []tf.ResourceChange{
		{Address: a, Change: tf.Change{Actions: []string{"delete"}}},
		{Address: c, Change: tf.Change{Actions: []string{"delete"}}},
	}}
	if got := retireAllowDelete(both, append(rets, infra.Retirement{Address: c})); len(got) != 2 {
		t.Errorf("retireAllowDelete = %q, want both of the retirement's own deletes", got)
	}
	// And a plan the retirement carries nothing of names nothing at all.
	if got := retireAllowDelete(plan, nil); len(got) != 0 {
		t.Errorf("retireAllowDelete = %q with no retirements", got)
	}
}

// A plan Terraform refused on lifecycle.prevent_destroy is the §3.3
// signature, matched however Terraform wrapped the line.
func TestPreventDestroyAbortMatchesWrappedTerraformText(t *testing.T) {
	wrapped := "Error: Instance cannot be destroyed\n\n  on secrets.tf line 1:\n\nResource " +
		retireKeptAddr + " has\nlifecycle.prevent_destroy set, but the plan calls for this resource to be\ndestroyed. To avoid this error and continue with the plan, either disable\nlifecycle.prevent_destroy or reduce the scope of the plan using the -target\nflag.\n"
	if !preventDestroyAbort(&tf.ExitError{Command: "plan", Stderr: wrapped}) {
		t.Error("the wrapped prevent_destroy message is not recognized")
	}
	if preventDestroyAbort(&tf.ExitError{Command: "plan", Stderr: "Error: something else"}) {
		t.Error("another failure was read as prevent_destroy")
	}
	if preventDestroyAbort(errors.New("plain")) {
		t.Error("a non-terraform error was read as prevent_destroy")
	}
	// M5: the abort names no flag, which since UO4a is the whole of what M5
	// asked -- a message that told the reader to rerun with a retirement flag
	// would tell them to pass one that no longer exists.
	// The address used here is the container's, so this is also I-B's unit
	// form: no message of fugaro's tells the reader to drop a
	// prevent_destroy block from a resource it never destroys.
	notRead := retireAborted(nil, retireKeptAddr, "/wd")
	if strings.Contains(notRead.Error(), "--"+retiredRetireFlag) {
		t.Errorf("the abort names the removed retirement flag: %v", notRead)
	}
	if !strings.Contains(notRead.Error(), retireKeptAddr) || !strings.Contains(notRead.Error(), "prevent_destroy") {
		t.Errorf("the abort does not name the address and the block: %v", notRead)
	}
	for _, want := range []string{"terraform state rm '" + retireKeptAddr + "'", "/wd", "keeps the secret and its value"} {
		if !strings.Contains(notRead.Error(), want) {
			t.Errorf("the abort for a resource fugaro never destroys does not say %q: %v", want, notRead)
		}
	}
	// An ordinary address is not given the module advice, and is given the
	// state removal instead (M-1): the repo root's only two
	// lifecycle.prevent_destroy declarations are the container and the
	// registry, and the embedded workdir is rewritten every run, so "take the
	// block out of the module" could not be followed even if it were safe.
	// A service account, an IAM member and a bucket grant are all things an
	// apply may destroy once the configuration stops producing them.
	const plain = `module.repo.module.workflow["app"].google_service_account.job`
	ordinary := retireAborted(nil, plain, "/wd")
	if strings.Contains(ordinary.Error(), "take the lifecycle.prevent_destroy block out of the module") {
		t.Errorf("an ordinary address is still told to edit the module: %v", ordinary)
	}
	for _, want := range []string{"terraform state rm '" + plain + "'", "/wd", "revert the configuration change"} {
		if !strings.Contains(ordinary.Error(), want) {
			t.Errorf("the abort for an ordinary address does not say %q: %v", want, ordinary)
		}
	}
	// And when Terraform's text does not yield the address, the removal is
	// asked for by the address Terraform named, not by an empty pair of
	// quotes -- which is the same wording the reader needs either way.
	unreadable := retireAborted(nil, "", "/wd")
	for _, want := range []string{"the address named in Terraform's error", "/wd", "revert the configuration change"} {
		if !strings.Contains(unreadable.Error(), want) {
			t.Errorf("the abort with no address does not say %q: %v", want, unreadable)
		}
	}
	if strings.Contains(unreadable.Error(), "state rm ''") {
		t.Errorf("the abort with no address asks to remove the empty address: %v", unreadable)
	}
	if !strings.Contains(unreadable.Error(), "a resource carries") {
		t.Errorf("the abort with no address does not read as a sentence: %v", unreadable)
	}
	read := retireAborted([]infra.Retirement{{Address: retireKeptAddr, Kept: infra.KeptSecret}}, retireKeptAddr, "/wd")
	if !strings.Contains(read.Error(), updateNextCommand) {
		t.Errorf("the abort does not name the next command for an address the retirement removes: %v", read)
	}
	// The address Terraform named is pulled out of its own wrapped text.
	if got := preventDestroyAddress(&tf.ExitError{Command: "plan", Stderr: wrapped}); got != retireKeptAddr {
		t.Errorf("preventDestroyAddress = %q, want %q", got, retireKeptAddr)
	}
}

// deleteOrphanedJob's own contract, case by case (Review Focus 7): the
// labels first, 404 as done, the operation waited for, and the outcomes told
// apart.
func TestDeleteOrphanedJobRefusesAnotherRepositoriesOrVariantsJob(t *testing.T) {
	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, ok := infra.JobDeleteLabels(spec, infra.Retirement{Address: retireJobAddr, Kind: "workflow job"})
	if !ok {
		t.Fatal("no label set for a workflow job")
	}

	r.run.SetJob(retireJobName, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: "another-repo", gcp.LabelWorkflow: retireVariant,
	}, "")
	err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	if err == nil {
		t.Fatal("another repository's job was deleted")
	}
	if !strings.Contains(err.Error(), gcp.LabelRepo) {
		t.Errorf("the refusal does not name the label that did not match: %v", err)
	}

	// The repository's label, another variant: the case that would delete a
	// surviving workflow's job.
	r.run.SetJob(retireJobName, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelWorkflow: "app",
	}, "")
	err = deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	if err == nil {
		t.Fatal("another variant's job was deleted")
	}
	if !strings.Contains(err.Error(), gcp.LabelWorkflow) {
		t.Errorf("the refusal does not name %s: %v", gcp.LabelWorkflow, err)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("a refused job was deleted: %v", deletes)
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("a refused job is gone")
	}
}

// The check job is deleted under its own label (fugaro_role=check, no
// fugaro_workflow): demanding a workflow label there would leave a retired
// check job alive forever.
func TestDeleteOrphanedJobDeletesTheCheckJobUnderTheRoleLabel(t *testing.T) {
	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, ok := infra.JobDeleteLabels(spec, infra.Retirement{Address: `module.repo.google_cloud_run_v2_job.check[0]`, Kind: "check job"})
	if !ok || want[gcp.LabelRole] != gcp.RoleCheck {
		t.Fatalf("want = %v, ok %v; want the check job's own labels", want, ok)
	}
	if _, has := want[gcp.LabelWorkflow]; has {
		t.Errorf("the check job's label set demands %s: %v", gcp.LabelWorkflow, want)
	}
	check := "fugaro-acme-sandbox-check"
	r.run.SetJob(check, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelRole: gcp.RoleCheck,
	}, "")
	if err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", check, want); err != nil {
		t.Fatalf("the check job was not deleted: %v", err)
	}
	if r.run.HasJob(check) {
		t.Error("the check job is still there")
	}
}

// A job that is already gone is done, not a failure: the resumed run and the
// hand-run gcloud delete both land here.
func TestDeleteOrphanedJobTreatsNotFoundAsDone(t *testing.T) {
	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, _ := infra.JobDeleteLabels(spec, infra.Retirement{Address: retireJobAddr, Kind: "workflow job"})
	if err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want); err != nil {
		t.Fatalf("a job that is not there: %v, want done", err)
	}
}

// A PERMISSION_DENIED is a named outcome with a way out: the installation's
// launcher role holds no run.jobs.delete, so this call runs as the operator
// and the gcloud command that finishes the work is printed.
func TestDeleteOrphanedJobReportsAPermissionDenied(t *testing.T) {
	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, _ := infra.JobDeleteLabels(spec, infra.Retirement{Address: retireJobAddr, Kind: "workflow job"})
	r.run.SetJob(retireJobName, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelWorkflow: retireVariant,
	}, "")
	r.run.FailDeleteWith = 403
	err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	if err == nil {
		t.Fatal("a refused delete was reported as done")
	}
	for _, w := range []string{"permission denied", "run.jobs.delete", gcloudJobDelete(initProject, "us-east5", retireJobName)} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal does not say %q: %v", w, err)
		}
	}
}

// The delete waits for its long-running operation rather than reporting
// success when it is created, and a wait that runs out is a third outcome:
// neither success nor failure, with the job and the operation named.
func TestDeleteOrphanedJobWaitsForItsOperationAndReportsATimeout(t *testing.T) {
	oldPolls, oldPoll := retireDeletePolls, retireDeletePoll
	retireDeletePolls, retireDeletePoll = 5, time.Millisecond
	t.Cleanup(func() { retireDeletePolls, retireDeletePoll = oldPolls, oldPoll })

	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, _ := infra.JobDeleteLabels(spec, infra.Retirement{Address: retireJobAddr, Kind: "workflow job"})
	labels := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelWorkflow: retireVariant}

	r.run.SetJob(retireJobName, labels, "")
	r.run.SetJobFaults(gcpfake.JobFaults{DeletePolls: 1})
	if err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want); err != nil {
		t.Fatalf("the delete did not wait for its operation: %v", err)
	}
	if r.run.HasJob(retireJobName) {
		t.Error("the job is still there after its operation finished")
	}

	r.run.SetJob(retireJobName, labels, "")
	r.run.SetJobFaults(gcpfake.JobFaults{DeletePolls: 1000})
	err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	var still *stillDeletingError
	if !errors.As(err, &still) {
		t.Fatalf("err = %v, want the still-deleting outcome", err)
	}
	if !strings.Contains(err.Error(), retireJobName) || !strings.Contains(err.Error(), "still deleting") {
		t.Errorf("the still-deleting outcome does not name the job and the wait: %v", err)
	}
	if still.Operation == "" {
		t.Error("the still-deleting outcome does not name the operation")
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("a job whose operation is not done was reported gone")
	}
}

// The operation's own failure (op.Error != nil) is the fourth outcome of the
// wait: the API accepted the delete, the operation ended in error, and the
// job is still there. Reporting it deleted would be §6's forbidden silent
// disagreement -- a live job with nothing managing it and nothing said
// (review round 4).
func TestDeleteOrphanedJobReportsAnOperationThatFailed(t *testing.T) {
	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, _ := infra.JobDeleteLabels(spec, infra.Retirement{Address: retireJobAddr, Kind: "workflow job"})
	r.run.SetJob(retireJobName, map[string]string{
		gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelWorkflow: retireVariant,
	}, "")
	r.run.SetJobFaults(gcpfake.JobFaults{DeleteOpError: "the job is in use"})

	err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	if err == nil {
		t.Fatal("a delete whose operation failed was reported as done")
	}
	var still *stillDeletingError
	if errors.As(err, &still) {
		t.Errorf("a failed operation was reported as still running: %v", err)
	}
	for _, w := range []string{"its operation", "failed", "the job is in use", gcloudJobDelete(initProject, "us-east5", retireJobName)} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the failure does not say %q: %v", w, err)
		}
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("a job whose operation failed is gone")
	}
}

// Both of the delete's reads can fail, and each says which read it was and
// how to finish by hand: run.jobs.get before anything is deleted, and the
// operation's own run.operations.get while waiting. Neither is a delete
// (review round 4).
func TestDeleteOrphanedJobReportsItsFailingReads(t *testing.T) {
	oldPolls, oldPoll := retireDeletePolls, retireDeletePoll
	retireDeletePolls, retireDeletePoll = 3, time.Millisecond
	t.Cleanup(func() { retireDeletePolls, retireDeletePoll = oldPolls, oldPoll })

	r := newInitRig(t)
	c := retireClients(t, r)
	spec := infra.RepoSpec{Label: "acme-sandbox", GCPProject: initProject, Region: "us-east5"}
	want, _ := infra.JobDeleteLabels(spec, infra.Retirement{Address: retireJobAddr, Kind: "workflow job"})
	labels := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: spec.Label, gcp.LabelWorkflow: retireVariant}

	// run.jobs.get, the read that says what the job is before it is deleted.
	r.run.SetJob(retireJobName, labels, "")
	r.run.SetJobFaults(gcpfake.JobFaults{GetStatus: 500})
	err := deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	if err == nil {
		t.Fatal("a job that could not be read was deleted")
	}
	for _, w := range []string{"reading it (run.jobs.get)", gcloudJobDelete(initProject, "us-east5", retireJobName)} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the read failure does not say %q: %v", w, err)
		}
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("a job whose labels could not be read was deleted: %v", deletes)
	}

	// run.operations.get, the read that says whether the delete finished.
	r.run.SetJob(retireJobName, labels, "")
	r.run.SetJobFaults(gcpfake.JobFaults{DeletePolls: 1000, OpStatus: 500})
	err = deleteOrphanedJob(t.Context(), c, initProject, "us-east5", retireJobName, want)
	if err == nil {
		t.Fatal("a delete whose operation could not be read was reported as done")
	}
	for _, w := range []string{"run.operations.get", gcloudJobDelete(initProject, "us-east5", retireJobName)} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the operation read failure does not say %q: %v", w, err)
		}
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("a job whose operation could not be read was reported gone")
	}
}

// --- Task 6: the early abort, the transcript, and the half-failure ---

// fixture is one of the run's testdata files: the text Terraform really
// printed, kept as a fixture rather than a string a test invented, so the
// matcher is pinned against the wrap Terraform actually produces.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The §3.3 signature is matched whitespace-normalized, and the real text
// proves it must be: Terraform wraps after "has", so a literal substring
// match on the signature never fires. Both halves are asserted here, so the
// normalization cannot be dropped without a test going red.
func TestPreventDestroySignatureIsWhitespaceNormalized(t *testing.T) {
	wrapped := fixture(t, "prevent_destroy_wrapped.txt")
	const needle = "has lifecycle.prevent_destroy set, but the plan calls for this resource to be destroyed"
	if strings.Contains(wrapped, needle) {
		t.Fatalf("the fixture is not wrapped, so it pins nothing:\n%s", wrapped)
	}
	if !strings.Contains(collapseSpace(wrapped), needle) {
		t.Errorf("the normalized match does not fire on the real text:\n%s", collapseSpace(wrapped))
	}
	if !preventDestroyAbort(&tf.ExitError{Command: "plan", Code: 1, Stderr: wrapped}) {
		t.Error("preventDestroyAbort does not fire on the wrapped text")
	}
	// And it stays narrow: another plan failure is not a prevent_destroy abort.
	for _, err := range []error{
		&tf.ExitError{Command: "plan", Code: 1, Stderr: "Error: Invalid provider configuration\n"},
		&tf.ExitError{Command: "state rm", Code: 1, Stderr: wrapped},
		errors.New("terraform plan: " + wrapped),
	} {
		if preventDestroyAbort(err) {
			t.Errorf("preventDestroyAbort fired on %v", err)
		}
	}
}

// The secret-safety assertion (Review Focus 2, in the one place R7 does not
// reach): across a whole retirement, nothing deletes or destroys a secret or a
// secret version, and no terraform invocation is a destroy. The state removal
// is what keeps the container's value: it leaves Secret Manager untouched. The
// container this rig retires is not one the release class covers — its value is
// not in a bundle and its repository is not served — and the class that IS
// deleted is update_delete_keys_test.go's.
func TestInitRepoRetireNeverTouchesSecretManager(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	// The container the state holds is live in Secret Manager with a value:
	// the retirement takes its address out of the state, and that value has
	// to survive.
	r.sm.Seed(retireKeptSecretID(t), nil, []byte("v"))
	if _, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo"); err != nil {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, errOut)
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("a secret was deleted: %v", got)
	}
	if got := r.sm.Destroyed(); len(got) != 0 {
		t.Errorf("a secret version was destroyed: %v", got)
	}
	for _, c := range r.calls(t) {
		for _, arg := range c {
			if arg == "destroy" || strings.Contains(arg, "-destroy") {
				t.Errorf("terraform was invoked with %q: %v", arg, c)
			}
		}
	}
	if got := r.sm.Latest(retireKeptSecretID(t)); len(got) == 0 {
		t.Errorf("the retired container's value is gone from Secret Manager")
	}
}

// --- The transcript, as a golden ---

// updateRetireGolden rewrites testdata/init_retire.golden. It is a flag of
// its own: the package's other goldens already own -update and
// -update-review, and a second flag.Bool of the same name panics.
var updateRetireGolden = flag.Bool("update-retire", false, "rewrite testdata/init_retire.golden")

// retireTranscriptRE are the run's few non-deterministic pieces: the test
// binary's own path, the checkout's temp dir, the fake servers' ports, the
// backup's timestamp, and the one line that quotes a tool's own failure
// text. Everything else -- the addresses, the counts, the confirmations,
// the commands -- must be exactly what the golden holds.
var retireTranscriptRE = []struct {
	re *regexp.Regexp
	to string
}{
	// "Warning: couldn't check origin/main's fugaro.yaml ...": the rig's
	// origin is a local URL the fetch cannot reach, and the sentence is
	// git's, so its tail is the curl on the machine -- "Could not connect
	// to server" on the builder's Linux, "Couldn't connect" in CI's
	// macOS -- and the golden may not pin that. The whole line is folded:
	// what it says is that the check could not be made, which is the same
	// on every machine.
	{regexp.MustCompile(`Warning: couldn't check origin/main's fugaro\.yaml[^\n]*`),
		"Warning: couldn't check origin/main's fugaro.yaml for project: aurora: <the fetch did not reach it>; runs read it from there"},
	// The test binary's path and the temp dir differ per machine: Linux's is
	// /tmp, macOS's is /var/folders/.../T/ (a trailing slash that must not
	// double up), so neither is spelled out.
	{regexp.MustCompile(`[^ \n"']*/go-build[0-9]+/b[0-9]+/cli\.test`), "fugaro"},
	{regexp.MustCompile(regexp.QuoteMeta(strings.TrimSuffix(os.TempDir(), "/")) + `/[^ "'\n)\]]*`), "<tmp>"},
	{regexp.MustCompile(`127\.0\.0\.1:[0-9]+`), "127.0.0.1:<port>"},
	{regexp.MustCompile(`[0-9]{8}T[0-9]{6}Z`), "<timestamp>"},
}

// normaliseRetireTranscript folds those pieces to placeholders, so the
// golden is the run's own words and nothing else.
func normaliseRetireTranscript(s string) string {
	for _, r := range retireTranscriptRE {
		s = r.re.ReplaceAllString(s, r.to)
	}
	return s
}

// retireJobUpdate is the plan's in-place update of the surviving job, with the
// one container a job's plan always carries: the cover judges what a retirement
// plan's other changes do, and a job with no container is one it refuses.
func retireJobUpdate() planChange {
	c := retireChange(`module.repo.module.workflow["app"].google_cloud_run_v2_job.this[0]`, "google_cloud_run_v2_job", "update")
	c["change"].(map[string]any)["after"] = map[string]any{"template": []any{map[string]any{"template": []any{map[string]any{
		"containers": []any{map[string]any{"image": "us-east5-docker.pkg.dev/proj-1234/fugaro-base/app:1"}}}}}}}
	return c
}

// updateRecord is this machine's record of the last update, read the way the
// console's own reader will read it (localcfg's document, not a private
// paraphrase of it), and updateRecordFor is one project's entry.
func updateRecord(t *testing.T) *localcfg.UpdateRecord {
	t.Helper()
	rec, err := localcfg.LoadUpdateRecord(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func updateRecordFor(t *testing.T, project string) localcfg.UpdateProject {
	t.Helper()
	up, ok := updateRecord(t).Projects[project]
	if !ok {
		t.Fatalf("no update was recorded for %s: %+v", project, updateRecord(t).Projects)
	}
	return up
}

// recordedAddresses is the record's own set, as its member names it.
func recordedAddresses(up localcfg.UpdateProject) []string {
	out := make([]string, 0, len(up.Retire))
	for _, r := range up.Retire {
		out = append(out, r.Address)
	}
	return out
}

// recordedRow is one row of the record by address, and the test fails when the
// set does not hold it.
func recordedRow(t *testing.T, up localcfg.UpdateProject, addr string) localcfg.UpdateRetirement {
	t.Helper()
	for _, r := range up.Retire {
		if r.Address == addr {
			return r
		}
	}
	t.Fatalf("%s is not in the recorded set %v", addr, recordedAddresses(up))
	return localcfg.UpdateRetirement{}
}

// TestUpdateRecordRowsAreTheRunsOwn: the record's row type is a copy of
// infra.Retirement (internal/infra imports localcfg, so localcfg cannot name
// it), and the copy is kept in step by hand. This is the pin: the two
// documents must come out byte for byte the same, so a member added, renamed
// or retyped on either side fails here rather than reaching the console as a
// row it cannot read.
func TestUpdateRecordRowsAreTheRunsOwn(t *testing.T) {
	rets := []infra.Retirement{
		{Address: retireJobAddr, Kind: "workflow job", Cause: "the workflow's default variant is app",
			Kept: "the job is deleted after the state removal", Job: retireJobName, Region: "us-east5",
			Protected: true, ProtectedRead: true},
		{Address: retireKeptAddr, Kind: "secret container", Cause: "no workflow mounts it",
			Kept: infra.KeptSecret, Logical: retireKeptName, SecretID: "fugaro-acme-sandbox-claude-oauth-token-bmb",
			Protected: true},
	}
	want, err := json.Marshal(rets)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(updateRecordRows(rets))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("the record's rows are\n%s\nand the run's own are\n%s", got, want)
	}
}

// recordPreviousUpdate leaves a previous update's rows in the record: what the
// run under test either replaces with its own settlement or leaves alone. It is
// the only place those rows are kept, which is what makes replacing them
// something a run has to have earned.
func recordPreviousUpdate(t *testing.T) localcfg.UpdateProject {
	t.Helper()
	prev := localcfg.UpdateProject{At: time.Date(2026, 11, 6, 9, 30, 0, 0, time.UTC), Retire: []localcfg.UpdateRetirement{
		{Address: retireJobAddr, Kind: "workflow job", Cause: "the workflow's default variant is app", Protected: true},
	}}
	if err := localcfg.RecordUpdate(os.Getenv, initProjectName, prev); err != nil {
		t.Fatal(err)
	}
	return prev
}

// noUpdateRecorded is the record's own "nothing to say": no project has an
// entry. The state directory may hold other files (the remembered checkouts
// are written by the same runs), so what it asserts is the record's reader
// answering with an empty document.
func noUpdateRecorded(t *testing.T, why string) {
	t.Helper()
	if rec := updateRecord(t); len(rec.Projects) != 0 {
		t.Errorf("%s wrote an update record: %+v", why, rec.Projects)
	}
}

// TestRetireWalkGoesOnPastOneRepositorysError is D3644's walk half (UR2): one
// repository whose own root cannot be read holds that repository for the owner
// and the walk goes on, retiring the repositories behind it in the same update.
// The read that fails is the root's terraform initialising against the
// installation's state bucket -- a 403 there, or a state that will not open --
// which is a refusal about that repository and about nothing else.
//
// Before this the walk returned the error (init_retire.go's own `return err`):
// the repositories the run had read were left alone, the ones behind the
// failure were never looked at, and one repository's permission left a whole
// project on its per-repository terrace for ever.
func TestRetireWalkGoesOnPastOneRepositorysError(t *testing.T) {
	const repo = enrolledRootsSandbox
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{enrolledRootsSibling, repo}, rooted: []string{enrolledRootsSibling, repo},
		proxy: true, forget: true,
	})
	// The sibling's root is read first (canonicalViews orders the project's
	// repositories), and its terraform does not initialise: the state bucket
	// refuses it. The terraform key is root-scoped, so only the walk's own
	// roots are answered by it.
	r.script["init@repo"] = []map[string]any{
		{"exit": 1, "stderr": "Error: Failed to get existing workspaces: 403 forbidden"},
		{"exit": 0},
	}
	// The held repository's state is never read, so the sequence's first answer
	// is the repository's behind it -- and the second is its emptied state
	// object, which a versioned bucket lets go of (forgetRetiredRoot).
	r.script["show -json@repo"] = []map[string]any{
		{"stdout": repoRootStateDoc(t, r.slug[repo])},
		{"stdout": emptyStateDoc},
	}
	r.save(t)

	out, err := r.update(t)
	if err == nil {
		t.Fatalf("a run that held a repository reported success:\n%s", out)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("the run is exit %d, want %d: one repository's refusal is held for the owner, never a failure of the whole update\n%s",
			got, ExitUserError, out)
	}

	// The refusal is one repository's own line, in the contract's needs-you
	// state, and it says which repository and why.
	want := "held for you (repository): " + enrolledRootsSibling + ": its own root is not retired here"
	if !strings.Contains(out, want) {
		t.Errorf("the run does not hold %s:\n  want %q\n%s", enrolledRootsSibling, want, out)
	}

	// The held repository is left exactly as it was: its state removal, its
	// plan and its apply never ran.
	for _, j := range []string{enrolledJobName(r.slug[enrolledRootsSibling]), enrolledCheckJobName(r.slug[enrolledRootsSibling])} {
		if !r.run.HasJob(j) {
			t.Errorf("%s is gone: the repository the run held was retired anyway", j)
		}
	}
	if names := r.stateObjects(t, enrolledRootsSibling); len(names) == 0 {
		t.Errorf("the held repository's state object went, so a later update has nothing left to retire")
	}

	// And the walk did not stop: the repository behind the failure was retired
	// in this very update.
	for _, j := range []string{enrolledJobName(r.slug[repo]), enrolledCheckJobName(r.slug[repo])} {
		if r.run.HasJob(j) {
			t.Errorf("%s is still there: the walk stopped at the first repository's error instead of retiring %s", j, repo)
		}
	}
}
