package cli

//fugaro:labels backends

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The second half of enabling the Batch backend: `fugaro backends use
// cloud-batch`, the one command that writes `backend:` (the design's §4.4 and
// Task 8 step 3; backends.go). The provisioning writes the block and DOES NOT
// select -- every launch of the installation moves onto VMs -- so the selection
// is here, behind two fences that are the whole point of the command: the block
// has to be there, and doctor's Batch checks have to pass.
//
// The rig is the doctor rig: the same fakes, the same config, and the same
// batchProvisioned / batchProvisionedWithout worlds the checks' own tests are
// built from, so a fence tested here is the fence doctor reads and not a second
// derivation of it.

// useBackend runs the command the way the owner does: aimed at the rig's own
// config file, so the project the write lands in is the one the fakes describe.
func useBackend(t *testing.T, r *doctorRig, name string) (string, error) {
	t.Helper()
	out, _, err := execute(t, "backends", "use", name, "--config", r.cfgPath)
	return out, err
}

// selectedBackend is the backend the rig's config selects, through the config's
// own parser: an unreadable file is a failure here rather than a value.
func selectedBackend(t *testing.T, r *doctorRig) string {
	t.Helper()
	lc, err := localcfg.Parse([]byte(readFileString(t, r.cfgPath)))
	if err != nil {
		t.Fatalf("%s does not read back: %v", r.cfgPath, err)
	}
	return lc.Backend()
}

// TestBackendsUseRefusesAnInstallationWithNoBlock: the first fence. A config
// with no batch block is one nothing on the machine knows a run's VM shape
// from, so the selection is refused whatever doctor says -- doctor is silent
// about a block that is not there, and that silence is not a pass.
func TestBackendsUseRefusesAnInstallationWithNoBlock(t *testing.T) {
	r := newDoctorRig(t)
	before := readFileString(t, r.cfgPath)
	out, err := useBackend(t, r, backend.CloudBatch)
	if err == nil {
		t.Fatalf("an installation with no batch block selected the backend:\n%s", out)
	}
	if !strings.Contains(err.Error(), "carries no batch block") || !strings.Contains(err.Error(), "fugaro setup --provision-batch") {
		t.Errorf("the refusal does not name the provisioning that writes the block: %v", err)
	}
	if after := readFileString(t, r.cfgPath); after != before {
		t.Errorf("the refused selection wrote the file:\n%s", after)
	}
}

// TestBackendsUseRefusesAnInstallationDoctorRefuses: the second fence. The
// block is there and one of the checks it needs is not -- the network -- so the selection is refused, in doctor's own words with
// doctor's own fix, and nothing is written. (The check's own test is what says
// it is reported; here it is the GATE that is asserted, and the case is one
// check rather than a dozen so the assertion is about the gate and not about
// every check's text.)
func TestBackendsUseRefusesAnInstallationDoctorRefuses(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	batchProvisionedWithout(t, r, f, batchStepNetwork)
	r.withBatch(t, f, batchLists)
	before := readFileString(t, r.cfgPath)
	out, err := useBackend(t, r, backend.CloudBatch)
	if err == nil {
		t.Fatalf("an installation that fails a Batch check selected the backend:\n%s", out)
	}
	if !strings.Contains(err.Error(), "batch-network") || !strings.Contains(err.Error(), "fugaro doctor") {
		t.Errorf("the refusal does not name the failing check and the command that reports them all: %v", err)
	}
	if after := readFileString(t, r.cfgPath); after != before {
		t.Errorf("the refused selection wrote the file:\n%s", after)
	}
}

// TestBackendsUseSelectsAProvisionedBackend: the whole point -- a provisioned
// installation, every check passing, and the one key is written. The widening
// is printed (this moves every launch onto VMs), the config's own comments and
// every other byte survive the write (yamledit, not a re-marshal), and the
// installation really runs on the backend afterwards.
func TestBackendsUseSelectsAProvisionedBackend(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	batchProvisioned(t, r, f)
	// A comment in the owner's own file: the write is one key, so it is still
	// there afterwards -- which is what a hand edit of the same file would not
	// promise.
	r.withBatch(t, f, batchLists)
	data := readFileString(t, r.cfgPath) + "# the VMs the reaper sweeps\n"
	if err := os.WriteFile(r.cfgPath, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := selectedBackend(t, r); got != backend.CloudBatch {
		t.Fatalf("the config selects %q, want %q:\n%s", got, backend.CloudBatch, readFileString(t, r.cfgPath))
	}
	after := readFileString(t, r.cfgPath)
	if !strings.Contains(after, "# the VMs the reaper sweeps") {
		t.Errorf("the write dropped a comment from the config:\n%s", after)
	}
	if !strings.Contains(after, "batch:\n") {
		t.Errorf("the write dropped the batch block:\n%s", after)
	}
	for _, want := range []string{
		// The widening, in the terms the refusal carries for a coding agent.
		"Docker daemon",
		"one VM per run",
		// And where every run goes from now on, with the direction back.
		"launched on Cloud Batch from now on",
		"fugaro backends use " + backend.CloudRun,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the write does not say %q:\n%s", want, out)
		}
	}
}

// TestBackendsUseIsRefusedInACodingAgentsSession: the selection is a widening
// -- a run's job gets a VM with a Docker daemon on it -- so no coding agent's
// session writes it, whatever the checks said. The block and the checks are the
// passing ones, so what this asserts is the fence and not the gate.
func TestBackendsUseIsRefusedInACodingAgentsSession(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	batchProvisioned(t, r, f)
	r.withBatch(t, f, batchLists)
	before := readFileString(t, r.cfgPath)
	agentSession(t)
	out, err := useBackend(t, r, backend.CloudBatch)
	if err == nil {
		t.Fatalf("a coding agent's session selected the backend:\n%s", out)
	}
	if !strings.Contains(err.Error(), "coding agent's session") || !strings.Contains(err.Error(), "fugaro backends use "+backend.CloudBatch) {
		t.Errorf("the refusal does not name the fence and the command the owner runs: %v", err)
	}
	if after := readFileString(t, r.cfgPath); after != before {
		t.Errorf("the refused selection wrote the file:\n%s", after)
	}
}

// TestBackendsUseCloudRunNeedsNothing: the direction back is never fenced --
// Cloud Run is the default and needs no block and no check -- so an
// installation mid-provisioning can always return to it. The name a config that
// already selects it carries is not written again either.
func TestBackendsUseCloudRunNeedsNothing(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	// A config that selects cloud-batch with no provisioning behind it at all:
	// the state the fence above refuses to CREATE, and the one this command
	// has to be able to leave.
	r.withBatchSelected(t, f, batchBlock, batchLists)
	out, err := useBackend(t, r, backend.CloudRun)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := selectedBackend(t, r); got != backend.CloudRun {
		t.Fatalf("the config selects %q, want %q:\n%s", got, backend.CloudRun, readFileString(t, r.cfgPath))
	}
	if !strings.Contains(out, "moves it back to Cloud Batch") {
		t.Errorf("the direction back is not named:\n%s", out)
	}
	// The same selection again: nothing is written, and the file is untouched.
	again := readFileString(t, r.cfgPath)
	out, err = useBackend(t, r, backend.CloudRun)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "already runs on "+backend.CloudRun) {
		t.Errorf("a selection the config already makes is not reported as unchanged:\n%s", out)
	}
	if after := readFileString(t, r.cfgPath); after != again {
		t.Errorf("the redundant selection rewrote the file:\n%s", after)
	}
}

// asOperator makes the rig's caller an operator of its installation: selecting
// the backend is the installation OPTING IN when an operator makes the
// selection (R2, D3110), and both halves of that are the config's -- the
// identity the command reads for who is asking (localcfg.Me, the user: key) and
// the operator list it is placed on (terraform.launchers, which the config
// parses into lc.Terraform.Operators). The member written is the launcher the
// fakes' IAM grant is built from (batchLauncher), so the world's lists and its
// policy agree about who operates.
func asOperator(t *testing.T, r *doctorRig) {
	t.Helper()
	const caller = "user: someone@example.com\n"
	if !strings.Contains(r.cfg, caller) {
		t.Fatalf("the rig's config no longer carries the caller this helper rewrites:\n%s", r.cfg)
	}
	member := strings.TrimPrefix(batchLauncher, "user:")
	r.cfg = strings.Replace(r.cfg, caller, "user: "+member+"\n", 1)
}

// TestBackendsUseSelectsWhenOnlyTheLinkGrantIsMissing: R14's whole point. The
// one thing missing is the credentials service account's read on the
// installation's Batch jobs -- a grant the compute root `fugaro update` applies,
// which the selection is what starts (F32) -- so the selection is NOT refused
// for it, and the config really selects the backend afterwards. (BR7's check
// carries the mark the gate reads; TestDoctorNamesTheUpdateWhereTheLinkGrantIs
// Missing is where the mark is asserted.)
func TestBackendsUseSelectsWhenOnlyTheLinkGrantIsMissing(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	batchProvisioned(t, r, f)
	// The role exists and nothing is bound to it: the root has not been fed the
	// credentials service account yet.
	r.crm.SetPolicy("proj-1234", batchProvisionedPolicyWithoutLink()...)
	r.withBatch(t, f, batchLists)
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("an installation whose only failing check is the one the update fixes refused the selection: %v\n%s", err, out)
	}
	if got := selectedBackend(t, r); got != backend.CloudBatch {
		t.Fatalf("the config selects %q, want %q:\n%s", got, backend.CloudBatch, readFileString(t, r.cfgPath))
	}
}

// TestBackendsUseSelectsOnASharedJobsInstallationBeforeTheApply: the state F32
// found, and the plan's red step. On an installation whose repositories run on
// the project's shared jobs, the run accounts' two roles and their `actAs` are
// the root's own work and pass only after the apply the selection is meant to
// trigger -- so a gate that waited for them would refuse the only command that
// can start that apply. What is NOT the root's work is here: the launchers'
// conditioned grant is an operator's (doctorBatchLauncherIAM fails in this
// world and is deliberately unmarked), so what is left failing is the accounts'
// grants and the link alone.
func TestBackendsUseSelectsOnASharedJobsInstallationBeforeTheApply(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	batchProvisionedWithout(t, r, f, batchStepPolicy, batchStepActAs, batchStepLink)
	r.crm.SetPolicy("proj-1234", batchListerPolicy(batchLauncher))
	r.withBatch(t, f, batchLists)
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("an installation with no apply behind it yet refused the selection: %v\n%s", err, out)
	}
	if got := selectedBackend(t, r); got != backend.CloudBatch {
		t.Fatalf("the config selects %q, want %q:\n%s", got, backend.CloudBatch, readFileString(t, r.cfgPath))
	}
}

// TestAnOperatorsSelectionPublishesTheOptIn: an operator's selection IS the
// installation opting in (R2, D3110). The block is the one `fugaro setup
// --provision-batch` writes on a machine that never chose Batch -- the fact
// absent, which is a state of its own -- and the selection writes `in` into it
// and publishes it, so every machine of the installation reads the fact off the
// runs bucket (R3, R15). The gate reads the same write: the fact is part of the
// config this command leaves behind, so the fact's own check passes for the
// selection that writes it.
func TestAnOperatorsSelectionPublishesTheOptIn(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	dir := sharedRuns(t)
	asOperator(t, r)
	batchProvisioned(t, r, f)
	r.withBatchBlock(t, f, batchBlockWithoutOptIn, batchLists+"bucket_url: file://"+dir+"\n")
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("an operator's selection was refused: %v\n%s", err, out)
	}
	if got := selectedBackend(t, r); got != backend.CloudBatch {
		t.Fatalf("the config selects %q, want %q:\n%s", got, backend.CloudBatch, readFileString(t, r.cfgPath))
	}
	if got := localOptIn(t, r.cfgPath); got != localcfg.BatchOptInOn {
		t.Errorf("the operator's selection left this machine's own block with the fact %q, want %q:\n%s", got, localcfg.BatchOptInOn, readFileString(t, r.cfgPath))
	}
	if got := publishedOptIn(t, dir); got != localcfg.BatchOptInOn {
		t.Errorf("the published block carries the opt-in fact %q, want %q: an operator's selection is what opts the whole installation in (R2)", got, localcfg.BatchOptInOn)
	}
}

// After an opt-out the config still selects cloud-batch, and selecting it again
// is the fix the opt-out names: it writes and publishes the opt-in (#7856).
func TestSelectingCloudBatchAfterAnOptOutOptsInAgain(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	dir := sharedRuns(t)
	asOperator(t, r)
	batchProvisioned(t, r, f)
	r.withBatchBlock(t, f, batchBlockWithoutOptIn+"  opt_in: withdrawn\n", batchLists+"backend: cloud-batch\nbucket_url: file://"+dir+"\n")
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if local, pub := localOptIn(t, r.cfgPath), publishedOptIn(t, dir); local != localcfg.BatchOptInOn || pub != localcfg.BatchOptInOn {
		t.Errorf("opt-in is %q here and %q published, want both %q\n%s", local, pub, localcfg.BatchOptInOn, out)
	}
	if out, err = useBackend(t, r, backend.CloudBatch); err != nil || !strings.Contains(out, "is unchanged") {
		t.Errorf("a second selection = %v, %q, want nothing to do", err, out)
	}
}

// TestANonOperatorsSelectionDoesNotOptIn: only an operator can opt an
// installation in, and a person who is not one can still select the backend on
// their own machine (R2). Nothing about the installation moves: the fact is not
// written into their file, nothing is published, and the line they read says
// whose step the opt-in is. Their launches are refused until an operator has
// opted in and updated, which is the state the command leaves and describes.
func TestANonOperatorsSelectionDoesNotOptIn(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	dir := sharedRuns(t)
	batchProvisioned(t, r, f)
	// The rig's own caller (someone@example.com) is on no operator list: the
	// launcher list the fakes grant is batchLauncher's.
	r.withBatchBlock(t, f, batchBlockWithoutOptIn, batchLists+"bucket_url: file://"+dir+"\n")
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("a person who is not an operator could not select the backend locally: %v\n%s", err, out)
	}
	if got := selectedBackend(t, r); got != backend.CloudBatch {
		t.Fatalf("the config selects %q, want %q:\n%s", got, backend.CloudBatch, readFileString(t, r.cfgPath))
	}
	if got := localOptIn(t, r.cfgPath); got != "" {
		t.Errorf("a selection by a person who is not an operator wrote the opt-in fact into their own block: %q", got)
	}
	if _, err := os.Stat(sharedObjectPath(dir)); err == nil {
		t.Errorf("a selection by a person who is not an operator published the shared config:\n%s", readFileString(t, sharedObjectPath(dir)))
	}
	if !strings.Contains(out, "an operator must opt the installation in") {
		t.Errorf("the line does not say whose step the opt-in is:\n%s", out)
	}
}

// TestBackendsUseNamesTheUpdateAsTheNextStep: the selection that leaves work
// behind says what the work is. An operator has opted the installation in and
// the root the update applies is what has not run (R14's checks are the ones
// failing), so the command ends with one line naming `fugaro update` as the
// next step and the refusal a launch meets until it has run (R2). One line and
// no more: this is what a person reads after the diff, and a paragraph there is
// the wall the refusal's `shown = 3` exists to avoid.
func TestBackendsUseNamesTheUpdateAsTheNextStep(t *testing.T) {
	r, f := newDoctorRig(t), newBatchFakes(t)
	asOperator(t, r)
	batchProvisioned(t, r, f)
	r.crm.SetPolicy("proj-1234", batchProvisionedPolicyWithoutLink()...)
	r.withBatch(t, f, batchLists)
	out, err := useBackend(t, r, backend.CloudBatch)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := strings.Count(out, "fugaro update"); n != 1 {
		t.Errorf("the selection names fugaro update %d times, want exactly one line:\n%s", n, out)
	}
	for _, want := range []string{
		"fugaro update is the next step",
		"every launch is refused until it has run",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the next-step line does not say %q:\n%s", want, out)
		}
	}
}

// TestNoSelectionFailureMentionsAKey: the block's key fact left the block with
// the carrier it belonged to (R21, BR23), and the refusal about a local key
// fact that differed from the published one went with it (R13, dropped): no
// failure of this command is about a key. Every world the gate can refuse in is
// walked -- each Batch step missing on its own, and the block itself absent --
// because the refusal carries doctor's own sentences, so a check whose text
// named a key would be a sentence an operator reads.
func TestNoSelectionFailureMentionsAKey(t *testing.T) {
	worlds := []string{""}
	for _, s := range batchSteps() {
		worlds = append(worlds, s.name)
	}
	for _, missing := range worlds {
		name := "without " + missing
		if missing == "" {
			name = "with no batch block at all"
		}
		t.Run(name, func(t *testing.T) {
			r, f := newDoctorRig(t), newBatchFakes(t)
			if missing != "" {
				batchProvisionedWithout(t, r, f, missing)
				r.withBatch(t, f, batchLists)
			}
			out, _, err := execute(t, "backends", "use", backend.CloudBatch, "--config", r.cfgPath)
			msg := out
			if err != nil {
				msg = err.Error()
			}
			// The phrases, not the bare word: a temp path carries this test's
			// own name, and a check on "key" alone would fail on it.
			for _, names := range []string{"key fact", "key_fact", "seal_key", "seal key", "kms key", "key version", "the key"} {
				if strings.Contains(strings.ToLower(msg), names) {
					t.Errorf("the selection failure names %q, and the block carries no key fact to differ over (BR23, R13): %s", names, msg)
				}
			}
		})
	}
}

// TestBackendsUseRefusesANameThatIsNotABackend: the argument is held to the two
// names the seam defines, so a typo is refused here rather than written into the
// config for the next launch to refuse.
func TestBackendsUseRefusesANameThatIsNotABackend(t *testing.T) {
	r := newDoctorRig(t)
	before := readFileString(t, r.cfgPath)
	out, err := useBackend(t, r, "cloud-batch ")
	if err == nil {
		t.Fatalf("a name that is not a backend was accepted:\n%s", out)
	}
	if !strings.Contains(err.Error(), "fugaro backends ls") {
		t.Errorf("the refusal does not name the command that lists them: %v", err)
	}
	if after := readFileString(t, r.cfgPath); after != before {
		t.Errorf("the refused name wrote the file:\n%s", after)
	}
}
