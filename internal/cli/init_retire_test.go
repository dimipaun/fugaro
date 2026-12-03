package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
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
	retireRegistryAddr = `module.repo.google_artifact_registry_repository.images`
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

// A run that nobody can ask does not retire: the confirmation is the person
// at the terminal's (UO4a, D3421), and a pipe, --json or a coding agent's
// session leaves the set alone. The gate is the two cases the design names
// and no more: the job's own state says deletion_protection = true and its
// variant has left fugaro.yaml, so no apply can finish the delete. The
// summary is printed, the one command that can finish it is named, and
// nothing was planned, removed, applied or deleted.
func TestInitRepoRetireRefusesWithoutATerminal(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	noTerminal(t)
	before := logNames(t, "setup")
	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s; want the refusal", ExitCode(err), err, out, errOut)
	}
	text := retireText(t, before, out, errOut, err)
	for _, want := range []string{
		"⚠ This change retires", retireJobAddr, retireKeptAddr, updateNextCommand,
		"no apply can delete", "1 the plan will delete, 1 deleted through the Cloud Run API after it",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the refusal does not say %q (err %v):\n%s", want, err, text)
		}
	}
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("state rm ran: %v", calls)
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("applied: %v", applies)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("deletes attempted: %v", deletes)
	}
	if r.callIndex(t, "plan") != -1 {
		t.Errorf("the plan ran: the gate is before it\n%s", text)
	}
}

// The gate reads values.deletion_protection, not "the set holds a job": a job
// the state already reports as unprotected does not stop the run, which makes
// the retirement instead -- the container leaves the state, the plan applies,
// and the unprotected job is left to that plan rather than deleted through the
// API. (The protected job is the whole flow of
// TestInitRepoRetireRunsTheWholeFlowInOrder; the unit half of the same rule is
// TestBlockingJobsReadsTheStatesOwnProtection.)
func TestInitRepoRetireGateReadsTheStateNotTheAddressList(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: false})
	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	// The refusal's own words, not the summary's ("the addresses no apply
	// can delete" is in both the order of operations and the refusal).
	if strings.Contains(text, "that no apply can delete") {
		t.Errorf("a job whose protection is already false was refused:\n%s", text)
	}
	// The summary is still printed: the state-derived rows are a retirement
	// whether or not a job of it blocks the apply.
	if !strings.Contains(text, "⚠ This change retires") {
		t.Errorf("the summary is not printed for a lowered job:\n%s", text)
	}
	if calls := r.ran(t, "state rm"); len(calls) == 0 {
		t.Errorf("the run retired nothing: no address left the state\n%s", text)
	}
	if got := r.applies(t); len(got) != 1 {
		t.Errorf("applies = %v, want the run's one apply", got)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("the run deleted an unprotected job through the API instead of leaving it to the plan: %v", deletes)
	}
}

// A state the ordinary run cannot read narrows what it can see instead of
// stopping it, which is the rule the label calls already follow (design
// §3.1a): the run warns, says the retirement could not be predicted, and
// reaches the ordinary plan with the exit status it always had -- the
// summary is the run's explanation, not a precondition for its work. The
// reading run is the one that reports it: a run nobody can ask refuses at the
// plan's own confirmation (UO4a removed the --yes that used to carry its
// answer as much as it removed --retire), and a run at a terminal on this rig
// takes the retirement instead. The retirement is the exception, and the
// second half pins it: it removes addresses from that state, so a state it
// cannot read stops it before anything is removed.
func TestInitRepoUnreadableStateWarnsAndCarriesOn(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, stateUnreadable: true})
	noTerminal(t)
	before := logNames(t, "setup")
	out, errOut, err := executeStdin(t, "", "setup", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut + logsAdded(t, before, "setup")
	if !strings.Contains(text, "could not read") || !strings.Contains(text, "a retirement cannot be predicted") {
		t.Errorf("the run did not warn that the state could not be read:\n%s", text)
	}
	if !strings.Contains(text, "--plan-only: nothing applied") {
		t.Errorf("the reading run did not reach the ordinary plan:\n%s", text)
	}
	if got := r.applies(t); len(got) != 0 {
		t.Errorf("a reading run applied: %v", got)
	}
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("the ordinary path removed state: %v", calls)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("the ordinary path deleted a job: %v", deletes)
	}
	// The labelled orphan is still named: the labels are the second source
	// of truth, and they need no state.
	if !strings.Contains(text, retireJobAddr) {
		t.Errorf("the labelled orphan is not named when the state cannot be read:\n%s", text)
	}

	fakeTerminal(t)
	r2 := newRetireRig(t, retireOpts{protection: true, stateUnreadable: true})
	out, errOut, err = executeStdin(t, "", "setup", "--repo")
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("exit %d, err %v\n%s%s; want the unreadable state to stop the retirement", ExitCode(err), err, out, errOut)
	}
	if calls := r2.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("the run removed state it could not read: %v", calls)
	}
}

// The whole flow, in order: the first typed confirmation, the state removal,
// the plan, the second typed confirmation with the plan in front of the
// user, the apply, and the API delete -- with the kept container never
// deleted and the unprotected service account left to the apply.
func TestInitRepoRetireRunsTheWholeFlowInOrder(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	rm, plan, apply := r.callIndex(t, "state rm"), r.callIndex(t, "plan"), r.callIndex(t, "apply")
	if rm == -1 || plan == -1 || apply == -1 || !(rm < plan && plan < apply) {
		t.Fatalf("state rm/plan/apply at %d/%d/%d, want the state removal first\n%s", rm, plan, apply, text)
	}
	// Only the protected addresses leave the state: the kept container and
	// the job -- and the service account, which no apply may be stopped from
	// deleting, does not.
	var rmCalls []string
	for _, c := range r.ran(t, "state rm") {
		rmCalls = append(rmCalls, strings.Join(c, " "))
	}
	rmCall := strings.Join(rmCalls, "\n")
	for _, want := range []string{retireKeptAddr, retireJobAddr} {
		if !strings.Contains(rmCall, want) {
			t.Errorf("state rm %s does not name %s", rmCall, want)
		}
	}
	if strings.Contains(rmCall, retireSvcAddr) {
		t.Errorf("state rm named the unprotected service account, which the apply must delete: %s", rmCall)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want exactly %q", deletes, retireJobName)
	}
	if r.run.HasJob(retireJobName) {
		t.Error("the orphaned job is still there")
	}
	if d, x := r.sm.Deleted(), r.sm.Destroyed(); len(d) != 0 || len(x) != 0 {
		t.Errorf("the kept secret was deleted (%v) or destroyed (%v)", d, x)
	}
	if n := strings.Count(text, "⚠ CONFIRM"); n != 2 {
		t.Errorf("%d confirmations, want two typed ones:\n%s", n, text)
	}
	if !strings.Contains(text, "removed 2 addresses from Terraform's state") {
		t.Errorf("the state removal is not reported:\n%s", text)
	}
	if !strings.Contains(text, "deleted the orphaned Cloud Run job "+retireJobName) {
		t.Errorf("the API delete is not reported:\n%s", text)
	}
}

// The confirmation names no secret. It is one line saying what remains, and
// the secrets that stay in Secret Manager are the summary's KEPT list, which
// the log holds (the owner's run of 2026-11-28: a ~1200-character question
// that repeated every secret is not a question).
func TestInitRepoRetireConfirmationNamesNoSecret(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	before := logNames(t, "setup")
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	confirmations := 0
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "⚠ CONFIRM") {
			continue
		}
		confirmations++
		for _, secret := range []string{retireKeptName, retireKeptSecretID(t)} {
			if strings.Contains(line, secret) {
				t.Errorf("the confirmation lists %q, a secret it should leave to the log: %s", secret, line)
			}
		}
	}
	if confirmations != 2 {
		t.Errorf("%d confirmations, want the first and the second:\n%s", confirmations, text)
	}
	// The kept container is still named, with its Secret Manager ID, in the log
	// the KEPT list is in.
	log := logsAdded(t, before, "setup")
	for _, want := range []string{
		retireKeptName, retireKeptSecretID(t),
		"KEPT — Fugaro never deletes a secret or a secret version:",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log does not name the kept secret %q:\n%s", want, log)
		}
	}
	if d, x := r.sm.Deleted(), r.sm.Destroyed(); len(d) != 0 || len(x) != 0 {
		t.Errorf("the kept secret was deleted (%v) or destroyed (%v)", d, x)
	}
}

// --json, a coding agent's session and a stdin that is a pipe rather than a
// terminal cover no confirmation, and since UO4a no flag does either: each of
// them is refused the set, and nothing leaves the state and nothing is
// deleted.
//
// The refusal's words are pinned per case (review round 4). What answers a
// retirement is the person at the terminal and nothing else (design §4.2), so
// a run that is not at one never reaches a prompt: it reads the gate's own
// refusal, which names the addresses, the attribute that holds them and the
// one command that finishes them -- the plain `fugaro update`, which is what
// every one of these readers has.
func TestInitRepoRetireIsRefusedToASessionNobodyCanAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		args   []string
		agent  string
		notTTY bool
	}{
		"--json":                 {args: []string{"--json"}},
		"a coding agent":         {agent: "CLAUDECODE"},
		"a pipe, not a terminal": {notTTY: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRetireRig(t, retireOpts{protection: true})
			if tc.agent != "" {
				t.Setenv(tc.agent, "1")
			}
			if tc.notTTY {
				noTerminal(t)
			}
			args := append([]string{"setup", "--repo"}, tc.args...)
			out, errOut, err := executeStdin(t, "aurora\naurora\n", args...)
			if ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d, err %v\n%s%s; want the gate's refusal", ExitCode(err), err, out, errOut)
			}
			refusal := err.Error()
			for _, want := range []string{
				"this change retires 1 Cloud Run job that no apply can delete",
				retireJobAddr,
				"Rerun at a terminal: `" + updateNextCommand + "`",
			} {
				if !strings.Contains(refusal, want) {
					t.Errorf("%s: the refusal does not say %q: %q", name, want, refusal)
				}
			}
			if s := out + errOut; strings.Contains(s, "⚠ CONFIRM") {
				t.Errorf("%s: a confirmation nobody is there to answer was put:\n%s", name, s)
			}
			if calls := r.ran(t, "state rm"); len(calls) != 0 {
				t.Errorf("%s removed state: %v", name, calls)
			}
			if applies := r.applies(t); len(applies) != 0 {
				t.Errorf("%s applied: %v", name, applies)
			}
			if deletes := r.run.JobDeletes(); len(deletes) != 0 {
				t.Errorf("%s deleted a job: %v", name, deletes)
			}
			if !r.run.HasJob(retireJobName) {
				t.Errorf("%s left the job gone", name)
			}
		})
	}
}

// A retirement is not a way to apply an unread plan: the plan's own counts
// and its full delete list are printed before the second confirmation.
//
// M-5 pins the list itself: it is the plan's deletes, not the summary's
// prediction, and the fixture tells the two apart. The retirement set holds
// three addresses -- the variant's service account the plan really deletes,
// the orphaned job the removal takes out of the state before the plan, and
// the container the plan still produces (adopted, kept) -- so a list built
// from the prediction would name the job and the container, and no apply may
// destroy either. Only `delete <the service account>` belongs in the block,
// and it has to sit between the header and the prompt.
func TestInitRepoRetireShowsThePlanBeforeTheSecondConfirmation(t *testing.T) {
	newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	second := strings.LastIndex(text, "⚠ CONFIRM")
	counts := strings.Index(text, "0 imports, 1 creates, 1 updates, 1 deletes")
	header := strings.Index(text, "the plan above is the retirement's: 0 imports, 1 creates, 1 updates, 1 deletes, 0 replaces. Deleting:")
	list := strings.Index(text, "\n  delete "+retireSvcAddr)
	if counts == -1 || header == -1 || list == -1 || second == -1 {
		t.Fatalf("counts at %d, the header at %d, the delete list at %d, the second prompt at %d:\n%s",
			counts, header, list, second, text)
	}
	// Fatal, not Error: the block below is the slice between two of these
	// offsets, so an ordering that puts the prompt first must fail here
	// rather than panic in the slice.
	if counts > second || header > second || list > second {
		t.Fatalf("the plan is shown after the second confirmation (counts %d, header %d, list %d, prompt %d)",
			counts, header, list, second)
	}
	if list < header {
		t.Errorf("the delete list is printed before the line that introduces it (header %d, list %d)", header, list)
	}
	// The block is the plan's own list: exactly the deletes of this plan, one
	// address a line, and nothing the prediction holds.
	block := text[header:second]
	var deletes []string
	for _, line := range strings.Split(block, "\n") {
		if strings.HasPrefix(line, "  delete ") {
			deletes = append(deletes, strings.TrimPrefix(line, "  delete "))
		}
	}
	if len(deletes) != 1 || deletes[0] != retireSvcAddr {
		t.Errorf("the printed delete list is %q, want only the plan's own delete of %s:\n%s", deletes, retireSvcAddr, block)
	}
	for _, predicted := range []string{retireJobAddr, retireKeptAddr} {
		if strings.Contains(block, predicted) {
			t.Errorf("the printed list names %s, which is a retirement no plan of this run deletes:\n%s", predicted, block)
		}
	}
	// And both of them are in the retirement set this run printed: the block
	// above is what differs, not the summary.
	if !strings.Contains(text, retireJobAddr) {
		t.Errorf("fixture bug: the retirement set does not hold the job:\n%s", text)
	}
}

// The retirement's two confirmations at the owner's own terminal, with
// nothing typed and nobody asked: what answers for them is the person at the
// terminal, which is T7's whole rule for a step that used to read a value (a
// [y/N] under --ask is the one sanctioned exemption, and `update --repo` is
// the repo engine's own door, which reads no mark at all — so there is nothing
// for the flag to restore there and the confirmations are the ones this run
// always gives).
//
// The run is the whole retirement: the state removal, the plan that could not
// run before, the apply, the API delete — and the two banners, both confirmed
// by the terminal alone.
func TestInitRepoRetireAtTheTerminalAsksNothingAndRuns(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "", "update", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	if n := strings.Count(text, "⚠ CONFIRM"); n != 2 {
		t.Errorf("%d confirmations, want the first and the second:\n%s", n, text)
	}
	// Nothing was typed and nothing was asked: a "[y/N]" would be a prompt
	// nobody passed --ask for, and the name is the value T7 took out.
	if n := strings.Count(text, "[y/N]: "); n != 0 {
		t.Errorf("%d questions were asked at a run that passed no --ask:\n%s", n, text)
	}
	if strings.Contains(text, "Type "+initProjectName+" to confirm: ") || strings.Contains(text, "was not typed") {
		t.Errorf("the retirement asks for a value at a terminal:\n%s", text)
	}
	if n := strings.Count(text, "\n  confirmed"); n != 2 {
		t.Errorf("%d confirmations were given, want both:\n%s", n, text)
	}
	if !strings.Contains(text, "removed 2 addresses from Terraform's state; nothing was destroyed") {
		t.Errorf("the state removal did not happen:\n%s", text)
	}
	if applies := r.applies(t); len(applies) != 1 {
		t.Errorf("applies = %v, want the one the retirement owes", applies)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want the orphan the labels named", deletes)
	}
	if !strings.Contains(text, "deleted the orphaned Cloud Run job "+retireJobName) {
		t.Errorf("the API delete is not reported:\n%s", text)
	}
}

// The same resume, confirmed: the delete runs and the apply does not -- a
// clean plan is not applied again, and the confirmation's own banner says so
// rather than naming an apply that is not coming. The confirmation is the
// terminal's own here too (T7): the resume's second one is the delete's, which
// no plan shows, and it is given with nothing typed.
func TestInitRepoRetireResumeNoChangeDeletesAfterTheConfirmation(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, noJobInState: true, planClean: true})
	out, errOut, err := executeStdin(t, "", "update", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	if !strings.Contains(text, "the plan changes nothing and 1 address is already out of Terraform's state (destroying nothing), so what remains is the delete of 1 Cloud Run job through the API") {
		t.Errorf("the confirmation does not name what actually remains:\n%s", text)
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("a clean plan was applied: %v", applies)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want the orphan the labels named", deletes)
	}
	if !strings.Contains(text, "deleted the orphaned Cloud Run job "+retireJobName) {
		t.Errorf("the API delete is not reported:\n%s", text)
	}
}

// The union's own case, end to end (N4, review round 7): the OAuth container
// is live in Secret Manager carrying this repository's labels AND still in
// Terraform's state, while no job of the configuration mounts it any more.
// Readiness unions it back into RepoSpec.Secrets, so the same run's plan
// re-produces its address and adopts it: it is not a retirement, it is not
// kept, it is not handed to `terraform state rm`, and the summary says
// nothing about it.
//
// The two halves of this were pinned apart and never composed: the state-side
// test asserts a unioned container is adopted rather than released, the label
// side asserts Orphans returns the container, and the rig's plain retirement
// deliberately leaves the cloud without it -- so the composition, which is
// what a real run does, was the untested path.
func TestInitRepoRetireAdoptsALiveLabelledContainerInTheState(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, keptLive: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut

	// The union is what makes it adopted: the run reports the import the
	// plan needs to take the live container back, which is the mechanism the
	// retirement must not fight.
	if !strings.Contains(text, retireKeptName) {
		t.Errorf("the run does not mention the adopted container at all:\n%s", text)
	}
	// The retirement set is the two addresses the configuration really no
	// longer produces: the variant's service account and its job.
	if !strings.Contains(text, "⚠ This change retires 2 addresses") {
		t.Errorf("the retirement set is not the two state-derived addresses:\n%s", text)
	}
	for _, notWant := range []string{
		// The KEPT block and the removal list are the two false claims: the
		// first says the container leaves the state, the second does it.
		"KEPT — Fugaro never deletes a secret or a secret version",
		"Removed from Terraform's state, and never deleted",
	} {
		if strings.Contains(text, notWant) {
			t.Errorf("the summary says %q about a container the same run adopts:\n%s", notWant, text)
		}
	}
	// Nothing may hand its address to the state removal: the containers are
	// not removed from anything (design §1, §3.2, §4.2a).
	for _, c := range r.ran(t, "state rm") {
		if call := strings.Join(c, " "); strings.Contains(call, retireKeptAddr) {
			t.Errorf("the state removal names the adopted container: %s", call)
		}
	}
	if d, x := r.sm.Deleted(), r.sm.Destroyed(); len(d) != 0 || len(x) != 0 {
		t.Errorf("the adopted container was deleted (%v) or destroyed (%v)", d, x)
	}
	// The retirement itself still runs: the plan deletes the service account
	// and the API deletes the orphaned job.
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want the orphaned job", deletes)
	}
	if !strings.Contains(text, "deleted the orphaned Cloud Run job "+retireJobName) {
		t.Errorf("the API delete is not reported:\n%s", text)
	}
}

// The other shape of the same resume: the state removal had nothing left to
// take (every address the run knows is one the labels found), so the
// confirmation names the delete alone -- no count of addresses that never left
// the state.
func TestInitRepoRetireResumeNoChangeNamesOnlyTheDelete(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, noJobInState: true, keptAsNote: true, planClean: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	// The confirmation's own line, not the "removed 0" report below it.
	if !strings.Contains(text, "the plan changes nothing, so what remains is the delete of 1 Cloud Run job through the API") {
		t.Errorf("the confirmation does not name the delete as what remains:\n%s", text)
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.Contains(line, "the plan changes nothing") {
			continue
		}
		if strings.Contains(line, "0 addresses") {
			t.Errorf("the confirmation counts addresses that never left the state: %s", line)
		}
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want the orphan the labels named", deletes)
	}
}

// --plan-only stays read-only: the summary prints before the ordinary plan,
// and nothing is removed, deleted or applied.
func TestInitRepoPlanOnlyRemovesNothing(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	// --allow-delete names the service account: --plan-only runs the
	// ordinary guard, which refuses any delete the user did not name.
	out, errOut, err := executeStdin(t, "", "setup", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	summary := strings.Index(text, "⚠ This change retires")
	plan := strings.Index(text, "--plan-only: nothing applied")
	if summary == -1 || plan == -1 || summary > plan {
		t.Errorf("the summary (%d) is not printed before the ordinary plan (%d):\n%s", summary, plan, text)
	}
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("--plan-only removed state: %v", calls)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("--plan-only deleted a job: %v", deletes)
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("--plan-only applied: %v", applies)
	}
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

// The guard still runs inside the retirement: a plan that deletes an address
// the retirement set does not name is refused, even with the set's own
// deletes pre-allowed.
func TestInitRepoRetireRefusesADeleteOutsideTheSet(t *testing.T) {
	outside := "module.repo.google_storage_bucket_iam_member.job"
	r := newRetireRig(t, retireOpts{protection: true, outside: outside})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), outside) {
		t.Fatalf("exit %d, err %v\n%s%s; want the guard to refuse %s", ExitCode(err), err, out, errOut, outside)
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("the refused plan was applied: %v", applies)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("a job was deleted under a refused plan: %v", deletes)
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("the job was deleted under a refused plan")
	}
}

// The resume: an earlier run's state removal already took the job's address
// out, so only the labels remember it. The summary names it from them (the
// state cannot), --retire still deletes it through the API after the apply,
// and the state removal passes nothing for it.
func TestInitRepoRetireResumeFindsTheOrphanByLabel(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, noJobInState: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	if !strings.Contains(text, retireJobAddr) {
		t.Errorf("the label-read orphan is not in the summary:\n%s", text)
	}
	if rm := r.ran(t, "state rm"); len(rm) == 0 || strings.Contains(strings.Join(rm[0], " "), retireJobAddr) {
		t.Errorf("state rm = %v, want the job's address left out of it (it is not in the state)", rm)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want the label-read orphan deleted", deletes)
	}
	if r.run.HasJob(retireJobName) {
		t.Error("the orphan the labels named is still there")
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

// The state removal is one terraform call per address, so it can fail
// midway. The addresses removed before the failure are out of the state --
// alive in GCP with nothing managing them -- and design §6's rule is that
// they are named, not swallowed with the failure (review round 2, M-D). The
// rig's state holds two protected addresses (the container and the job), and
// the script fails the second call.
func TestInitRepoRetireNamesWhatAPartialStateRemovalTook(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, stateRmFails: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err == nil {
		t.Fatalf("the partial state removal did not fail the run\n%s%s", out, errOut)
	}
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	// Removals sorts, so the container's address is the call that succeeded
	// and the job's is the one that failed.
	for _, want := range []string{
		retireKeptAddr, "this address is alive in GCP with nothing managing it",
		"Rerun " + updateNextCommand,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the midway failure does not say %q:\n%s", want, text)
		}
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("applies = %v, want none: the removal did not finish", applies)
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

// A plan that dies on prevent_destroy is re-framed: the summary was printed
// first, and the run's own words are the next command, not Terraform's text
// (Review Focus 5). The fixture is the owner's own case -- a wrapped refusal
// naming a repo secret container the configuration stopped producing -- so
// the address Terraform names is one this change really retires, which is
// what makes the next command the right advice. Terraform's stderr is streamed
// by the terraform plumbing either way -- that is what "nothing is hidden,
// only re-framed" means -- so what is asserted about the raw text is the run's
// own message, and the stdout the summary owns.
//
// The run is one nobody can ask, which is the run that reaches a plan at all
// with a retirement in front of it (UO4a): at a terminal the same set is
// retired first and the plan never sees the container.
func TestInitRepoPreventDestroyReframed(t *testing.T) {
	r := newRetireRig(t, retireOpts{planAbort: fixture(t, "prevent_destroy_wrapped.txt")})
	noTerminal(t)
	before := logNames(t, "setup")
	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	// The addresses are the log's (printRetirements); the line is the run's.
	text := out + logsAdded(t, before, "setup")
	if !strings.Contains(text, "⚠ This change retires") || !strings.Contains(text, retireJobAddr) {
		t.Errorf("the summary was not printed:\n%s", text)
	}
	if strings.Contains(out, "lifecycle.prevent_destroy") {
		t.Errorf("Terraform's text reached stdout:\n%s", out)
	}
	if err == nil || !strings.Contains(err.Error(), "the plan was refused: "+retireKeptAddr) || !strings.Contains(err.Error(), "this change retires it") {
		t.Errorf("the failure was not re-framed as a retirement naming the address Terraform named: %v", err)
	}
	if err == nil || !strings.Contains(err.Error(), updateNextCommand) {
		t.Errorf("the re-framing does not name the next command: %v", err)
	}
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("an ordinary run removed state: %v", calls)
	}
}

// The reframing never tells the reader to drop a lifecycle.prevent_destroy
// block from a resource fugaro itself never destroys (review round 2, I-B):
// the modules are embedded in the binary and PrepareWorkdir rewrites the
// workdir, so the advice cannot be followed; and taking it would delete a
// secret container with every version in it, or a registry with every image
// -- the one thing fugaro promises never to do. The registry is the case
// here: the configuration still produces it, so it is not a retirement at
// all, which is what puts it on this branch. The fixture's own wrapped text
// carries the address, and the run is one nobody can ask for
// TestInitRepoPreventDestroyReframed's reason.
func TestInitRepoPreventDestroyOnAResourceFugaroNeverDestroys(t *testing.T) {
	aborted := strings.Replace(fixture(t, "prevent_destroy_wrapped.txt"), retireKeptAddr, retireRegistryAddr, 1)
	r := newRetireRig(t, retireOpts{planAbort: aborted})
	noTerminal(t)
	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	msg := err.Error()
	if !strings.Contains(msg, "the plan was refused: "+retireRegistryAddr) {
		t.Errorf("the refusal does not name the address Terraform named: %v", err)
	}
	if strings.Contains(msg, "take the lifecycle.prevent_destroy block out of the module") {
		t.Errorf("fugaro tells the reader to delete the block on a resource it never destroys: %v", err)
	}
	for _, want := range []string{
		"terraform state rm '" + retireRegistryAddr + "'",
		"keeps the registry and the images in it",
		"revert the configuration change",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The workdir the state removal would run in is named, and it is the real
	// one -- under the state directory this run uses -- rather than a
	// placeholder: the reader has to run the command there.
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" || !strings.Contains(msg, "`terraform state rm '"+retireRegistryAddr+"'` in "+filepath.Join(state, "fugaro", "terraform", initProject)) {
		t.Errorf("the refusal does not name the workdir under %q: %v", state, err)
	}
	// Advice only: nothing left the state and nothing was applied.
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("the refused run removed state: %v", calls)
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("the refused run applied: %v", applies)
	}
}

// The owner's own flow, end to end, across two runs of the CLI: a run nobody
// can ask lets the plan abort on prevent_destroy for the container the
// configuration stopped producing, the refusal names the plain update, and the
// rerun -- which removes that address from the state before it plans -- gets
// past the same plan. The two runs share one rig and one script, and the fake
// terraform's sequencing is what tells them apart: `plan@repo`'s first step is
// the abort, its second is the plan the rerun sees.
func TestInitRepoPreventDestroyThenRetireFinishesIt(t *testing.T) {
	aborted := fixture(t, "prevent_destroy_wrapped.txt") // before the rig chdirs
	// The job's own deletion_protection is off, so the first run is not
	// stopped by the refusal gate: it gets as far as the plan, which is
	// where the container's prevent_destroy refuses it.
	r := newRetireRig(t, retireOpts{})
	noTerminal(t)
	r.script["plan@repo"] = []map[string]any{
		{"exit": 1, "stderr": aborted},
		{"exit": 2}, // the rerun's plan: the same changes, no destroy to refuse
	}
	r.save(t)

	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if ExitCode(err) != ExitUserError || err == nil ||
		!strings.Contains(err.Error(), "the plan was refused: "+retireKeptAddr) {
		t.Fatalf("the first run was not refused on the container: exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	if err := err; !strings.Contains(err.Error(), updateNextCommand) {
		t.Fatalf("the refusal does not name the rerun: %v", err)
	}
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Fatalf("the refused run removed state: %v", calls)
	}

	fakeTerminal(t)
	out, errOut, err = executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("the rerun failed: exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	var removed []string
	for _, c := range r.ran(t, "state rm") {
		for _, arg := range c {
			if strings.HasPrefix(arg, "module.") {
				removed = append(removed, arg)
			}
		}
	}
	if !slices.Contains(removed, retireKeptAddr) {
		t.Errorf("the rerun did not remove the container the plan refused to destroy: %v", removed)
	}
	if applies := r.applies(t); len(applies) != 1 {
		t.Errorf("applies = %v, want the rerun's one apply", applies)
	}
	// The job's deletion_protection is off here, so the plan deletes it and
	// no API delete is needed; what this test is about is the plan the
	// first run could not get past and the rerun could.
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("JobDeletes = %v, want none for an unprotected job", deletes)
	}
}

// A retirement that stops after the state removal may not stop quietly: the
// addresses that left the state are alive in GCP with nothing managing them,
// and the run says which ones, with the job delete named as the step still to
// come (Review Focus 6, design §6).
func TestInitRepoRetireHalfFailureNamesWhatWasRemoved(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, planAbort: "Error: Invalid provider configuration\n"})
	out, errOut, err := executeStdin(t, "aurora\n", "setup", "--repo")
	if ExitCode(err) != ExitRemoteError {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	for _, want := range []string{
		"removed 2 addresses from Terraform's state",
		retireKeptAddr, retireJobAddr,
		"the run stopped after the state removal",
		"nothing managing them",
		"the Cloud Run job " + retireJobName,
		updateNextCommand,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the half-failure does not say %q:\n%s", want, text)
		}
	}
	if applies := r.applies(t); len(applies) != 0 {
		t.Errorf("applied after a failed plan: %v", applies)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("deleted a job after a failed plan: %v", deletes)
	}
}

// The other half: the apply succeeded and the API delete did not. The run
// says what is left, names the command that finishes it, and exits non-zero,
// with the state already consistent.
func TestInitRepoRetireReportsAnApplyThatSucceededAndADeleteThatFailed(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, deleteFails: 500})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	if got := r.applies(t); len(got) != 1 {
		t.Errorf("applies = %v, want the apply before the delete", got)
	}
	for _, want := range []string{
		"apply ok, job delete failed", retireJobName,
		"gcloud run jobs delete " + retireJobName, updateNextCommand,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the failed delete does not say %q:\n%s", want, text)
		}
	}
}

// M4: a failed API delete does not cost the run its local config. The plan
// did apply and the state did change, so the config file is the record of what
// the deployment now is -- written before the delete's error is returned, and
// the run still exits non-zero with the delete named.
func TestInitRepoRetireFailedDeleteStillWritesTheLocalConfig(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, deleteFails: 500})
	before, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, runErr := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if ExitCode(runErr) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s; want the failed delete to exit non-zero", ExitCode(runErr), runErr, out, errOut)
	}
	text := out + errOut
	after, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, after) {
		t.Errorf("the local config was not written after the failed delete:\n%s", text)
	}
	if !strings.Contains(text, "wrote "+r.cfg) {
		t.Errorf("the config write is not reported:\n%s", text)
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatalf("the written config does not load: %v", err)
	}
	if repo, ok := lc.Repos["acme/sandbox"]; !ok || repo.Provider != "bitbucket" || repo.BaseBranch != "master" ||
		!slices.Equal(repo.Workflows, []string{"app"}) {
		t.Errorf("the written config's repository entry = %+v, want the run's own", repo)
	}
	// The error is still the delete's: writing the config does not swallow it.
	if !strings.Contains(runErr.Error(), "job delete failed") {
		t.Errorf("the returned error is not the failed delete: %v", runErr)
	}
}

// The other half of the half-failure: the apply succeeded, the API accepted
// the delete, and the operation ended in error -- so the job is still alive
// in GCP with nothing managing it. The run must say so, name the operation
// and the gcloud command, and exit non-zero rather than report the job
// deleted (design §6, review round 4).
func TestInitRepoRetireReportsADeleteWhoseOperationFailed(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, deleteOpError: "the job is in use"})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s; want a failed operation to exit non-zero", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	for _, want := range []string{
		"apply ok, job delete failed",
		"its operation",
		"the job is in use",
		"/locations/us-east5/operations/", // the operation is named
		gcloudJobDelete(initProject, "us-east5", retireJobName),
		"apply ok, and the job is out of Terraform's state and fugaro.yaml; rerun " + updateNextCommand + " to re-attempt the delete",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the failed delete does not say %q:\n%s", want, text)
		}
	}
	if err.Error() == "" || !strings.Contains(err.Error(), "job delete failed for Cloud Run job "+retireJobName) {
		t.Errorf("the returned error does not name the failed job: %v", err)
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("a job whose operation failed was reported gone")
	}
	if !strings.Contains(text, "wrote "+r.cfg) {
		t.Errorf("the failed delete cost the run its local config (M4):\n%s", text)
	}
}

// The run-level third outcome: the apply succeeded and the delete's operation
// had not reached a terminal state when the wait ran out. Neither success nor
// failure, said as such, with the job named and a rerun that re-attempts
// (design §4.2c, review round 4).
func TestInitRepoRetireReportsADeleteStillRunning(t *testing.T) {
	oldPolls, oldPoll := retireDeletePolls, retireDeletePoll
	retireDeletePolls, retireDeletePoll = 3, time.Millisecond
	t.Cleanup(func() { retireDeletePolls, retireDeletePoll = oldPolls, oldPoll })

	r := newRetireRig(t, retireOpts{protection: true, deletePolls: 1000})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s; want a delete that did not finish to exit non-zero", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	for _, want := range []string{
		"apply ok, job delete still running",
		"Cloud Run job " + retireJobName + " is still deleting: its operation",
		"is not done after",
		"/locations/us-east5/operations/",
		"apply ok, and the job is out of Terraform's state and fugaro.yaml; rerun " + updateNextCommand + " to re-attempt the delete",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the still-running delete does not say %q:\n%s", want, text)
		}
	}
	if !strings.Contains(err.Error(), "job delete still running for Cloud Run job "+retireJobName) {
		t.Errorf("the returned error does not name the still-deleting job: %v", err)
	}
	if !r.run.HasJob(retireJobName) {
		t.Error("a job whose operation is not done was reported gone")
	}
	if !strings.Contains(text, "wrote "+r.cfg) {
		t.Errorf("the unfinished delete cost the run its local config (M4):\n%s", text)
	}
}

// A protected, state-held job whose values carry no readable `name` is the
// one retirement the run cannot finish: the state removal takes the address
// out, no apply can delete the resource, and the API call needs a name it
// does not have -- guessing one is forbidden (design §3.1). The run refuses
// before anything leaves the state, names the address and the gcloud command
// that answers the question by hand, and exits non-zero: a state removal that
// left a job alive in GCP with nothing managing it, and said nothing, is the
// outcome this refuses (I3, Review Focus 6).
func TestInitRepoRetireRefusesAJobTheStateCannotName(t *testing.T) {
	// noOrphanJob too: when the label list answers, it names the job and the
	// delete goes ahead -- the empty-name path is what is left when the state
	// cannot name it and the labels cannot either (a refused or degraded
	// label call), and it is the one that must not pass silently.
	r := newRetireRig(t, retireOpts{protection: true, jobNoName: true, noOrphanJob: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	// The refusal is a returned error (the root command silences cobra's own
	// printing and main prints it), so its words are asserted on the error.
	msg := err.Error()
	for _, want := range []string{
		retireJobAddr, "nothing was removed from Terraform's state and nothing was applied",
		"the state's own values carry no name for it", "gcloud run jobs list",
		// The hand delete alone is not enough: the state still holds the
		// address, so the rerun refuses the same address again (review round
		// 2, M-C). The step after it is named.
		"`terraform state rm '" + retireJobAddr + "'` in " + filepath.Join(os.Getenv("XDG_STATE_HOME"), "fugaro", "terraform", initProject),
		updateNextCommand,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not say %q in %q\n%s", want, msg, text)
		}
	}
	if strings.Contains(text, "removed ") && strings.Contains(text, " from Terraform's state") {
		t.Errorf("a state removal was reported:\n%s", text)
	}
	// Nothing left the state: that is the whole point of refusing here.
	if got := r.ran(t, "state rm"); len(got) != 0 {
		t.Errorf("state rm = %v, want none: the job cannot be finished once it leaves the state", got)
	}
	if got := r.applies(t); len(got) != 0 {
		t.Errorf("applies = %v, want none", got)
	}
	if got := r.run.JobDeletes(); len(got) != 0 {
		t.Errorf("JobDeletes = %v, want none: no name to call the API with", got)
	}
}

// repeat.
func TestInitRepoRetireResumeDoesNotReremove(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, noJobInState: true})
	_, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, errOut)
	}
	var calls []string
	for _, c := range r.ran(t, "state rm") {
		calls = append(calls, strings.Join(c, " "))
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, retireKeptAddr) {
		t.Errorf("the container the state still holds was not removed: %s", joined)
	}
	if strings.Contains(joined, retireJobAddr) {
		t.Errorf("an address the state no longer holds was removed again: %s", joined)
	}
	// The job is still deleted: the labels are the record, not the state.
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want the orphan found by its labels", deletes)
	}
}

// The same rerun as the previous test, one step further on: the container an
// earlier retirement released is no longer in the state at all, and it is
// live with this repository's labels. With #329 on main that is the case the
// union takes: Readiness puts the container back into the spec, so the plan
// adopts it (import, kept in the module's for_each, mounted or not) and the
// run never reports it as a leftover -- no note, no KEPT row, no state
// removal, nothing deleted (I4).
func TestInitRepoRetireResumeAdoptsTheLiveLabelledContainer(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, keptAsNote: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	// The released container is a note, and only a note (design §3.1a's
	// convergence rule, review round 3): the labels are the only thing left
	// that remembers it, so the run tells the user the secret is safe -- and
	// because a note is not a retirement, there is no row for it, no state
	// removal and no delete.
	if !strings.Contains(text, "note: "+retireKeptName) {
		t.Errorf("the live labelled container got no note:\n%s", text)
	}
	for _, bad := range []string{"KEPT", retireKeptAddr} {
		if strings.Contains(text, bad) {
			t.Errorf("the live labelled container is reported as a leftover (%q):\n%s", bad, text)
		}
	}
	for _, c := range r.ran(t, "state rm") {
		if strings.Contains(strings.Join(c, " "), retireKeptAddr) {
			t.Errorf("the adopted container was removed from the state: %v", c)
		}
	}
	if d, x := r.sm.Deleted(), r.sm.Destroyed(); len(d) != 0 || len(x) != 0 {
		t.Errorf("the adopted secret was deleted (%v) or destroyed (%v)", d, x)
	}
}

// --json carries the same retirement the run printed: the summary's own rows,
// with the state's and the labels' fields filled in (design §3.2).
func TestInitRepoJSONCarriesRetirements(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "", "setup", "--repo", "--json")
	if ExitCode(err) != ExitUserError || err == nil {
		// A --json run cannot confirm a retirement, so the documented outcome
		// is the refusal -- and the result document is printed either way.
		t.Logf("exit %d, err %v\n%s", ExitCode(err), err, errOut)
	}
	var res struct {
		Retire []infra.Retirement `json:"retire"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	byAddr := map[string]infra.Retirement{}
	for _, ret := range res.Retire {
		byAddr[ret.Address] = ret
	}
	job, ok := byAddr[retireJobAddr]
	if !ok {
		t.Fatalf("the JSON has no retirement for the job: %+v", res.Retire)
	}
	if job.Job != retireJobName || job.Region == "" || !job.Protected || job.Kind != "workflow job" {
		t.Errorf("the job's row = %+v, want its name, region, kind and protection", job)
	}
	kept, ok := byAddr[retireKeptAddr]
	if !ok {
		t.Fatalf("the JSON has no retirement for the kept container: %+v", res.Retire)
	}
	if kept.Logical != retireKeptName || kept.SecretID != retireKeptSecretID(t) || kept.Kept == "" {
		t.Errorf("the container's row = %+v, want its logical name, Secret Manager ID and Kept text", kept)
	}
	if n := len(r.ran(t, "state rm")); n != 0 {
		t.Errorf("--json removed state: %d call(s)", n)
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

// The whole retirement as one transcript: the terminal's one summary line, both
// confirmations (nothing is typed for them: the person at the rig's terminal is
// the confirmation, T7), the state removal, the plan's own counts, the apply and
// the API delete, with no Terraform text anywhere in it (Review Focus 5,
// design §3.2). The fixture is the origin's own shape -- acme/sandbox losing the
// named account bmb -- and every identifier in it is the fake's.
//
// The summary's lists are the log's and not the terminal's (printRetirements,
// retireLine), and the log also holds Terraform's own account, which this
// fixture keeps out: the lists are pinned by the tests that read the log
// (TestInitRepoRetireConfirmationNamesNoSecret,
// TestInitRepoRetireSummaryListsAreInTheLog).
func TestInitRepoRetireTranscriptGolden(t *testing.T) {
	// The rig chdirs into the checkout, so the golden's path is taken first.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	newRetireRig(t, retireOpts{protection: true})
	out, errOut, runErr := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if runErr != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(runErr), runErr, out, errOut)
	}
	got := normaliseRetireTranscript(out + errOut)
	path := filepath.Join(wd, "testdata", "init_retire.golden")
	if *updateRetireGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Fatal("no golden file: go test ./internal/cli -run TestInitRepoRetireTranscriptGolden -update-retire")
		}
		t.Fatal(err)
	}
	if string(want) != got {
		t.Fatalf("the retirement transcript changed (go test -update-retire to accept):\n%s\nwant:\n%s", got, want)
	}
	for _, bad := range []string{"lifecycle.prevent_destroy", "/go-build", strings.TrimSuffix(os.TempDir(), "/") + "/"} {
		if strings.Contains(got, bad) {
			t.Errorf("the golden carries %q", bad)
		}
	}
}

// The convergence rule as #329 leaves it (design §3.1a, review D8, I4): a
// container an earlier retirement released, still live and still carrying
// this repository's labels, and a configuration that re-mounts nothing of it.
// Readiness unions it back into the spec, so the run reports no retirement,
// removes nothing from the state, deletes no secret and asks for no --retire
// advice; the run says the same thing twice, so a project with nothing left
// to retire converges instead of re-reporting forever.
//
// What the plan does with the adopted container (the import that keeps it in
// the module's for_each) is the plan's own business, printed with the plan's
// counts; the union itself is pinned by
// infra's TestRetirementsProviderDroppedIsTheUnionCase and
// TestOrphansSkipsWhatTheUnionAdopted.
func TestInitRepoRetireConvergesOnAnAdoptedContainer(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: false, stateEmpty: true, noOrphanJob: true, keptAsNote: true})
	for i := 1; i <= 2; i++ {
		// --allow-delete names the one address this fixture's plan deletes (the
		// retired service account); the container is nobody's to delete, which
		// is what the assertions below are about.
		out, errOut, err := executeStdin(t, "", "setup", "--repo")
		if err != nil {
			t.Fatalf("run %d: exit %d, err %v\n%s%s", i, ExitCode(err), err, out, errOut)
		}
		text := out + errOut
		// The adopted container is a note and nothing more: the run says its
		// value is safe, and the convergence rule -- no summary, no gate, no
		// next command -- keeps that from becoming a retirement the user is
		// asked about on every later run (design §3.1a, §6).
		if !strings.Contains(text, "note: "+retireKeptName) {
			t.Errorf("run %d: the adopted container got no note:\n%s", i, text)
		}
		for _, bad := range []string{"⚠ This change retires", "Next command:"} {
			if strings.Contains(text, bad) {
				t.Errorf("run %d: the adopted container is reported as a retirement (%q):\n%s", i, bad, text)
			}
		}
		if calls := r.ran(t, "state rm"); len(calls) != 0 {
			t.Errorf("run %d: state rm ran: %v", i, calls)
		}
	}
	if got := r.sm.Deleted(); len(got) != 0 {
		t.Errorf("a secret was deleted: %v", got)
	}
}

// A run that looked for a retirement and found none says so (review round 2,
// nit): a run that quietly says nothing about the set it read reads as one
// that never looked. The line is the whole of what it had to say -- no
// summary, no next command, no state removal -- and the ordinary plan below
// it is what runs.
func TestInitRepoRetireSaysWhenThereIsNothingToRetire(t *testing.T) {
	// The converge fixture: an empty state, no orphan job, and the container
	// live and labelled in Secret Manager, so Readiness adopts it back into
	// the spec and nothing at all is left to retire.
	r := newRetireRig(t, retireOpts{protection: false, stateEmpty: true, noOrphanJob: true, keptAsNote: true})
	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	if !strings.Contains(text, "Nothing to retire:") {
		t.Errorf("--retire with nothing to retire said nothing:\n%s", text)
	}
	for _, bad := range []string{"⚠ This change retires", "Next command:"} {
		if strings.Contains(text, bad) {
			t.Errorf("the empty run printed %q:\n%s", bad, text)
		}
	}
	if calls := r.ran(t, "state rm"); len(calls) != 0 {
		t.Errorf("state rm ran: %v", calls)
	}
	if got := r.applies(t); len(got) != 1 {
		t.Errorf("applies = %v, want the ordinary apply", got)
	}
}

// M-4: a label call that did not answer makes the run retire nothing, and the
// warning names the call. §3.1a's degradation is for the ordinary run; here the
// set drives state removals, and without the labels a live container of the
// repository that no job mounts is called KEPT -- and Kept is what Removals
// takes out of the state, so the container would silently lose Terraform's
// management while keeping its value and its labels. That is the false positive
// §3.1a forbids, so the run removes nothing, deletes nothing and confirms
// nothing, says so once, and goes on: one listing a permission denies is not a
// reason to stop the upgrade (the owner's ruling of 2026-12-01).
func TestInitRepoRetireSkipsAFailedLabelCall(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		fail       func(r *retireRig)
	}{
		{"the job list", "could not list the repository's Cloud Run jobs (run.jobs.list)", func(r *retireRig) { r.run.FailListWith = 403 }},
		{"the secrets list", "could not list the repository's secrets (secretmanager.secrets.list)", func(r *retireRig) { r.sm.FailListWith = 403 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRetireRig(t, retireOpts{protection: false, keptAsNote: true})
			tc.fail(r)
			// No typed confirmation is fed in: a run that reached the first
			// prompt would fail on EOF instead of carrying on.
			out, errOut, _ := executeStdin(t, "", "setup", "--repo")
			text := out + errOut
			for _, want := range []string{tc.want, "retires nothing this run"} {
				if !strings.Contains(text, want) {
					t.Errorf("the run does not say %q:\n%s", want, text)
				}
			}
			if strings.Contains(text, "will not run on a retirement set read without the labels") {
				t.Errorf("the run still refuses on a retirement set read without the labels:\n%s", text)
			}
			if calls := r.ran(t, "state rm"); len(calls) != 0 {
				t.Errorf("state rm ran: %v", calls)
			}
		})
	}
}

// The same two calls degrade loudly on the ordinary run, and the run goes on
// (design §3.1a, review round 3): discovery cannot union a container the
// configuration no longer computes back into the plan, and it says so rather
// than aborting the ordinary `fugaro update --repo` -- the same permission
// answers the retirement's own label call, which the run reports the same
// way. What is lost is the union, and the plan's own prevent_destroy refusal
// is what catches the consequence. The run is the reading one (--plan-only),
// for TestInitRepoUnreadableStateWarnsAndCarriesOn's reason: this rig's
// retirement set is not empty, so a terminal takes the retirement, and a
// retirement set read without the labels is refused.
func TestInitRepoRefusedSecretsListDegradesInsteadOfAborting(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: false})
	noTerminal(t)
	r.sm.FailListWith = 403
	out, errOut, err := executeStdin(t, "", "setup", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("a refused secrets.list stopped the run: exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	for _, want := range []string{
		"could not list the repository's secrets (secretmanager.secrets.list)",
		"cannot be adopted back into the plan",
		"orphaned resources cannot be checked",
		"gcloud secrets list --project " + initProject,
		"--plan-only: nothing applied",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the degradation does not say %q:\n%s", want, text)
		}
	}
	if got := r.ran(t, "plan"); len(got) == 0 {
		t.Errorf("the run stopped before the plan:\n%s", text)
	}
}

// The state removal is between the two confirmations, so only the first of
// them asks for it (review round 3): by the second the run has already
// reported the removal, and re-asking for a step it has taken reads as a
// consent prompt for something that has happened. The second names what
// remains -- the apply and the API deletes -- and the count of what left the
// state as the fact it is.
func TestInitRepoRetireSecondConfirmationIsPastTense(t *testing.T) {
	newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	var confirm []string
	for _, line := range strings.Split(out+errOut, "\n") {
		if strings.HasPrefix(line, "⚠ CONFIRM") {
			confirm = append(confirm, line)
		}
	}
	if len(confirm) != 2 {
		t.Fatalf("%d confirmations, want two:\n%s%s", len(confirm), out, errOut)
	}
	if !strings.Contains(confirm[0], "remove 2 from Terraform's state (destroying nothing), then apply") {
		t.Errorf("the pre-plan confirmation does not ask for the removal:\n%s", confirm[0])
	}
	if !strings.Contains(confirm[1], "already out of Terraform's state") {
		t.Errorf("the post-plan confirmation does not say the removal happened:\n%s", confirm[1])
	}
	if !strings.Contains(confirm[1], "what remains is the apply and the delete of 1 Cloud Run job") {
		t.Errorf("the post-plan confirmation does not name what remains:\n%s", confirm[1])
	}
	if strings.Contains(confirm[1], "remove 2") {
		t.Errorf("the post-plan confirmation re-asks for the removal:\n%s", confirm[1])
	}
}

// The gate refuses only on a deletion_protection the state actually carries
// (design §3.1, review round 3). Such a job is Protected all the same -- the
// removal set may not guess it unprotected -- so the run retires it like any
// other address of the set: the refusal that would have said "the state says
// deletion_protection = true" about an attribute the state does not carry is
// not read, and the job leaves the state and goes through the API.
func TestInitRepoRetireRefusalNeedsAValueTheStateCarried(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: false, jobNoProtection: true})
	out, errOut, err := executeStdin(t, "", "setup", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	text := out + errOut
	if strings.Contains(text, "that no apply can delete") {
		t.Errorf("a job whose state carries no deletion_protection was refused:\n%s", text)
	}
	if got := r.applies(t); len(got) != 1 {
		t.Errorf("applies = %v, want the run's one apply", got)
	}
	var removed []string
	for _, c := range r.ran(t, "state rm") {
		removed = append(removed, strings.Join(c, " "))
	}
	if !strings.Contains(strings.Join(removed, "\n"), retireJobAddr) {
		t.Errorf("the job did not leave the state: %v", removed)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want exactly %q", deletes, retireJobName)
	}
}

// The retirement flow is entered once, and only from planRepo's first call
// (design Task 5, review D3): the run calls planRepo twice whenever it built
// an image -- the second time to deploy the freshly built images -- and by
// then the state removal has run and the orphan is still alive in the cloud,
// so a second entry would re-prompt for a confirmed transition and could
// attempt the same delete twice. This run is the one with builds left (no
// --no-build), so it goes past the retirement; the steps the user sees ran
// once each.
// The whole flow runs once in a run that has builds left: without
// --no-build the run goes on past the retirement (plan, apply, deploy), and
// nothing the retirement does may be done twice. The rig's fake cannot carry
// the run far enough to build an image -- the billable build needs a real
// Cloud Build behind it -- so the once-only assertions are the user-visible
// ones: the summary, the two typed confirmations, one state removal per
// address and one API delete.
func TestInitRepoRetireRunsTheFlowOnce(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	text := out + errOut
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	if n := strings.Count(text, "⚠ This change retires"); n != 1 {
		t.Errorf("the retirement summary was printed %d times, want once:\n%s", n, text)
	}
	if n := strings.Count(text, "⚠ CONFIRM"); n != 2 {
		t.Errorf("%d confirmations, want the two typed ones:\n%s", n, text)
	}
	// state rm takes one address per call, so the assertion is that each
	// address was removed exactly once -- the same address twice is what a
	// second entry into the flow would look like.
	seen := map[string]int{}
	for _, c := range r.ran(t, "state rm") {
		for _, arg := range c {
			if strings.HasPrefix(arg, "module.") {
				seen[arg]++
			}
		}
	}
	if len(seen) != 2 || seen[retireKeptAddr] != 1 || seen[retireJobAddr] != 1 {
		t.Errorf("state removals = %v, want each of the container and the job once", seen)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Errorf("JobDeletes = %v, want exactly one delete of %s", deletes, retireJobName)
	}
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

// TestUpdateRecordsTheRetirementsItMade: the record of the last update is what
// the console's Project tab draws (F20, F21, D1484, D1485), and this is the
// whole of what the record must name: the derived addresses the managed project
// retired by itself, with the members the run's own rows carry -- and not the
// container that was kept, which was never a retirement.
func TestUpdateRecordsTheRetirementsItMade(t *testing.T) {
	r := newManagedRetireRig(t, retireOpts{protection: true, keptAsNote: true, member: true})
	out, errOut, err := executeStdin(t, "", "update")
	text := out + errOut
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 {
		t.Fatalf("the retirement did not run: JobDeletes = %v\n%s", deletes, text)
	}
	up := updateRecordFor(t, initProjectName)
	if want := []string{retireJobAddr, retireMemberAddr, retireSvcAddr}; !slices.Equal(slices.Sorted(slices.Values(recordedAddresses(up))), want) {
		t.Errorf("the record names %v, want %v", recordedAddresses(up), want)
	}
	if up.At.IsZero() {
		t.Error("the record carries no time")
	}
	// The rows are the run's own, not an address list: a row the console
	// draws a job from carries the job's name, its region and its protection.
	job := recordedRow(t, up, retireJobAddr)
	if job.Kind != "workflow job" || job.Job != retireJobName || job.Region != "us-east5" || !job.Protected {
		t.Errorf("the job's row is %+v, want its kind, name, region and protection", job)
	}
	if job.Cause == "" {
		t.Errorf("the job's row names no cause: %+v", job)
	}
	if member := recordedRow(t, up, retireMemberAddr); member.Kind != "secret accessor" || member.Protected {
		t.Errorf("the member's row is %+v, want the grant the plan's own delete takes away", member)
	}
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

// TestUpdateRecordsTheRunsInFlightItSaw: the other half of F20, and the number
// the console draws beside the retirement. It comes from the same read the
// policy publish's own refusal counts with (runsInFlight over the budget
// database's agents registry), and it is the count at the moment the retirement
// was settled.
func TestUpdateRecordsTheRunsInFlightItSaw(t *testing.T) {
	r := newManagedRetireRig(t, retireOpts{protection: true, keptAsNote: true, member: true})
	db := gcpfake.NewRTDB(t)
	r.appendConfig(t, "budget: { mode: observe, per_run_usd: 5, firebase_project: "+initProject+", rtdb_url: "+db.URL+" }\n")
	db.Set("agents", map[string]any{initProject: map[string]any{
		"run-1": map[string]any{"repo": "bitbucket/acme/sandbox"},
		"run-2": map[string]any{"repo": "bitbucket/acme/sandbox"},
	}})
	out, errOut, err := executeStdin(t, "", "update")
	text := out + errOut
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	up := updateRecordFor(t, initProjectName)
	if up.RunsInFlight == nil || *up.RunsInFlight != 2 {
		t.Errorf("runs_in_flight = %v, want the 2 runs the registry held", up.RunsInFlight)
	}
}

// TestTheUpdateRecordIsTheLastRunsAndNotAMerge: the record is the LAST update's
// set, not a log of every update's. A second update that retires nothing
// replaces the first's rows with an empty set -- what the console draws is what
// the last update did, and an append-only file would draw the first update's
// retirement as the last one's for the rest of the installation's life.
func TestTheUpdateRecordIsTheLastRunsAndNotAMerge(t *testing.T) {
	r := newManagedRetireRig(t, retireOpts{protection: true, keptAsNote: true, member: true})
	// The first update writes the checkout's gcp_project: line — a managed
	// project's own terminal is asked nothing for it (the owner's ruling of
	// 2026-11-06) — so the second update's images stage resolves a project
	// layer for the checkout, and this rig's local config carries no
	// bucket_url: to answer with. The layer is not what this test is about:
	// the empty file:// bucket answers "no layer" and keeps the read local
	// (noProjectLayerBucket; TestMain panics a real gs:// one).
	noProjectLayerBucket(t)
	out, errOut, err := executeStdin(t, "", "update")
	text := out + errOut
	if err != nil {
		t.Fatalf("the first update: exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	first := updateRecordFor(t, initProjectName)
	if len(first.Retire) != 3 {
		t.Fatalf("the first update recorded %v, want the 3 derived addresses", recordedAddresses(first))
	}
	// The state and the plan the first update left: the addresses it retired
	// are gone from the state (its plan deleted them, its state removal took
	// the protected job's out), the container that was kept is out of it too,
	// and nothing deletes anything any more. The rig's terraform is scripted
	// and does not write that state back, so the second update is given the
	// world the first one's work would have left.
	r.script["show -json@repo"] = map[string]any{"stdout": retireStateDoc(t, retireOpts{stateEmpty: true, keptAsNote: true})}
	after := []planChange{retireChange(retireRegistryAddr, "google_artifact_registry_repository", "create")}
	b, merr := json.Marshal(map[string]any{"format_version": "1.2", "resource_changes": after})
	if merr != nil {
		t.Fatal(merr)
	}
	r.script["show@repo"] = map[string]any{"stdout": string(b)}
	r.save(t)
	// And the line the first update wrote is on the default branch by now: its
	// own message tells the owner to commit it like any change, and the
	// repository stage reads the working tree against that branch, so an
	// uncommitted line would be the second update's own needs-you rather than
	// the record this test is about.
	commit(t, ".", "the gcp_project line fugaro update wrote")
	fetched(t, ".")
	out, errOut, err = executeStdin(t, "", "update")
	text = out + errOut
	if err != nil {
		t.Fatalf("the second update: exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	last := updateRecordFor(t, initProjectName)
	if len(last.Retire) != 0 {
		t.Errorf("the second update's record still names %v, want the first update's set replaced", recordedAddresses(last))
	}
	if last.At.Before(first.At) {
		t.Errorf("the record's time went backwards: %s then %s", first.At, last.At)
	}
}

// TestAnUpdateThatCouldNotLookDoesNotRecordNothing: an empty retirement set is
// recorded -- as "the last update retired nothing" -- only when the read
// proved it. A state that could not be read, or a label call that did not
// answer, comes back with the same empty set; design §3.1a keeps "nothing to
// retire" and "could not look" apart, and the record is where confusing them
// costs something: what it writes replaces the previous update's rows, and
// those rows are kept nowhere else. So an update that could not look leaves
// the record exactly as it found it, and says so in the run.
func TestAnUpdateThatCouldNotLookDoesNotRecordNothing(t *testing.T) {
	cases := []struct {
		name string
		// said is the warning the run has to have printed: the sentence it
		// says instead of "nothing to retire".
		said string
		o    retireOpts
		// refused makes the cloud's jobs.list answer a permission error,
		// which is the other way a read comes back incomplete.
		refused bool
	}{
		{
			name: "the state could not be read",
			said: "Failed to load state",
			o:    retireOpts{protection: true, stateUnreadable: true, noOrphanJob: true},
		},
		{
			name:    "a label call did not answer",
			said:    "could not list",
			o:       retireOpts{protection: true, stateEmpty: true, keptAsNote: true},
			refused: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRetireRig(t, tc.o)
			previous := recordPreviousUpdate(t)
			// A plan that deletes nothing: what this test is about is the set
			// the run could not read, not what a plan does with one.
			b, err := json.Marshal(map[string]any{"format_version": "1.2", "resource_changes": []planChange{
				retireChange(retireRegistryAddr, "google_artifact_registry_repository", "create")}})
			if err != nil {
				t.Fatal(err)
			}
			r.script["show@repo"] = map[string]any{"stdout": string(b)}
			if tc.refused {
				r.run.FailListWith = http.StatusForbidden
			}
			r.save(t)
			out, errOut, err := executeStdin(t, "aurora\n", "update", "--repo")
			text := out + errOut
			// A state that cannot be read stops a run that retires (UO4a). A
			// label call that did not answer does not: the run retires nothing,
			// says so, and the upgrade goes on. Either way it names what it
			// could not read and leaves the record as it was.
			if tc.refused && err != nil {
				t.Fatalf("a refused label call stopped the update: exit %d, err %v\n%s", ExitCode(err), err, text)
			}
			if !tc.refused && err == nil {
				t.Fatalf("an update that could not read the state succeeded:\n%s", text)
			}
			if err != nil {
				text += err.Error()
			}
			if !strings.Contains(text, tc.said) {
				t.Errorf("the run did not say it could not look (%q):\n%s", tc.said, text)
			}
			after := updateRecordFor(t, initProjectName)
			if !slices.Equal(recordedAddresses(after), recordedAddresses(previous)) || !after.At.Equal(previous.At) {
				t.Errorf("an update that could not look replaced the record: %+v, want the previous update's %+v", after, previous)
			}
		})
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

// TestAnUpdateThatStoppedAfterTheReadKeepsTheRecordsRows: an empty set is
// recorded where the run's own plan is through and nowhere else, so an update
// that stops after reading it -- a plan that aborted on prevent_destroy, a
// confirmation the user did not give, an apply that failed -- leaves the
// previous update's rows where they are. Each of these runs read the same empty
// set, and none of them settled anything: writing "the last update retired
// nothing" for them would say the last update finished, and would delete the
// only copy of the rows it did retire.
func TestAnUpdateThatStoppedAfterTheReadKeepsTheRecordsRows(t *testing.T) {
	// Read before any rig: the rig's checkout is a chdir, and this is a path
	// into the package's own testdata.
	aborted := fixture(t, "prevent_destroy_wrapped.txt")
	cases := []struct {
		name string
		// args and stdin are the run: one that asks for the delete and is not
		// confirmed, one that is confirmed, one whose plan never gets that far.
		args  []string
		stdin string
		// noTTY is the run nobody can answer: the rig's own terminal would
		// otherwise be the confirmation itself (T7).
		noTTY bool
		stop  func(r *retireRig)
	}{
		{
			name: "the plan aborted on prevent_destroy",
			args: []string{"update", "--repo"},
			stop: func(r *retireRig) {
				r.script["plan"] = map[string]any{"exit": 1, "stderr": aborted}
			},
		},
		{
			name: "the confirmation was not given",
			// A run with no terminal cannot confirm the apply at all (T7: a
			// person at one is the whole answer, with nothing typed), so it
			// stops there.
			args:  []string{"update", "--repo"},
			noTTY: true,
		},
		{
			name: "the apply failed",
			args: []string{"update", "--repo"},
			stop: func(r *retireRig) {
				r.script["apply"] = map[string]any{"exit": 1, "stderr": "Error: quota exceeded"}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The state is empty and the cloud holds no orphan, so the run
			// reads an empty retirement set the labels answered for: this is
			// about where that set may be written, not about reading it.
			r := newRetireRig(t, retireOpts{protection: true, stateEmpty: true, keptAsNote: true, noOrphanJob: true})
			if tc.noTTY {
				noTerminal(t)
			}
			previous := recordPreviousUpdate(t)
			if tc.stop != nil {
				tc.stop(r)
				r.save(t)
			}
			out, errOut, err := executeStdin(t, tc.stdin, tc.args...)
			text := out + errOut
			if err == nil {
				t.Fatalf("the update finished where it had to stop:\n%s", text)
			}
			after := updateRecordFor(t, initProjectName)
			if !slices.Equal(recordedAddresses(after), recordedAddresses(previous)) || !after.At.Equal(previous.At) {
				t.Errorf("an update that stopped after the read replaced the record: %+v, want the previous update's %+v", after, previous)
			}
		})
	}
}

// TestAnUpdateWithNothingToRetireRecordsItWhenItsPlanIsThrough: the other half
// of the same rule. A run that read nothing to retire and then found its plan
// changed nothing has finished -- there was no apply to wait for -- and the
// record says so: "the last update retired nothing" replaces the previous
// update's rows, so the screen does not draw them as the last one's for the
// rest of the installation's life.
func TestAnUpdateWithNothingToRetireRecordsItWhenItsPlanIsThrough(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true, stateEmpty: true, keptAsNote: true, noOrphanJob: true, planClean: true})
	previous := recordPreviousUpdate(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update", "--repo")
	text := out + errOut
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	if got := r.applies(t); len(got) != 0 {
		t.Fatalf("a plan with no changes applied: %v", got)
	}
	if !strings.Contains(text, "No changes") {
		t.Errorf("the run did not read its plan as unchanged:\n%s", text)
	}
	after := updateRecordFor(t, initProjectName)
	if len(after.Retire) != 0 {
		t.Errorf("the record still names %v, want the empty set this update settled", recordedAddresses(after))
	}
	if !after.At.After(previous.At) {
		t.Errorf("the record's time did not move: %s, want after %s", after.At, previous.At)
	}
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

// TestUpdateRecordNamesWhatTheRetireDoorTookAway: `--retire` is the explicit
// door of the same flow the managed project runs by itself, and the run that
// made it is an update like any other, so its set is the record's. This is one
// of the four sites recordUpdate is called from, and the one a regression
// would silently lose.
func TestUpdateRecordNamesWhatTheRetireDoorTookAway(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "update", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 || deletes[0] != retireJobName {
		t.Fatalf("the retirement did not run: JobDeletes = %v", deletes)
	}
	up := updateRecordFor(t, initProjectName)
	if !slices.Contains(recordedAddresses(up), retireJobAddr) {
		t.Errorf("the record names %v, want the job --retire took out of the state", recordedAddresses(up))
	}
}

// TestUpdateRecordNamesWhatTheOrdinaryPlanRetired: the third way a set goes
// away, and the second site a regression would lose -- a set the run left to
// the ordinary plan, whose apply is what deletes it. The addresses the plan
// deletes are the unprotected ones (the job's state says
// deletion_protection = false here), and the container beside them is not:
// what a reader has to be able to tell apart is the rows' Protected member.
func TestUpdateRecordNamesWhatTheOrdinaryPlanRetired(t *testing.T) {
	r := newRetireRig(t, retireOpts{protection: false})
	out, errOut, err := executeStdin(t, "", "update", "--repo")
	if err != nil {
		t.Fatalf("exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	if got := r.applies(t); len(got) != 1 {
		t.Fatalf("applies = %v, want the ordinary apply", got)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 0 {
		t.Errorf("the ordinary path deleted a job: %v", deletes)
	}
	up := updateRecordFor(t, initProjectName)
	svc := recordedRow(t, up, retireSvcAddr)
	if svc.Protected {
		t.Errorf("the service account's row is %+v, want the plan's own unprotected delete", svc)
	}
	if job := recordedRow(t, up, retireJobAddr); job.Protected || job.Job != retireJobName {
		t.Errorf("the job's row is %+v, want the job the lowered state lets the plan delete", job)
	}
	if kept := recordedRow(t, up, retireKeptAddr); !kept.Protected || kept.Kept == "" {
		t.Errorf("the container's row is %+v, want a container the apply does not delete", kept)
	}
}

// TestTheUpdateRecordIsTheUpdatesAndNotTheOnboardings: the record is the last
// update's, and the door guard in recordUpdate is what keeps the same flow from
// writing itself there twice over. `setup --repo --retire` onboards a
// repository: it removes the same addresses from the state and deletes the same
// job -- everything the record is about -- and it must leave the record alone,
// because a first onboarding is not the project's last update. `--plan-only` is
// the same non-write for the update door itself: it prints the summary and
// applies nothing, so there is nothing to record.
func TestTheUpdateRecordIsTheUpdatesAndNotTheOnboardings(t *testing.T) {
	setup := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err := executeStdin(t, "aurora\naurora\n", "setup", "--repo")
	if err != nil {
		t.Fatalf("setup: exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	if deletes := setup.run.JobDeletes(); len(deletes) != 1 {
		t.Fatalf("setup's retirement did not run: JobDeletes = %v", deletes)
	}
	noUpdateRecorded(t, "fugaro setup --repo --retire")

	planned := newRetireRig(t, retireOpts{protection: true})
	out, errOut, err = executeStdin(t, "", "update", "--repo", "--plan-only")
	if err != nil {
		t.Fatalf("update --plan-only: exit %d, err %v\n%s%s", ExitCode(err), err, out, errOut)
	}
	if got := planned.applies(t); len(got) != 0 {
		t.Fatalf("--plan-only applied: %v", got)
	}
	noUpdateRecorded(t, "fugaro update --repo --plan-only")
}

// TestUpdateRecordInAnUnwritableStateDirectoryIsReported: the record is the
// console's and the upgrade is the user's, so a state directory that cannot be
// written does not fail the update (CLAUDE.md's HARD RULE: `fugaro update` is
// the whole upgrade and it works) -- and it is not silent either, the way
// recordCheckout's own failure is: nothing writes this record again until the
// next update, so the run the user can still fix it in is this one.
func TestUpdateRecordInAnUnwritableStateDirectoryIsReported(t *testing.T) {
	r := newManagedRetireRig(t, retireOpts{protection: true, keptAsNote: true, member: true})
	// The state directory is a regular file: every writer of it fails, and
	// nothing else the run does is touched by it.
	state := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, localcfg.CheckoutsDir), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := executeStdin(t, "", "update")
	text := out + errOut
	if err != nil {
		t.Fatalf("the update did not get past the retirement: exit %d, err %v\n%s", ExitCode(err), err, text)
	}
	if !strings.Contains(text, "was not recorded") {
		t.Errorf("the update did not say the record could not be written:\n%s", text)
	}
	if deletes := r.run.JobDeletes(); len(deletes) != 1 {
		t.Errorf("the retirement did not run: JobDeletes = %v", deletes)
	}
	if _, err := localcfg.LoadUpdateRecord(os.Getenv); err == nil {
		t.Error("a record was read out of a state directory that is a file")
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
