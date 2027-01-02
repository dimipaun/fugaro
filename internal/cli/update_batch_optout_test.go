package cli

//fugaro:labels update

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_batch_optout_test.go is task BR21 of docs/batch-run-identity's plan:
// after an operator withdraws the opt-in fact (R16, D3111), `fugaro update`
// applies the compute root with the Batch grants OFF — the credentials
// service's, the launchers' and the batch job account's go, while the custom roles
// and everything else the provisioning made stay — says in one line what it removes, and removes
// nothing at all while a Batch run is in flight, queued jobs included. A count
// that could not be read takes the same path as a run that is there: the removal
// is IAM and cannot be undone, so an unreadable registry leaves the grants for
// the next update too. That makes the registry a read every converging rig needs,
// which is why each of them builds one: an installation this command converges is
// managed, and a managed installation has the budget database the registry lives
// in.
//
// The rig is BR6's own (updateBatchRigFacts, update_batch_test.go) with the
// fact's third state, so what these cases drive is `fugaro update` itself: the
// door's registration of the stage is half of what they are about, and a rig
// that called the stage directly would not test it.

// optOutRemoves is the line the step prints for the withdrawal. It is the
// acceptance's "one line naming what it removes": the three holders
// of a Batch grant, and the fact that the roles stay.
const optOutRemoves = "opted out: the Batch grants come off (the credentials service's, the launchers' and the batch job account's); the custom roles stay"

// optOutInFlightLine is the line the step prints when a Batch run is in flight:
// the count, and that this update removes none of the grants. The next update
// takes them off, which is what the second half says.
const optOutInFlightLine = " in flight: the Batch grants stay; run `fugaro update` once none is"

// optOutUnreadableLine is the line the step prints when the count itself could
// not be read. It names the read that failed and makes the same promise, because
// an unreadable count is not an empty one: the removal is IAM and cannot be
// undone, so the grants stay until an update that can see the runs.
const optOutUnreadableLine = "the runs in flight could not be read (the registry), so the Batch grants stay: fix that and run `fugaro update` again"

// optedOutRig is what every case below starts from: BR6's rig with the fact's
// third state, the compute root provisioned, and the registry a managed
// installation has. The count's registry read is a doubt when it fails — the
// removal cannot be undone — so a rig without one never reaches the apply these
// cases are about.
func optedOutRig(t *testing.T) *initRig {
	t.Helper()
	r := updateBatchRigFacts(t, localcfg.BatchOptInWithdrawn)
	computeProvisioned(t, r)
	buildBudgetForRig(t, r)
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "mem://") }
	t.Cleanup(func() { openRecordBucket = prev })
	return r
}

// TestUpdateRemovesTheGrantsAfterAnOptOut is BR21's red step and its whole
// point: an installation whose fact is the withdrawal has the compute root
// applied with the grants off (BR5's input, R16) — the same root, the same
// inputs, and one switch — by the one command the upgrade is. Without the
// switch the root plans the grants back, so the opt-out would stand in the
// config and nowhere else.
func TestUpdateRemovesTheGrantsAfterAnOptOut(t *testing.T) {
	r := optedOutRig(t)
	// A launcher is a person: the withdrawal takes their grant off all the same.
	computePlans(t, r, grantDelete(launcherGrantChange(updateBatchOperator)))
	fakeTerminal(t)

	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an update on an installation that opted out did not converge the compute root: %v\n%s", err, out)
	}
	if calls := subcommands(computeCalls(t, r)); !slicesContains(calls, "apply") {
		t.Fatalf("the opt-out did not reach the compute root: %q\n%s", calls, out)
	}
	vars := computeVarsNow(t)
	if vars["skip_batch_grants"] != true {
		t.Errorf("the compute root was fed skip_batch_grants = %v: the withdrawal applies it with the grants off, and a root planned without it puts back what the opt-out took away", vars["skip_batch_grants"])
	}
}

// TestTheRoleSurvivesAnOptOut: R16 takes three bindings and nothing else. The
// custom role stays — a deleted role keeps its id for seven days, so withdrawing
// one would refuse the next opt-in inside that week, and a role bound to nobody
// grants nothing — and so does everything else the provisioning made, which is
// what "the root was fed the same document but for one switch" means.
//
// The test reads the two documents the door writes: one on an installation that
// opted in and one on the same installation after the withdrawal. Any other
// difference between them is the opt-out changing something R16 does not name.
func TestTheRoleSurvivesAnOptOut(t *testing.T) {
	optedIn := computeVarsFor(t, localcfg.BatchOptInOn)
	withdrawn := computeVarsFor(t, localcfg.BatchOptInWithdrawn)
	if optedIn["skip_batch_grants"] != false {
		t.Errorf("an installation that opted in was fed skip_batch_grants = %v: the switch is the withdrawal's alone (R16)", optedIn["skip_batch_grants"])
	}
	if withdrawn["skip_batch_grants"] != true {
		t.Fatalf("the withdrawal was fed skip_batch_grants = %v, so the two documents are not the pair this test compares", withdrawn["skip_batch_grants"])
	}
	var changed []string
	for key, before := range optedIn {
		if key == "skip_batch_grants" {
			continue
		}
		if after, ok := withdrawn[key]; !ok || !reflect.DeepEqual(before, after) {
			changed = append(changed, key)
		}
	}
	slices.Sort(changed)
	if len(changed) > 0 {
		t.Errorf("the withdrawal changed the compute root's inputs %v beside the switch: R16 takes the Batch grants off and leaves the custom role, the accounts and the provisioning as they were, so the two applies have to be the same document", changed)
	}
}

// TestOptingInAgainRestoresTheGrants: the fact is written, never consumed, and
// the switch follows it in both directions. An installation that opted out and
// opts in again gets its bindings back at the next update — the same stage, the
// same root, the switch off.
func TestOptingInAgainRestoresTheGrants(t *testing.T) {
	r := optedOutRig(t)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	fakeTerminal(t)

	if out, _, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the opting-out update: %v\n%s", err, out)
	}
	if got := computeVarsNow(t)["skip_batch_grants"]; got != true {
		t.Fatalf("the fixture is not an installation that opted out: skip_batch_grants = %v", got)
	}

	optInAgain(t, r)
	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the opting-in update did not converge the compute root: %v\n%s", err, out)
	}
	if got := computeVarsNow(t)["skip_batch_grants"]; got != false {
		t.Errorf("the root was fed skip_batch_grants = %v after the operator opted in again: the fact is the only thing the switch follows, so the bindings come back at the next update", got)
	}
}

// TestTheUpdateNamesWhatAnOptOutRemoves: the update says in one line what the
// withdrawal removes. The line is not decoration — the grants going off is what
// stops a launch of this installation from being served, and an update that did
// it silently would leave the owner looking for a cause the command never named.
func TestTheUpdateNamesWhatAnOptOutRemoves(t *testing.T) {
	r := optedOutRig(t)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	fakeTerminal(t)

	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, optOutRemoves) {
		t.Errorf("the update does not say what the opt-out removes:\n%s", out)
	}
	if len(optOutRemoves) > 140 {
		t.Errorf("the line is %d characters: a line a person reads is one short line, and this one is longer than the ceiling every message in this CLI is held to", len(optOutRemoves))
	}
}

// TestTheRetiringUpdateWaitsForABatchRunInFlight: the update is safe while runs
// fly, always (the owner's requirement of 2026-11-09), and this step is one of
// the ones that would reach a Batch run — the grants are what its VM claims with
// and is served by. A run in flight makes it remove nothing, say the count in
// one line, and leave the removal to the next update.
func TestTheRetiringUpdateWaitsForABatchRunInFlight(t *testing.T) {
	r := optedOutRig(t)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	queueBatchRun(t, r)
	fakeTerminal(t)

	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "1 run"+optOutInFlightLine) {
		t.Errorf("the retiring update does not say that a Batch run is in flight and that the grants stay:\n%s", out)
	}
	if calls := subcommands(computeCalls(t, r)); slicesContains(calls, "apply") {
		t.Errorf("the update applied the root with a Batch run in flight: the grants it takes off are what that run needs, so the removal has to wait for the next update: %q\n%s", calls, out)
	}
}

// TestTheRetiringUpdateCountsAQueuedBatchRun: a queued job is a run in flight
// too (U9). Its VM does not exist yet, so the registry the update's own note
// reads holds no entry of it — the launcher's launch record is written when the
// job is created and is all there is — and a step that counted only the registry
// would take the grants off under a job that then starts and cannot work.
func TestTheRetiringUpdateCountsAQueuedBatchRun(t *testing.T) {
	r := optedOutRig(t)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	launchedBatchRun(t, r, "")
	fakeTerminal(t)

	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "1 run"+optOutInFlightLine) {
		t.Errorf("the retiring update does not count the queued Batch run:\n%s", out)
	}
	if calls := subcommands(computeCalls(t, r)); slicesContains(calls, "apply") {
		t.Errorf("the update applied the root under a queued Batch job: %q\n%s", calls, out)
	}
}

// A Batch run cancelled before its first record has no work to lose, so neither
// the opt-out nor the retiring update waits for it. One that recorded itself is
// still counted (#7856).
func TestABatchRunCancelledBeforeItBeganIsNotInFlight(t *testing.T) {
	const unreadable runstore.Status = "unreadable"
	for status, want := range map[runstore.Status]int{"": 0, runstore.StatusRunning: 1, unreadable: 1} {
		r := optedOutRig(t)
		if status == unreadable {
			launchedBatchRun(t, r, "")
		} else {
			launchedBatchRun(t, r, status)
		}
		lc, err := localcfg.Load(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if n, _, _ := batchRunsInFlight(t.Context(), lc); n != 1 {
			t.Fatalf("status %q: %d in flight before the cancel, want 1", status, n)
		}
		launched := openRecordBucket
		openRecordBucket = func(ctx context.Context, url string) (*blobx.Bucket, error) {
			b, err := launched(ctx, url)
			if err != nil {
				return nil, err
			}
			slugs, err := runstore.ListSlugs(ctx, b.Bucket)
			if err != nil {
				return nil, err
			}
			ids, err := runstore.ListRunIDs(ctx, b.Bucket, slugs[0], time.Time{})
			if err != nil {
				return nil, err
			}
			if status == unreadable {
				if err := b.WriteAll(ctx, "runs/"+slugs[0]+"/"+ids[0]+"/result.json", []byte("{"), nil); err != nil {
					return nil, err
				}
			}
			return b, runstore.Open(b.Bucket, slugs[0], ids[0]).RequestCancel(ctx)
		}
		if n, read, why := batchRunsInFlight(t.Context(), lc); n != want || !read {
			t.Errorf("status %q: %d in flight after the cancel (read %v %s), want %d", status, n, read, why, want)
		}
	}
}

// TestTheRetiringUpdateCountsARunningBatchRun: a run past its first save is in
// flight even where the registry holds no entry of it. The runner writes its
// record — result.json, running — from bootstrap on, and the entry the registry
// carries is the runner's to remove: a run the registry lost sight of, or one
// whose entry was written for another reader's reading, is still claiming with
// the grants. The bucket holds the launch record that names Batch, so the count
// sees it, and only a record that says the run FINISHED is a run the removal may
// reach.
func TestTheRetiringUpdateCountsARunningBatchRun(t *testing.T) {
	r := optedOutRig(t)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	launchedBatchRun(t, r, runstore.StatusRunning)
	fakeTerminal(t)

	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "1 run"+optOutInFlightLine) {
		t.Errorf("the retiring update does not count the running Batch run, whose record the bucket holds and whose grants this apply would take off:\n%s", out)
	}
	if calls := subcommands(computeCalls(t, r)); slicesContains(calls, "apply") {
		t.Errorf("the update applied the root under a running Batch run: %q\n%s", calls, out)
	}
}

// TestTheRetiringUpdateWaitsForAnUnreadableRegistry: the count this step gates
// on can itself fail to be read — a transient error, a rules change, a token
// that will not mint. That is not an empty registry: the removal is IAM and
// cannot be undone, so the update says which read failed and leaves the grants
// for a later update, the way infra.JobInFlight's caller keeps a job it could
// not ask about. The registry is the read denied here, and the run it would have
// named is in the bucket as well, so what the step is protecting is a run whose
// record and launch record are both there.
func TestTheRetiringUpdateWaitsForAnUnreadableRegistry(t *testing.T) {
	r := optedOutRig(t)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	launchedBatchRun(t, r, runstore.StatusRunning)
	buildBudgetForRig(t, r).DenyRead("agents")
	fakeTerminal(t)

	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, optOutUnreadableLine) {
		t.Errorf("the update does not say that the runs in flight could not be read and that the grants therefore stay:\n%s", out)
	}
	if strings.Contains(out, "opted out: the Batch grants come off") {
		t.Errorf("the update removed the Batch grants on a count it could not read:\n%s", out)
	}
	if calls := subcommands(computeCalls(t, r)); slicesContains(calls, "apply") {
		t.Errorf("the update applied the root with the registry unreadable: the removal has to wait for an update that can see the runs: %q\n%s", calls, out)
	}
}

// queueBatchRun puts one Batch run in the registry the update's note reads, its
// launch record naming the backend — the shape BR6's own in-flight case uses.
func queueBatchRun(t *testing.T, r *initRig) {
	t.Helper()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	const runID = "20261201-101112-abcd"
	buildBudgetForRig(t, r).Set("agents/"+slug+"/"+runID, map[string]any{"repo": "acme/app", "stage": "implement", "startedAt": time.Now().UnixMilli()})
	useLaunchRecords(t, slug, runID, backend.CloudBatch)
}

// launchedBatchRun is a Batch job the launcher has created and the registry
// holds no entry of: its launch record is in the bucket, which is what the
// launcher writes when the job is created. status also writes the run's own
// record — result.json, which a run that has started has written and which says
// running from bootstrap on — and it is empty for a job nothing has started,
// whose VM does not exist yet. The run ID is minted now, because the bucket's
// listing is bounded to the window a run can be in flight for.
func launchedBatchRun(t *testing.T, r *initRig, status runstore.Status) {
	t.Helper()
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	runID, err := task.NewRunID(time.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) {
		b, err := blobx.Open(ctx, "mem://")
		if err != nil {
			return nil, err
		}
		st := runstore.Open(b.Bucket, slug, runID)
		if err := st.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: runID, Backend: backend.CloudBatch}); err != nil {
			return nil, err
		}
		if status != "" {
			rec := &runstore.Record{Version: 1, RunID: runID, Status: status, Outcome: runstore.OutcomeNone}
			if err := st.WriteRecord(ctx, rec); err != nil {
				return nil, err
			}
		}
		return b, nil
	}
	t.Cleanup(func() { openRecordBucket = prev })
	// The registry the update's note reads is the rig's own budget database and it
	// holds no entry for this run.
}

// optInAgain rewrites the local config's fact to the opt-in, which is what the
// operator's own command does (R2). The file is written whole because a second
// `batch:` block appended to the first is a document the parser refuses.
func optInAgain(t *testing.T, r *initRig) {
	t.Helper()
	old, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(old), "opt_in: "+localcfg.BatchOptInWithdrawn, "opt_in: "+localcfg.BatchOptInOn, 1)
	if next == string(old) {
		t.Fatalf("the rig's config carries no withdrawal to rewrite:\n%s", old)
	}
	if err := os.WriteFile(r.cfg, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
}

// computeVarsNow is the compute root's tfvars as the run just left them: the
// document the door fed the root, which is where the withdrawal's switch is
// read. It is the input and not the plan, because the plan in these rigs is
// scripted and says nothing about what Go handed terraform.
func computeVarsNow(t *testing.T) map[string]any {
	t.Helper()
	dir, err := infra.ComputeWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := infra.ReadWorkdirVars(dir, "compute")
	if err != nil {
		t.Fatal(err)
	}
	if raw == nil {
		t.Fatal("the run wrote no tfvars for the compute root")
	}
	var vars map[string]any
	if err := json.Unmarshal(raw, &vars); err != nil {
		t.Fatalf("the compute root's tfvars: %v", err)
	}
	return vars
}

// computeVarsFor is computeVarsNow for an installation whose fact is optIn: the
// rig is built, the update runs, and the document the run fed the root is read
// back before the next rig (whose own temporary directories replace this one's).
func computeVarsFor(t *testing.T, optIn string) map[string]any {
	t.Helper()
	r := updateBatchRigFacts(t, optIn)
	computeProvisioned(t, r)
	buildBudgetForRig(t, r)
	computePlans(t, r, launcherGrantChange(updateBatchOperator))
	fakeTerminal(t)
	if out, _, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("the update on an installation whose fact is %q: %v\n%s", optIn, err, out)
	}
	return computeVarsNow(t)
}
