package cli

//fugaro:labels update

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// staleBatchMachine publishes the project config this machine holds, and then
// another operator's over it, which says optIn of Batch ("" is no fact at all).
func staleBatchMachine(t *testing.T, r *initRig, optIn string) {
	t.Helper()
	p := publishedRig(t, r)
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	line := "opt_in: " + lc.Batch.OptIn
	if !strings.Contains(string(p.projectBytes), line) {
		t.Fatalf("the published config holds no %q:\n%s", line, p.projectBytes)
	}
	next := ""
	if optIn != "" {
		next = "opt_in: " + optIn
	}
	p.moveProject(t, []byte(strings.Replace(string(p.projectBytes), line, next, 1)))
}

func publishedRig(t *testing.T, r *initRig) *pinRig {
	t.Helper()
	name := "fugaro-runs-" + initProject
	b := r.gcs.Bucket(t, name)
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, name), nil }
	t.Cleanup(func() { sharedBucketOpener = old })
	p := &pinRig{initRig: r, bucket: b}
	// The rig's budget block names a fake database, which no published config may.
	var err error
	if p.projectBytes, _, err = withoutTopLevel(p.ourProjectDocument(t), func(k string) bool { return k == "budget" }); err != nil {
		t.Fatal(err)
	}
	lc, _ := localcfg.Load(r.cfg)
	if err := checkProjectDocument(p.projectBytes, SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: name, ImageSource: lc.ImageSource}); err != nil {
		t.Fatalf("the rig publishes an invalid document: %v\n%s", err, p.projectBytes)
	}
	if p.projectGen, err = b.Create(context.Background(), infra.ProjectConfigObject, p.projectBytes, "application/yaml"); err != nil {
		t.Fatal(err)
	}
	p.appendConfig(t, "project_config_generation: "+strconv.FormatInt(p.projectGen, 10)+"\n")
	return p
}

// batchSwitchRig is an installation with the credentials service deployed, its
// Batch switch recorded as on, and this machine's own copy of the opt-in.
func batchSwitchRig(t *testing.T, local string, on bool) *imagesRig {
	t.Helper()
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRef())...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.2"))
	if on {
		block := credentialsServiceEntry(t, r)
		block["batch_on"] = true
		writeCredentialsBlock(t, r, block)
	}
	r.appendConfig(t, strings.Replace(batchBlock, "opt_in: in", "opt_in: "+local, 1))
	return r
}

func TestTheServiceSwitchFollowsThePublishedOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, local, published string
		recorded, want         bool
	}{
		{"withdrawn by another operator", localcfg.BatchOptInOn, localcfg.BatchOptInWithdrawn, false, false},
		{"withdrawn, with the switch still recorded", localcfg.BatchOptInOn, localcfg.BatchOptInWithdrawn, true, false},
		{"opted in by another operator", localcfg.BatchOptInWithdrawn, localcfg.BatchOptInOn, true, true},
		{"no fact published any more", localcfg.BatchOptInOn, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := batchSwitchRig(t, tc.local, tc.recorded)
			staleBatchMachine(t, r.initRig, tc.published)
			if out, errOut, err := executeStdin(t, "", "update"); err != nil {
				t.Fatalf("the update: %v\n%s", err, out+errOut)
			}
			if got := credentialsServiceEntry(t, r)["batch_on"] == true; got != tc.want {
				t.Errorf("this machine says %s, the published config %q: the service's switch is %v, want %v", tc.local, tc.published, got, tc.want)
			}
		})
	}
}

func TestTheComputeGrantsFollowThePublishedOptIn(t *testing.T) {
	for _, tc := range []struct {
		local, published string
		skip             bool
	}{
		{localcfg.BatchOptInOn, localcfg.BatchOptInWithdrawn, true},
		{localcfg.BatchOptInWithdrawn, localcfg.BatchOptInOn, false},
	} {
		t.Run(tc.published, func(t *testing.T) {
			r := updateBatchRigFacts(t, tc.local)
			computeProvisioned(t, r)
			buildBudgetForRig(t, r)
			prev := openRecordBucket
			openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "mem://") }
			t.Cleanup(func() { openRecordBucket = prev })
			computePlans(t, r, launcherGrantChange(updateBatchOperator))
			fakeTerminal(t)
			staleBatchMachine(t, r, tc.published)
			if out, errOut, err := executeStdin(t, "", "update"); err != nil {
				t.Fatalf("the update: %v\n%s", err, out+errOut)
			}
			if got := computeVarsNow(t)["skip_batch_grants"]; got != tc.skip {
				t.Errorf("this machine says %s, the published config %s: skip_batch_grants = %v, want %v", tc.local, tc.published, got, tc.skip)
			}
			lc, err := localcfg.Load(r.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if lc.Batch.OptIn != tc.published {
				t.Errorf("this machine's file says %s after the update, want the published %s", lc.Batch.OptIn, tc.published)
			}
		})
	}
}

// An unreadable opt-in moves nothing: the switch and the grants stay, and the
// update says what it could not read.
func TestAnUnreadablePublishedOptInMovesNothing(t *testing.T) {
	const cause = "the published project config is invalid"
	t.Run("the service's switch", func(t *testing.T) {
		r := batchSwitchRig(t, localcfg.BatchOptInWithdrawn, true)
		p := publishedRig(t, r.initRig)
		p.moveProject(t, []byte("batch: [\n"))
		out, errOut, err := executeStdin(t, "", "update")
		if credentialsServiceEntry(t, r)["batch_on"] != true {
			t.Errorf("the switch moved on an opt-in the update could not read: %v\n%s", err, out+errOut)
		}
		if want := "the service's Batch switch stays as it is: " + cause; !strings.Contains(out+errOut+updateLogs(t), want) {
			t.Errorf("the update does not say %q:\n%s", want, out+errOut)
		}
	})
	t.Run("the compute root", func(t *testing.T) {
		r := updateBatchRigFacts(t, localcfg.BatchOptInWithdrawn)
		computeProvisioned(t, r)
		computePlans(t, r, launcherGrantChange(updateBatchOperator))
		fakeTerminal(t)
		p := publishedRig(t, r)
		p.moveProject(t, []byte("batch: [\n"))
		out, errOut, _ := executeStdin(t, "", "update")
		if calls := subcommands(computeCalls(t, r)); slicesContains(calls, "apply") {
			t.Errorf("the compute root was applied on an opt-in the update could not read: %q", calls)
		}
		if want := "skipped, the Batch opt-in is unread: " + cause; !strings.Contains(out+errOut+updateLogs(t), want) {
			t.Errorf("the update does not say %q:\n%s", want, out+errOut)
		}
	})
}

// A run launched before the withdrawal still claims its identity through the
// service, so the switch waits for it as the compute root's grants do.
func TestTheServiceSwitchWaitsForABatchRunInFlight(t *testing.T) {
	r := batchSwitchRig(t, localcfg.BatchOptInWithdrawn, true)
	launchedBatchRun(t, r.initRig, "")
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the update: %v\n%s", err, out+errOut)
	}
	if credentialsServiceEntry(t, r)["batch_on"] != true {
		t.Errorf("the switch went off under a Batch run that has not claimed:\n%s", out+errOut)
	}
	if want := "1 run in flight: the service's Batch switch stays on; run `fugaro update` once none is"; !strings.Contains(out+errOut+updateLogs(t), want) {
		t.Errorf("the update does not say %q:\n%s", want, out+errOut)
	}
}

// A machine that never pulled the opt-in converges what the installation asked
// for, and its publish keeps the fact it did not hold.
func TestAMachineWithNoBatchBlockFollowsThePublishedOptIn(t *testing.T) {
	r := updateBatchRigFacts(t, localcfg.BatchOptInOn)
	computeProvisioned(t, r)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	fakeTerminal(t)
	batchKey := func(k string) bool { return k == "batch" }
	full := (&pinRig{initRig: r}).ourProjectDocument(t)
	raw, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if raw, _, err = withoutTopLevel(raw, batchKey); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.cfg, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	p := publishedRig(t, r)
	p.moveProject(t, full)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the update: %v\n%s", err, out+errOut)
	}
	if got := computeVarsNow(t)["skip_batch_grants"]; got != false {
		t.Errorf("skip_batch_grants = %v, want the grants the published opt-in asks for", got)
	}
	data, _, err := p.bucket.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil || !strings.Contains(string(data), "opt_in: in") {
		t.Errorf("the update published the opt-in away (%v):\n%s", err, data)
	}
}
