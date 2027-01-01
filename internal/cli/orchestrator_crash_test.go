package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/driver"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/plan"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The money path: a daemon that dies mid-launch spends once (O8, D1231, F11).
//
// Every case here is the same shape: a crash is staged where the daemon really
// dies — the intent is committed by the tick's own starter, the task may be
// stored, the run may be started — and then a real tick runs over the state the
// crash left, with the real launcher, the real run store and the fake compute
// platform. What is pinned is that the recovery starts the attempt the state
// recorded and never a second run: the run id is the state's, so the launcher
// is asked for a run that may already exist, and `launchRun`'s own claim is
// what answers that.

// crashLauncher is the daemon dying where the test says: the real launcher's
// own steps run up to the crash point and the start does not happen.
type crashLauncher struct {
	real *orchestratorLauncher
	// stored is true for a crash after the task was stored and before the
	// start; false for one right after the intent, before anything was stored.
	stored bool
}

var errDaemonDied = errors.New("the daemon died here")

func (c crashLauncher) Launch(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	if c.stored {
		// The two steps of the real Launch this launcher takes before it dies,
		// in its order: the brief is built first — for an item that came from an
		// issue, that is the ticket read back and checked — and then the task is
		// stored.
		brief, err := c.real.briefForAttempt(ctx, spec, runID)
		if err != nil {
			return "", err
		}
		if _, _, err := c.real.prepare(ctx, spec, brief, runID); err != nil {
			return "", err
		}
	}
	return "", errDaemonDied
}

// crashState is the node a crash left: one approved item, and whether the
// attempt it planned was already committed.
type crashState struct {
	item     orchestrator.WorkItem
	runID    string
	intentAt time.Time
}

// TestCrashBetweenIntentAndLaunchMakesOneRun: a daemon that dies between the
// intent and the launch, between the task and the start, or right after the
// start leaves one run and one attempt behind — never two, and never an item
// stuck running with no run under it. Each crash is followed by one real tick
// past the claim window, which is the tick a restarted daemon runs.
func TestCrashBetweenIntentAndLaunchMakesOneRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		// stored is true when the crash happened after task.json was written.
		stored bool
		// started is true when the crash happened after the run was started.
		started bool
	}{
		{name: "after the intent"},
		{name: "after the task and before the start", stored: true},
		{name: "after the start", stored: true, started: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d, cs := crashDaemon(t, tc.stored, tc.started)

			// The state the crash left: the attempt is recorded under its own
			// run id, and the item names that run — an item running with no run
			// behind it is the one thing a crash must not leave, and the
			// recovery below is checked for exactly that.
			if cs.item.RunID != cs.runID {
				t.Fatalf("the state records run %q and the crash recorded %q", cs.item.RunID, cs.runID)
			}

			f.recover(t, d, cs)

			execs := f.run.Executions()
			if len(execs) != 1 {
				t.Fatalf("the recovery started %d execution(s), want exactly one: %v", len(execs), execs)
			}
			// One run for the recorded id, and its launch is on record: the
			// item is waiting on a run that exists rather than on one nobody
			// started.
			if _, err := f.runStore(t, cs.runID).ReadLaunch(context.Background()); err != nil {
				t.Fatalf("the run the state recorded was not started: %v", err)
			}
			after := f.item(t, cs.item.ID)
			if after.Phase == orchestrator.PhaseRunning && after.RunID != cs.runID {
				t.Errorf("the item is running under %q, and the crash recorded %q", after.RunID, cs.runID)
			}
			if after.RunID != cs.runID {
				t.Errorf("the item no longer names the run the attempt was recorded under: %q", after.RunID)
			}
			if after.Phase == orchestrator.PhaseBlocked {
				t.Errorf("the recovery abandoned an attempt that was only ever waiting for its run: %q", after.Note)
			}
		})
	}
}

// TestCrashAfterTaskJSONBeforeTheStartStillStartsOnce is the middle crash on
// its own, because it is the one that could spend twice: the task exists, so a
// second launch would either store a second task or start a second execution.
// It stores neither — the task the crash left is the task the attempt carries
// — and the run that starts is the one the state recorded.
func TestCrashAfterTaskJSONBeforeTheStartStillStartsOnce(t *testing.T) {
	f, d, cs := crashDaemon(t, true, false)
	s := f.runStore(t, cs.runID)
	before, err := s.ReadTask(context.Background())
	if err != nil {
		t.Fatalf("the task the crash stored: %v", err)
	}

	f.recover(t, d, cs)

	after, err := s.ReadTask(context.Background())
	if err != nil {
		t.Fatalf("the task after the recovery: %v", err)
	}
	if !reflect.DeepEqual(after, before) {
		t.Errorf("the recovery rewrote the task the crash left:\nafter  %+v\nbefore %+v", after, before)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Fatalf("the recovery started %d execution(s), want exactly one: %v", len(execs), execs)
	}
	if _, err := s.ReadLaunch(context.Background()); err != nil {
		t.Fatalf("the recovery did not start the run: %v", err)
	}
}

// TestRunViewLeavesAnInFlightRunOpen: the runner writes a record saying running
// as a run begins and replaces it as the run ends, so a record with that status
// is a run that is still spending. A tick that read it as a finished failure
// would close the attempt under a run that is still going and start a second
// run for the same approval — and the first run's real outcome could never be
// folded, because the attempt it belongs to would already be closed. The cycle
// after the launch, and the one after that, only wait.
func TestRunViewLeavesAnInFlightRunOpen(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	// What the runner writes at bootstrap, before it has anything to report.
	rec := &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusRunning,
		Stage: "bootstrap", Outcome: runstore.OutcomeNone, StartedAt: f.now,
	}
	if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), rec); err != nil {
		t.Fatalf("writing the record a run in flight carries: %v", err)
	}
	// The platform says the run is still going, which is the other half of the
	// same answer: a run the platform has not ended is left alone, however many
	// cycles pass over it.
	if st := f.run.State(f.run.Executions()[0]); st.Terminal() {
		t.Fatalf("the fixture's execution is %s, so this test proves nothing about a run still going", st)
	}

	for cycle := 1; cycle <= 2; cycle++ {
		rep, err := d.tick.Step(context.Background())
		if err != nil {
			t.Fatalf("cycle %d over a run still in flight: %v", cycle, err)
		}
		if rep.Outcome != orchestrator.CycleInFlight {
			t.Errorf("cycle %d ended %q over a run that started and has not reported, want in-flight", cycle, rep.Outcome)
		}
		if rep.Carried != 0 {
			t.Errorf("cycle %d carried %d action(s) for an attempt whose run is still going", cycle, rep.Carried)
		}
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Fatalf("a run in flight was answered with %d execution(s) in all, want the one it is: %v", len(execs), execs)
	}
	after := f.item(t, cs.item.ID)
	if after.Phase != orchestrator.PhaseRunning {
		t.Errorf("the item is %q while the run behind its attempt is still going", after.Phase)
	}
	if after.RunID != cs.runID {
		t.Errorf("the item names the run %q, and the run it waits on is %q", after.RunID, cs.runID)
	}
	if it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1)); it.Outcome != "" {
		t.Errorf("the attempt was closed with %q while its run is still going", it.Outcome)
	}
}

// TestRunViewFoldsARunThePlatformHasEnded: the record a run in flight carries
// is not the whole story, because the runner that writes it is not the only
// thing that can end a run. A container the platform OOM-killed, one that hit
// the job's timeout, one that died at start-up: the runner never writes again,
// so result.json keeps saying running for ever. A tick that believed it would
// leave the attempt open for good — recovery skips a run that started, the plan
// passes over an item with an attempt that has not reported, the breaker reads
// the node as in flight, and a person cannot close an intent — and the daemon
// would wait for ever on a run that ended. The platform's own word on the
// execution is what tells the two apart.
func TestRunViewFoldsARunThePlatformHasEnded(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	// The platform has ended the execution the launch recorded, and what the
	// runner left is the record it wrote as it began.
	f.run.SetState(f.run.Executions()[0], backend.StateFailed)
	rec := &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusRunning,
		Stage: "bootstrap", Outcome: runstore.OutcomeNone, StartedAt: f.now,
	}
	if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), rec); err != nil {
		t.Fatalf("writing the record a run in flight carries: %v", err)
	}

	rep, err := d.tick.Step(context.Background())
	if err != nil {
		t.Fatalf("a cycle over a run the platform has ended: %v", err)
	}
	if rep.Folded == 0 {
		t.Fatalf("the cycle folded nothing over a run whose execution the platform had already ended: %+v", rep)
	}
	it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1))
	if it.Outcome != orchestrator.OutcomeFailed {
		t.Errorf("the attempt whose run the platform ended carries %q, and a run that ended without reporting failed", it.Outcome)
	}
	if after := f.item(t, cs.item.ID); after.RunID == cs.runID && after.Phase == orchestrator.PhaseRunning {
		t.Error("the item is still running under a run the platform ended, so nothing will ever move it again")
	}
}

// TestRunViewFoldsACancelledExecutionAsCancelled: a person's own `fugaro cancel
// --now` ends a run the way the platform ends one it kills — the container is
// cancelled and writes no final record (cancel.go) — so the record the view
// reads is the one the runner wrote as it began, and it can never be told apart
// from a run the platform ended by itself. The platform's word on the execution
// is the only thing that says which of the two happened, and the difference is
// the whole of what happens next: folded as a failure the attempt is one the
// standing approval still covers (failedUnder), so the same cycle starts a
// second execution for the run the person just stopped, and cancelling again
// only mints another one. A cancellation is not a failure, and the state's own
// cancelled outcome is what says so (foldPhase, G4's sibling).
//
// Mutation (run, restored): fold the terminal state as failed without reading
// which of the two it was — the test finds the attempt folded as failed and a
// second execution started over the run the person cancelled.
func TestRunViewFoldsACancelledExecutionAsCancelled(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	ctx := context.Background()
	exec := f.run.Executions()[0]
	// The platform after a hard cancel: the execution is terminal and
	// cancelled, and what the runner left is the record it wrote as it began.
	f.run.SetState(exec, backend.StateCancelled)
	if err := f.runStore(t, cs.runID).WriteRecord(ctx, &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: exec, Status: runstore.StatusRunning,
		Stage: "bootstrap", Outcome: runstore.OutcomeNone, StartedAt: f.now,
	}); err != nil {
		t.Fatalf("writing the record a run in flight carries: %v", err)
	}

	rep, err := d.tick.Step(ctx)
	if err != nil {
		t.Fatalf("a cycle over a cancelled run: %v", err)
	}
	if rep.Folded != 1 {
		t.Fatalf("the cycle folded %d attempt(s) over a run whose execution was cancelled, want one: %+v", rep.Folded, rep)
	}
	it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1))
	if it.Outcome != orchestrator.OutcomeCancelled {
		t.Errorf("the attempt whose run was cancelled carries %q, and a cancellation is not a failure a retry answers", it.Outcome)
	}
	if after := f.item(t, cs.item.ID); after.Phase != orchestrator.PhaseCancelled {
		t.Errorf("the item is %q after the run behind it was cancelled, want cancelled", after.Phase)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Errorf("a cancelled run was answered with %d execution(s) in all, want the one the person stopped: %v", len(execs), execs)
	}
}

// TestDaemonTellsAPersonARunEnded: the daemon's tick is built with the channel
// O7 ships — the log sink over the daemon's own output — so a run the cycle
// folds reaches the person watching it. The daemon is the only thing in the
// tree that builds a tick outside tests, and a tick built without a notifier
// says nothing at all: every say() returns at its nil check, so both things a
// tick has to say (a run that ended, a question the breaker committed) are
// written on the node and told to nobody — the half of slice 1 that "writes a
// notification when a run finishes or a decision is needed" is.
//
// Mutation (run, restored): drop the Notifier from newTick's tick and the cycle
// below folds the same run with nothing on the output.
func TestDaemonTellsAPersonARunEnded(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	// The record a run that ended leaves: what the cycle folds, and what it
	// says afterwards.
	if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: f.run.Executions()[0], Status: runstore.StatusSucceeded,
		Stage: "finalize", StartedAt: f.now,
	}); err != nil {
		t.Fatalf("writing the record a run that ended leaves: %v", err)
	}

	rep, err := d.tick.Step(context.Background())
	if err != nil {
		t.Fatalf("a cycle over a run that ended: %v", err)
	}
	if rep.Folded != 1 {
		t.Fatalf("the cycle folded %d attempt(s) over a run whose record reports an end, want one: %+v", rep.Folded, rep)
	}
	if said := f.out.String(); !strings.Contains(said, string(orchestrator.NotifyRunFinished)) || !strings.Contains(said, cs.runID) {
		t.Errorf("the daemon folded run %s and told nobody: %q", cs.runID, said)
	}
}

// reportOnExecutionRead wraps the fixture's backend so that a run's own last
// record lands while the view is asking the platform about its execution:
// result.json is the runner's last act and the execution ends with it, so a
// record that lands between the view's read of it and that question is the real
// sequence, made deterministic instead of raced.
type reportOnExecutionRead struct {
	backend.Backend
	report func()
}

func (r reportOnExecutionRead) Execution(ctx context.Context, name string) (backend.Execution, error) {
	e, err := r.Backend.Execution(ctx, name)
	r.report()
	return e, err
}

// TestRunViewFoldsTheRecordThatLandsAsTheExecutionEnds: the record is read
// before the platform is asked about the execution, and a run that succeeded in
// between is a run whose record says so by the time the question is answered.
// Folding the ended execution over the read that still said running would close
// a successful attempt as failed, and the same cycle would start a retry under
// the standing approval: a second execution and a second pull request for work
// that is already done.
//
// Mutation (run, restored): fold failed on the ended execution without reading
// the record again — the test finds the attempt closed as failed, the item
// failed, and a second execution started in the same cycle.
func TestRunViewFoldsTheRecordThatLandsAsTheExecutionEnds(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	ctx := context.Background()
	exec := f.run.Executions()[0]
	// The platform has ended the execution the launch recorded, and what the
	// runner left is the record it writes as it begins.
	f.run.SetState(exec, backend.StateSucceeded)
	s := f.runStore(t, cs.runID)
	if err := s.WriteRecord(ctx, &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: exec, Status: runstore.StatusRunning,
		Stage: "bootstrap", Outcome: runstore.OutcomeNone, StartedAt: f.now,
	}); err != nil {
		t.Fatalf("writing the record a run in flight carries: %v", err)
	}
	d.env.be = reportOnExecutionRead{d.env.be, func() {
		if err := s.WriteRecord(ctx, &runstore.Record{
			Version: 1, RunID: cs.runID, Execution: exec, Status: runstore.StatusSucceeded,
			Outcome: runstore.OutcomeNone, Gate: "clean", Stage: "writeback",
		}); err != nil {
			t.Errorf("writing the record the runner ended with: %v", err)
		}
	}}

	rep, err := d.tick.Step(ctx)
	if err != nil {
		t.Fatalf("a cycle over a run that reported as its execution ended: %v", err)
	}
	if rep.Folded != 1 || rep.Carried != 0 {
		t.Fatalf("the cycle folded %d attempt(s) and carried %d action(s) over a run that succeeded, want one fold and nothing carried: a successful run is not a failure and nothing may start behind it: %+v", rep.Folded, rep.Carried, rep)
	}
	it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1))
	if it.Outcome != orchestrator.OutcomeSucceeded {
		t.Errorf("the attempt whose run succeeded carries %q, and a record that says so is not a run that died without reporting", it.Outcome)
	}
	if after := f.item(t, cs.item.ID); after.Phase != orchestrator.PhaseDone {
		t.Errorf("the item is %q under a run that succeeded, want done", after.Phase)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Errorf("a run that succeeded was answered with %d execution(s) in all, want the one it is: %v", len(execs), execs)
	}
}

// TestRunViewFoldsAHaltedRunAsRefused: a run a spend cap, the kill switch or a
// governance tripwire halted got as far as starting and was then refused the
// work. A refusal is not a failure (G4): the design never retries one, and the
// difference is the one thing that happens next — the item's approval is still
// the standing one, so an attempt folded as failed is immediately one the plan
// covers again, and the next cycle relaunches work that was just refused. What
// the record's halted status means to the state is therefore refused, the item
// lands failed, and nothing starts a second run for it.
func TestRunViewFoldsAHaltedRunAsRefused(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	rec := &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusHalted,
		Stage: "run", Outcome: runstore.OutcomeNone, StartedAt: f.now,
		Halt: &runstore.Halt{Reason: runstore.HaltRunCap, Scope: "run", At: f.now},
	}
	if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), rec); err != nil {
		t.Fatalf("writing the record a halted run carries: %v", err)
	}

	rep, err := d.tick.Step(context.Background())
	if err != nil {
		t.Fatalf("a cycle over a halted run: %v", err)
	}
	if rep.Folded == 0 {
		t.Fatalf("the cycle folded nothing over a run the platform halted: %+v", rep)
	}
	it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1))
	if it.Outcome != orchestrator.OutcomeRefused {
		t.Errorf("the attempt whose run was halted carries %q, and a run stopped by a cap is a refusal", it.Outcome)
	}
	if after := f.item(t, cs.item.ID); after.Phase != orchestrator.PhaseFailed {
		t.Errorf("the item is %q after a run was halted under it, want failed", after.Phase)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Errorf("a halted run was answered with %d execution(s) in all, want the one the crash left: a refusal is never retried", len(execs))
	}
}

// TestRunViewCarriesWhatTheRunReportedAboutTheGraph: what a finished run says
// about the graph it worked in — the dependencies its own agent discovered and
// the paths it met a conflict on — is the whole of the fold's input (E3), and
// the run's record is the only place it is written. So the view has to project
// both fields onto the report, and the fold reads them from there: a view that
// dropped them would leave a real installation folding nothing at all, with
// every test of the fold still green.
func TestRunViewCarriesWhatTheRunReportedAboutTheGraph(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	ctx := context.Background()
	// One more item of the same repository, standing for the work the run said
	// it blocks: queued and unapproved, so the edge the fold adds in front of it
	// is the whole of what this cycle does to it. It is named the way the fold
	// names an item of a run that stands for no plan task — by a path its
	// footprint covers (F33: the footprints arrive as the tick's own input, and
	// no node carries one).
	st := f.state(t)
	st.WorkItems = append(st.WorkItems, orchestrator.WorkItem{
		ID: "wi-2", Title: "land the schema", Repo: "acme/app", Recipe: "standard",
		RigorTier: "medium", Brief: "Land the schema the daemon's run blocks on.",
		Phase: orchestrator.PhaseQueued,
	})
	f.putState(t, st)
	d.tick.Footprints = orchestrator.Footprints{"wi-2": plan.NewFootprint([]string{"go.mod"})}
	discovered := runstore.NewDiscovered(
		[]runstore.DiscoveredItem{{Path: "go.mod", Reason: "the schema has to land first"}},
		[]runstore.DiscoveredItem{{Path: "internal/gateway", Reason: "the proxy is what it needs"}},
	)
	if discovered == nil {
		t.Fatal("the block this test writes came to nothing, so the test would pin nothing")
	}
	conflicts := runstore.NewConflictPaths([]string{"go.mod"})
	if err := f.runStore(t, cs.runID).WriteRecord(ctx, &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusSucceeded,
		Stage: "writeback", Outcome: runstore.OutcomeNone, Gate: "clean", StartedAt: f.now,
		Discovered: discovered, ConflictPaths: conflicts,
	}); err != nil {
		t.Fatalf("writing the record a run that reported what it discovered carries: %v", err)
	}

	reports, err := d.tick.Runs.Runs(ctx, []string{cs.runID})
	if err != nil {
		t.Fatalf("reading the runs the state recorded: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("the view answered %d report(s) for one run, want one: %+v", len(reports), reports)
	}
	if got := reports[0].Discovered; !reflect.DeepEqual(got, discovered) {
		t.Errorf("the report carries %+v, and the record reported %+v: the fold adds the edges the blocks ask for, and this is where it reads them", got, discovered)
	}
	if got := reports[0].ConflictPaths; !reflect.DeepEqual(got, conflicts) {
		t.Errorf("the report carries %q, and the record reported %q: the fold holds these against the footprints of the items merged since the attempt began", got, conflicts)
	}

	if _, err := d.tick.Step(ctx); err != nil {
		t.Fatalf("the cycle over a run that reported what it discovered: %v", err)
	}
	// And the fold really ran on them: the item the run said it blocks now
	// waits for the run's own item, in the one edge the fold adds and never
	// removes.
	after := f.item(t, "wi-2")
	if want := []string{cs.item.ID}; !reflect.DeepEqual(after.DependsOn, want) {
		t.Errorf("the item the run reported blocking carries dependencies %q, want %q: the projection reached no fold", after.DependsOn, want)
	}
}

// TestRunViewLeavesARunOpenWhenItsExecutionCannotBeRead: the platform's word on
// the execution is what tells a run the runner never reported on from one that
// is still spending, and a read that fails is not that word. An execution this
// installation cannot read — its name is in another region, a backend that
// answered with an error — is "not known here", the same answer as an execution
// the platform no longer holds: the cycle folds nothing, the item stays running
// under its run and nothing is carried. Folding it as failed would close the
// attempt and have the next cycle start a second run for the same approval
// while the first one is still spending, which is the double spend this view
// exists to avoid.
//
// Mutation (run, restored): return true from executionOver's error branch — the
// test fails, finding the attempt folded over a read that failed.
func TestRunViewLeavesARunOpenWhenItsExecutionCannotBeRead(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	ctx := context.Background()
	s := f.runStore(t, cs.runID)
	l, err := s.ReadLaunch(ctx)
	if err != nil {
		t.Fatalf("the launch the crash recorded: %v", err)
	}
	other := strings.Replace(l.Execution, "/locations/"+f.run.Region+"/", "/locations/us-central1/", 1)
	if other == l.Execution {
		t.Fatalf("the launch's execution %q names no region this test can move it out of", l.Execution)
	}
	l.Execution = other
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	// launch.json is written once, so the rewrite goes under the run's own
	// object key, the way a repair would.
	if err := s.PutFile(ctx, "launch.json", data, "application/json"); err != nil {
		t.Fatalf("rewriting the launch record: %v", err)
	}
	rec := &runstore.Record{
		Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusRunning,
		Stage: "bootstrap", Outcome: runstore.OutcomeNone, StartedAt: f.now,
	}
	if err := s.WriteRecord(ctx, rec); err != nil {
		t.Fatalf("writing the record a run in flight carries: %v", err)
	}

	rep, err := d.tick.Step(ctx)
	if err != nil {
		t.Fatalf("a cycle over a run whose execution cannot be read: %v", err)
	}
	if rep.Folded != 0 {
		t.Errorf("the cycle folded %d attempt(s) over a read that failed: a read that failed is not the platform saying the run ended: %+v", rep.Folded, rep)
	}
	if rep.Carried != 0 {
		t.Errorf("the cycle carried %d action(s) for an attempt whose run may still be spending", rep.Carried)
	}
	after := f.item(t, cs.item.ID)
	if after.Phase != orchestrator.PhaseRunning || after.RunID != cs.runID {
		t.Errorf("the item is %q under run %q, and the run it waits on is %q", after.Phase, after.RunID, cs.runID)
	}
	if it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1)); it.Outcome != "" {
		t.Errorf("the attempt was closed with %q while the state of its run is unknown", it.Outcome)
	}
	if execs := f.run.Executions(); len(execs) != 1 {
		t.Errorf("a run whose execution could not be read was answered with %d execution(s) in all, want the one it is: %v", len(execs), execs)
	}
}

// TestRecoveryBeforeTaskJSONAfterAnEditAbandonsTheIntent: a person edited the
// item after the crash and before the task existed, so the spec the intent was
// committed for is not the item's any more. Nothing may start under it: the
// attempt is abandoned, the item is blocked with the reason on it, and no run
// is started under the run id the intent recorded.
func TestRecoveryBeforeTaskJSONAfterAnEditAbandonsTheIntent(t *testing.T) {
	f, d, cs := crashDaemon(t, false, false)
	edited := f.item(t, cs.item.ID)
	edited.Brief = "A different thing entirely, since the attempt was committed."
	f.putItem(t, edited)

	f.recover(t, d, cs)

	after := f.item(t, cs.item.ID)
	if after.Phase != orchestrator.PhaseBlocked {
		t.Fatalf("the item is %s after an attempt whose spec moved under it, want blocked: %+v", after.Phase, after)
	}
	if !strings.Contains(after.Note, "the item's spec is not the one the intent was committed for") {
		t.Errorf("the item does not say why it was abandoned: %q", after.Note)
	}
	it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1))
	if it.Outcome != orchestrator.OutcomeAbandoned {
		t.Errorf("the abandoned attempt carries the outcome %q, want abandoned", it.Outcome)
	}
	if execs := f.run.Executions(); len(execs) != 0 {
		t.Errorf("an attempt whose spec moved started %d execution(s): %v", len(execs), execs)
	}
	if _, err := f.runStore(t, cs.runID).ReadLaunch(context.Background()); err == nil {
		t.Error("a run was started under the abandoned attempt's run id")
	}
}

// TestRecoveryBeforeTaskJSONOfASpentRetryStartsOnce: the crash is a retry's, so
// the approval it spent is gone from the item and only the spent marker names
// it. The attempt is still the item's own open one, so the recovery re-issues
// it — a person's approval is not needed for an attempt already committed —
// and the run is started once under the run id the intent recorded.
func TestRecoveryBeforeTaskJSONOfASpentRetryStartsOnce(t *testing.T) {
	f, d, cs := crashDaemon(t, false, false)
	// What the retry's own write left: the approval is spent, the marker names
	// it, the attempt count is the retry's, and the intent was committed under
	// the spent approval before the daemon died.
	first := f.item(t, cs.item.ID)
	approvalAt := first.Approved.At
	retry := first
	retry.Approved = nil
	retry.SpentApprovalAt = &approvalAt
	retry.Attempts = 2
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{retry},
		Intents: []orchestrator.Intent{
			{ID: orchestrator.IntentID(retry.ID, 1), RunID: "20261109-101500-0001", SpecDigest: specDigest(retry), ApprovalAt: approvalAt, At: cs.intentAt.Add(-time.Hour), Outcome: orchestrator.OutcomeFailed},
			{ID: orchestrator.IntentID(retry.ID, 2), RunID: cs.runID, SpecDigest: specDigest(retry), ApprovalAt: approvalAt, At: cs.intentAt},
		},
	})

	f.recover(t, d, cs)

	if execs := f.run.Executions(); len(execs) != 1 {
		t.Fatalf("the recovery of a crashed retry started %d execution(s), want exactly one: %v", len(execs), execs)
	}
	if _, err := f.runStore(t, cs.runID).ReadLaunch(context.Background()); err != nil {
		t.Fatalf("the crashed retry was not started: %v", err)
	}
	it := f.intent(t, orchestrator.IntentID(retry.ID, 2))
	if it.Outcome != "" {
		t.Errorf("the attempt was closed with %q where it should be waiting on the run it started", it.Outcome)
	}
}

// crash stages one daemon that dies at the point the caller names and returns
// the fixture, the daemon and what the node records afterwards: the item, the
// run id the attempt was recorded under, and when the intent was stamped.
//
// The crash is the real one: the tick commits the intent through its own
// starter and then asks a launcher that dies where a crash would, so what the
// recovery reads is what a killed daemon really leaves.
func crashDaemon(t *testing.T, stored, started bool) (*daemonFixture, *orchestratorDaemon, crashState) {
	t.Helper()
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	now := f.serverNow(t)
	f.now = now
	item := approvedItem("wi-1", now)
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{item},
	})
	launcher := f.launcher(t)
	switch {
	case started:
		d.tick.Launcher = launcher
	default:
		d.tick.Launcher = crashLauncher{real: launcher, stored: stored}
	}
	// The crash itself, and the state that survives it.
	if _, err := d.tick.Step(context.Background()); !errors.Is(err, errDaemonDied) && err != nil {
		t.Fatalf("the staged crash reported %v", err)
	}
	state := f.state(t)
	it := f.intent(t, orchestrator.IntentID(item.ID, 1))
	if it.RunID == "" {
		t.Fatalf("the crash left no attempt recorded: %+v", state)
	}
	if !started && stored {
		if _, err := f.runStore(t, it.RunID).ReadTask(context.Background()); err != nil {
			t.Fatalf("the crash was staged after the task and left none: %v", err)
		}
	}
	return f, d, crashState{item: f.item(t, item.ID), runID: it.RunID, intentAt: it.At}
}

// recover is the restarted daemon's tick: the real launcher, and a clock past
// the claim window so recovery acts on the attempt the crash left. The lease is
// beaten first because the clock moved, and a lease stamped before it is one
// Node.Save refuses.
func (f *daemonFixture) recover(t *testing.T, d *orchestratorDaemon, cs crashState) {
	t.Helper()
	ctx := context.Background()
	f.db.SetClock(func() time.Time { return f.now.Add(orchestrator.ClaimTTL + time.Minute) })
	if err := d.lease.Beat(ctx); err != nil {
		t.Fatalf("beating the lease again after the clock moved: %v", err)
	}
	d.tick.Launcher = f.launcher(t)
	rep, err := d.tick.Step(ctx)
	if err != nil {
		t.Fatalf("the tick after the crash: %v", err)
	}
	if (rep.Outcome == orchestrator.CycleEmpty || rep.Outcome == orchestrator.CycleIdle) && rep.Carried == 0 {
		t.Fatalf("the recovery did nothing at all over the attempt the crash left: %+v", rep)
	}
}

// approvedItem is one work item a person has approved: the state every launch
// in this file starts from.
func approvedItem(id string, at time.Time) orchestrator.WorkItem {
	w := orchestrator.WorkItem{
		ID: id, Title: "land the daemon", Repo: "acme/app", Recipe: "standard", RigorTier: "medium",
		Brief: "Start the run the attempt records.", Phase: orchestrator.PhaseQueued,
	}
	w.Approved = &orchestrator.Approval{By: "owner", At: at.Add(-time.Minute), SpecDigest: specDigest(w), Attempts: orchestrator.ApprovalAttempts}
	return w
}

// specDigest is the digest an approval's own item carries: what the item
// carries is what a person approved, and an approval that pins another one is
// one no attempt may start under.
func specDigest(w orchestrator.WorkItem) orchestrator.Digest { return orchestrator.SpecDigest(w) }

// serverNow is the fixture database's clock as a client reads it, which is the
// only clock a stamp under the state node comes from (D1230).
func (f *daemonFixture) serverNow(t *testing.T) time.Time {
	t.Helper()
	_, db, err := openBudget(context.Background(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	now, ok := db.ServerNow()
	if !ok {
		t.Fatal("the fixture database has no server time")
	}
	return now.UTC().Truncate(time.Millisecond)
}

// putState writes one state at the node the way this release would: encoded
// and validated, so a test's own state is held to the same rules a daemon's is.
func (f *daemonFixture) putState(t *testing.T, s orchestrator.State) {
	t.Helper()
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatalf("the state this test seeded is not one a daemon could read: %v", err)
	}
	f.db.Set(f.statePath(t), json.RawMessage(raw))
}

// state is the node as it stands.
func (f *daemonFixture) state(t *testing.T) orchestrator.State {
	t.Helper()
	lc, db, err := openBudget(context.Background(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = lc
	node, err := orchestrator.NewNode(orchestrator.NodeOptions{DB: db, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator})
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := node.Load(context.Background())
	if err != nil {
		t.Fatalf("reading the state node: %v", err)
	}
	return s
}

// item is one item of the node, and a failure when it is not there at all.
func (f *daemonFixture) item(t *testing.T, id string) orchestrator.WorkItem {
	t.Helper()
	w, ok := f.state(t).Item(id)
	if !ok {
		t.Fatalf("the node carries no work item %q", id)
	}
	return w
}

// intent is one intent of the node, and a failure when it is not there at all.
func (f *daemonFixture) intent(t *testing.T, id string) orchestrator.Intent {
	t.Helper()
	for _, it := range f.state(t).Intents {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("the node carries no intent %q", id)
	return orchestrator.Intent{}
}

// putItem replaces one item at the node, leaving the rest of the state alone.
func (f *daemonFixture) putItem(t *testing.T, w orchestrator.WorkItem) {
	t.Helper()
	s := f.state(t)
	s.WorkItems = replaceItem(s.WorkItems, w)
	f.putState(t, s)
}

func replaceItem(items []orchestrator.WorkItem, w orchestrator.WorkItem) []orchestrator.WorkItem {
	out := make([]orchestrator.WorkItem, 0, len(items))
	for _, it := range items {
		if it.ID == w.ID {
			out = append(out, w)
			continue
		}
		out = append(out, it)
	}
	return out
}

// TestPatchCancelsARunningItemOnlyWhenNothingRuns: an attempt whose run never
// started, or has ended, is one a session may cancel, and the daemon then closes
// it without a launch. One that may still start, or runs, is refused.
func TestPatchCancelsARunningItemOnlyWhenNothingRuns(t *testing.T) {
	for _, tc := range []struct {
		name          string
		started, late bool
		ended         runstore.Status
		want          bool
	}{
		{name: "never started", late: true, want: true},
		{name: "may still be starting"},
		{name: "running", started: true, late: true},
		{name: "ended", started: true, late: true, ended: runstore.StatusFailed, want: true},
		{name: "ended with work to review", started: true, late: true, ended: runstore.StatusSucceeded},
		{name: "paused", started: true, late: true, ended: runstore.StatusPaused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d, cs := crashDaemon(t, true, tc.started)
			if tc.late {
				f.db.SetClock(func() time.Time { return f.now.Add(orchestrator.ClaimTTL + time.Minute) })
			}
			if tc.ended != "" {
				if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), &runstore.Record{Status: tc.ended}); err != nil {
					t.Fatal(err)
				}
				// The container is gone, so the record alone tells a pause from an end.
				f.run.SetState(f.run.Executions()[0], backend.StateFailed)
			}
			path := patchFile(t, patchDoc(t, f.state(t).Rev, orchestrator.Op{Op: orchestrator.OpWorkItemCancel,
				Cancel: &orchestrator.CancelOp{ID: cs.item.ID, Reason: "merged by another route"}}))
			_, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
			if (err == nil) != tc.want {
				t.Fatalf("the cancel answered %v, want it taken: %v", err, tc.want)
			}
			if !tc.want {
				if got := f.item(t, cs.item.ID).Phase; got != orchestrator.PhaseRunning {
					t.Errorf("the refused cancel left the item %s", got)
				}
				return
			}
			f.recover(t, d, cs)
			if got := f.item(t, cs.item.ID); got.Phase != orchestrator.PhaseCancelled || got.Approved != nil {
				t.Errorf("after the daemon's next cycle the item is %+v", got)
			}
			if it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1)); it.Outcome == "" {
				t.Error("the attempt is still open, so the item could never be archived")
			}
			if _, err := f.runStore(t, cs.runID).ReadLaunch(context.Background()); (err == nil) != tc.started {
				t.Errorf("the launch record after the cancel: %v", err)
			}
		})
	}
}

// raceLauncher runs before inside the daemon's own launch, after the cycle read
// the state it launches from.
type raceLauncher struct {
	real   *orchestratorLauncher
	before func()
}

func (l raceLauncher) Launch(ctx context.Context, spec orchestrator.Spec, runID string) (string, error) {
	l.before()
	return l.real.Launch(ctx, spec, runID)
}

// neverStarted is an attempt past the claim window with no run under it, and the
// cancel a session sends for its item.
func neverStarted(t *testing.T, started bool) (*daemonFixture, *orchestratorDaemon, crashState, func() error) {
	t.Helper()
	f, d, cs := crashDaemon(t, true, started)
	f.db.SetClock(func() time.Time { return f.now.Add(orchestrator.ClaimTTL + time.Minute) })
	return f, d, cs, func() error {
		path := patchFile(t, patchDoc(t, f.state(t).Rev, orchestrator.Op{Op: orchestrator.OpWorkItemCancel,
			Cancel: &orchestrator.CancelOp{ID: cs.item.ID, Reason: "merged by another route"}}))
		_, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
		return err
	}
}

// TestPatchCancelDuringAReissueStartsNoRun: the daemon re-issues an attempt from
// a state it read earlier and writes nothing first, so only the run's own marker
// can stop a launch the cancel meets half way.
func TestPatchCancelDuringAReissueStartsNoRun(t *testing.T) {
	f, d, cs, cancel := neverStarted(t, false)
	if err := d.lease.Beat(context.Background()); err != nil {
		t.Fatal(err)
	}
	raced := false
	d.tick.Launcher = raceLauncher{real: f.launcher(t), before: func() {
		raced = true
		if err := cancel(); err != nil {
			t.Errorf("the cancel: %v", err)
		}
	}}
	_, _ = d.tick.Step(context.Background())
	if !raced {
		t.Fatal("the cycle re-issued nothing, so this raced nothing")
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions started for a cancelled item", n)
	}
	if got := f.item(t, cs.item.ID).Phase; got != orchestrator.PhaseCancelled {
		t.Errorf("the item is %s", got)
	}
}

// TestPatchCancelIsRefusedWhileTheRunMayStart: a launch holding its claim, one
// whose execution is up before its record is, and a platform that cannot say.
func TestPatchCancelIsRefusedWhileTheRunMayStart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		started bool
		arrange func(*testing.T, *daemonFixture, *orchestratorDaemon, crashState)
	}{
		{"a claim is held", false, func(t *testing.T, f *daemonFixture, _ *orchestratorDaemon, cs crashState) {
			if ok, _, err := f.runStore(t, cs.runID).Claim(context.Background(), "another launcher", time.Now()); err != nil || !ok {
				t.Fatalf("taking the claim: %v %v", ok, err)
			}
		}},
		{"an execution has no record yet", true, func(t *testing.T, f *daemonFixture, d *orchestratorDaemon, cs crashState) {
			dropLaunch(t, f, d, cs)
		}},
		{"only its own record says it started", true, func(t *testing.T, f *daemonFixture, d *orchestratorDaemon, cs crashState) {
			dropLaunch(t, f, d, cs)
			f.run.SetState(f.run.Executions()[0], backend.StateFailed)
			if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), &runstore.Record{Status: runstore.StatusRunning, StartedAt: f.now}); err != nil {
				t.Fatal(err)
			}
		}},
		{"its item was edited since", false, func(t *testing.T, f *daemonFixture, _ *orchestratorDaemon, cs crashState) {
			w := f.item(t, cs.item.ID)
			w.Title = "edited after the attempt began"
			f.putItem(t, w)
		}},
		{"the platform does not answer", false, func(_ *testing.T, f *daemonFixture, _ *orchestratorDaemon, _ crashState) {
			f.run.FailListWith = http.StatusForbidden
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d, cs, cancel := neverStarted(t, tc.started)
			tc.arrange(t, f, d, cs)
			if err := cancel(); err == nil {
				t.Error("the cancel was taken")
			}
			if got := f.item(t, cs.item.ID).Phase; got != orchestrator.PhaseRunning {
				t.Errorf("the refused cancel left the item %s", got)
			}
		})
	}
}

// dropLaunch deletes a run's launch record, and its claim, which alone would
// refuse the cancel.
func dropLaunch(t *testing.T, f *daemonFixture, d *orchestratorDaemon, cs crashState) {
	t.Helper()
	claim := f.runStore(t, cs.runID).ClaimKey()
	for _, key := range []string{claim, strings.TrimSuffix(claim, "launching") + "launch.json"} {
		if err := d.env.bucket.Delete(context.Background(), key); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPatchCancelsALostRunPastItsLimit: a run whose execution the platform
// deleted will never report, so once its limit passed the cancel closes its
// attempt too. One that may be running on another machine is not that.
func TestPatchCancelsALostRunPastItsLimit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		elsewhere bool
		after     time.Duration
		want      bool
	}{
		{"past its limit", false, unrecordedRunLimit + time.Minute, true},
		{"inside its limit", false, unrecordedRunLimit - time.Minute, false},
		{"another machine's", true, unrecordedRunLimit + time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, d, cs, cancel := neverStarted(t, true)
			s := f.runStore(t, cs.runID)
			l, err := s.ReadLaunch(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			dropLaunch(t, f, d, cs)
			if l.Execution += "gone"; tc.elsewhere {
				id, err := d.env.be.Codec().ParseInRegion(l.Execution, d.env.lc.Region)
				if err != nil {
					t.Fatal(err)
				}
				id.Job, id.Name = "another-machine", "a-container"
				l.Execution = backend.DockerLocalCodec().Format(id)
			}
			l.LaunchedAt = f.now
			if err := s.WriteLaunch(context.Background(), l); err != nil {
				t.Fatal(err)
			}
			f.db.SetClock(func() time.Time { return f.now.Add(tc.after) })
			if err := cancel(); (err == nil) != tc.want {
				t.Fatalf("the cancel answered %v, want it taken: %v", err, tc.want)
			}
			w, it := f.item(t, cs.item.ID), f.intent(t, orchestrator.IntentID(cs.item.ID, 1))
			if tc.want && (w.Phase != orchestrator.PhaseCancelled || it.Outcome != orchestrator.OutcomeCancelled) {
				t.Errorf("the item is %s and its attempt %q", w.Phase, it.Outcome)
			}
			if !tc.want && (w.Phase != orchestrator.PhaseRunning || it.Outcome != "") {
				t.Errorf("the refused cancel left the item %s and its attempt %q", w.Phase, it.Outcome)
			}
		})
	}
}

// TestFenceRefusesALaunchThatLeftItsRecord: a launch that ended between the
// first read and the fence has a record, and may have no claim left.
func TestFenceRefusesALaunchThatLeftItsRecord(t *testing.T) {
	f := newLauncherFixture(t)
	s := f.runStore(t, "20261225-000000-abcd")
	if fenced, err := fenceUnstarted(context.Background(), s, "20261225-000000-abcd"); err != nil || !fenced {
		t.Fatalf("a run nobody launched: %v", err)
	}
	if err := s.WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: "20261225-000000-abcd", LaunchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if fenced, err := fenceUnstarted(context.Background(), s, "20261225-000000-abcd"); err == nil || fenced {
		t.Error("a launched run was taken for one that never started")
	}
}

// TestFenceLeavesAStartingRunAlone: a launch, a hand retry included, that holds
// its claim before the fence looks is refused with no marker, so it still runs.
func TestFenceLeavesAStartingRunAlone(t *testing.T) {
	f := newLauncherFixture(t)
	s := f.runStore(t, "20261225-000000-abcd")
	if ok, _, err := s.Claim(context.Background(), "a retry", time.Now()); err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	if fenced, err := fenceUnstarted(context.Background(), s, "20261225-000000-abcd"); err == nil || fenced {
		t.Fatalf("a starting run was fenced: %v, %v", fenced, err)
	}
	if told, err := s.CancelRequested(context.Background()); err != nil || told {
		t.Errorf("a starting run was told to stop: %v, %v", told, err)
	}
}

// raceBucket runs atCancel as the cancel marker is written.
type raceBucket struct {
	*lsWidthDriver
	atCancel func()
}

func (b *raceBucket) NewTypedWriter(ctx context.Context, key, contentType string, o *driver.WriterOptions) (driver.Writer, error) {
	if strings.HasSuffix(key, "/cancel") {
		b.atCancel()
	}
	return b.lsWidthDriver.NewTypedWriter(ctx, key, contentType, o)
}

// TestFenceRefusesALaunchThatBeganSinceItsRead: a launch that takes its claim
// after the fence's first read may be past its own check of the marker.
func TestFenceRefusesALaunchThatBeganSinceItsRead(t *testing.T) {
	const id = "20261225-000000-abcd"
	ctx := context.Background()
	d := &raceBucket{lsWidthDriver: &lsWidthDriver{objects: map[string][]byte{}, width: make(chan struct{})}}
	b := blob.NewBucket(d)
	t.Cleanup(func() { _ = b.Close() })
	s := runstore.Open(b, appSlug, id)
	claimed := false
	d.atCancel = func() {
		ok, _, err := s.Claim(ctx, "a launcher", time.Now())
		if err != nil {
			t.Error(err)
		}
		claimed = ok
	}
	_, err := fenceUnstarted(ctx, s, id)
	if !claimed {
		t.Fatal("no launch began inside the fence, so this raced nothing")
	}
	if err == nil || !strings.Contains(err.Error(), "was told to stop") {
		t.Errorf("a launch that began since the read was missed: %v", err)
	}
	// Met again, it is refused at the first read, over the marker already there.
	if _, err := fenceUnstarted(ctx, s, id); err == nil || strings.Contains(err.Error(), "left alone") {
		t.Errorf("the refusal denies the stop that stands: %v", err)
	}
}

// TestPatchCancelSaysWhatItStoppedWhenTheSaveFails: the marker is written before
// the save, so a save that loses the node leaves a run stopped and an item not.
func TestPatchCancelSaysWhatItStoppedWhenTheSaveFails(t *testing.T) {
	f, _, cs, _ := neverStarted(t, false)
	path := patchFile(t, patchDoc(t, f.state(t).Rev, orchestrator.Op{Op: orchestrator.OpWorkItemCancel,
		Cancel: &orchestrator.CancelOp{ID: cs.item.ID, Reason: "merged by another route"}}))
	f.db.Deny(f.statePath(t))
	_, errOut, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err == nil || !strings.Contains(errOut, "1 run was told to stop but not cancelled here: send the patch again\n") {
		t.Errorf("the lost save answered %v and said %q", err, errOut)
	}
}

// TestAnEditedItemsLiveRunKeepsItsAttempt: a launch cut before its record leaves
// a run only the platform knows of, and the edit may even have moved the item to
// another repository. Closing the attempt would let a cancel miss that run.
func TestAnEditedItemsLiveRunKeepsItsAttempt(t *testing.T) {
	f, d, cs, cancel := neverStarted(t, true)
	dropLaunch(t, f, d, cs)
	w := f.item(t, cs.item.ID)
	w.Repo = "acme/other"
	f.putItem(t, w)
	f.recover(t, d, cs)
	if it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1)); it.Outcome != "" {
		t.Fatalf("the attempt of a live run was closed as %q", it.Outcome)
	}
	if err := cancel(); err == nil {
		t.Error("the cancel was taken while the run goes")
	}
	f.run.SetState(f.run.Executions()[0], backend.StateFailed)
	f.recover(t, d, cs)
	if it := f.intent(t, orchestrator.IntentID(cs.item.ID, 1)); it.Outcome != orchestrator.OutcomeAbandoned {
		t.Errorf("once the run ended its attempt is %q", it.Outcome)
	}
}

// loseExecution points a run's launch record at an execution the platform does
// not have.
func loseExecution(t *testing.T, f *daemonFixture, d *orchestratorDaemon, cs crashState, at time.Time) {
	t.Helper()
	s := f.runStore(t, cs.runID)
	l, err := s.ReadLaunch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dropLaunch(t, f, d, cs)
	l.Execution += "gone"
	l.LaunchedAt = at
	if err := s.WriteLaunch(context.Background(), l); err != nil {
		t.Fatal(err)
	}
}

// TestALostRunPastItsLimitIsNotAdopted: adopting it would bring back, on every
// restart, an item a person had cancelled and archived.
func TestALostRunPastItsLimitIsNotAdopted(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	loseExecution(t, f, d, cs, f.now)
	for after, want := range map[time.Duration]bool{unrecordedRunLimit - time.Minute: true, unrecordedRunLimit + time.Minute: false} {
		l := &orchestratorRunLister{lc: d.env.lc, env: d.env, mine: d.approvers(t.Context()), now: func() time.Time { return f.now.Add(after) }}
		if _, got := l.runInFlight(context.Background(), "acme/app", appSlug, cs.runID); got != want {
			t.Errorf("%s after its launch the run is in flight: %v, want %v", after, got, want)
		}
	}
}

// lateRecord writes the run's last record once its execution has been asked for,
// as a local run that ends between the two reads does.
type lateRecord struct {
	backend.Backend
	write func()
}

func (b lateRecord) Execution(ctx context.Context, name string) (backend.Execution, error) {
	b.write()
	return b.Backend.Execution(ctx, name)
}

// TestRunViewReadsTheRecordAgainWhenTheExecutionIsDeleted: a run that finished
// or paused in that moment is not a lost one, and the next read takes its record
// whole, pull request included.
func TestRunViewReadsTheRecordAgainWhenTheExecutionIsDeleted(t *testing.T) {
	for status, finished := range map[runstore.Status]bool{runstore.StatusSucceeded: true, runstore.StatusPaused: false} {
		t.Run(string(status), func(t *testing.T) {
			f, d, cs := crashDaemon(t, true, true)
			loseExecution(t, f, d, cs, f.now)
			d.env.be = lateRecord{d.env.be, func() {
				if err := f.runStore(t, cs.runID).WriteRecord(context.Background(), &runstore.Record{Status: status, PR: &runstore.PRRef{Number: 41}}); err != nil {
					t.Error(err)
				}
			}}
			for read, want := range []bool{false, finished} {
				got, err := d.tick.Runs.Runs(context.Background(), []string{cs.runID})
				if err != nil {
					t.Fatal(err)
				}
				if got[0].Finished != want || errors.Is(got[0].ExecutionErr, errExecutionDeleted) || want && got[0].PRNumber != 41 {
					t.Errorf("read %d: the run reads as %+v", read+1, got[0])
				}
			}
		})
	}
}

// TestPatchCancelStopsNothingWhenTheClaimCannotBeRead: the claim is read before
// the marker is written, so the run is left alone and nothing is said of it.
func TestPatchCancelStopsNothingWhenTheClaimCannotBeRead(t *testing.T) {
	f, d, cs, _ := neverStarted(t, false)
	// Over the size a reader takes, which is a read that fails.
	if err := d.env.bucket.WriteAll(context.Background(), f.runStore(t, cs.runID).ClaimKey(), make([]byte, runstore.MaxRecordBytes+1), nil); err != nil {
		t.Fatal(err)
	}
	path := patchFile(t, patchDoc(t, f.state(t).Rev, orchestrator.Op{Op: orchestrator.OpWorkItemCancel,
		Cancel: &orchestrator.CancelOp{ID: cs.item.ID, Reason: "merged by another route"}}))
	_, errOut, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err == nil || strings.Contains(errOut, "told to stop") {
		t.Errorf("the unreadable claim answered %v and said %q", err, errOut)
	}
	if told, err := f.runStore(t, cs.runID).CancelRequested(context.Background()); err != nil || told {
		t.Errorf("the run was told to stop: %v, %v", told, err)
	}
}
