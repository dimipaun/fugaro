package cli

//fugaro:labels orchestrator,launch,resume

import (
	"context"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// holdCycle is one cycle as the daemon's loop makes it, and what it said.
func (f *daemonFixture) holdCycle(t *testing.T, d *orchestratorDaemon) string {
	t.Helper()
	f.out.Reset()
	d.refreshCaps(f.ctx)
	d.launcher.newCycle()
	rep, err := d.step(f.ctx)
	if err != nil {
		t.Fatalf("a cycle under a hold failed: %v", err)
	}
	d.report(rep, err)
	return f.out.String()
}

func wantOneHoldLine(t *testing.T, said string) {
	t.Helper()
	if n := strings.Count(said, "launches wait: "+holdSays); n != 1 || strings.Contains(said, "a follow-up waits") || strings.Contains(said, "the ladder:") {
		t.Errorf("the hold was said %d times, want once and nothing else of it:\n%s", n, said)
	}
	for line := range strings.Lines(said) {
		if strings.Contains(line, "launches wait") && utf8.RuneCountInString(strings.TrimSuffix(line, "\n")) > 140 {
			t.Errorf("the line is over 140 characters: %s", line)
		}
	}
}

func (f *daemonFixture) queue(t *testing.T, items ...orchestrator.WorkItem) {
	t.Helper()
	f.putState(t, orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "keep the work moving", WorkItems: items,
	})
}

func liftHold(f *cloudFixture, path string, at time.Time) {
	f.ledgerDB.Set(path, map[string]any{"on": false, "at": at.UnixMilli()})
}

func TestDaemonHoldsANewAttempt(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	now := f.serverNow(t)
	f.queue(t, approvedItem("wi-1", now), approvedItem("wi-2", now))
	f.db.Set(budget.PathHoldGlobal, map[string]any{"on": true, "by": "dana@example.com", "at": time.Now().UnixMilli(), "reason": "Upgrading",
		"until": time.Now().AddDate(1, 0, 0).UnixMilli()})
	before := bucketFiles(t, f.cloudFixture)

	wantOneHoldLine(t, f.holdCycle(t, d))
	wantNothing(t, f.cloudFixture, before)
	s := f.state(t)
	if len(s.Intents) != 0 || len(s.Decisions) != 0 || s.WorkItems[0].Phase != orchestrator.PhaseQueued || s.WorkItems[1].Phase != orchestrator.PhaseQueued {
		t.Errorf("items %+v, intents %+v, decisions %+v", s.WorkItems, s.Intents, s.Decisions)
	}
}

func TestDaemonHoldLineIsShort(t *testing.T) {
	var out strings.Builder
	d := &orchestratorDaemon{id: "fugaro~night", out: &out, warn: &out}
	d.report(orchestrator.Report{HeldErrs: []error{launchOnHold(errors.New(strings.Repeat("r", 140)))}}, nil)
	for line := range strings.Lines(out.String()) {
		if n := utf8.RuneCountInString(strings.TrimSuffix(line, "\n")); n > 140 {
			t.Errorf("a line of %d characters: %s", n, line)
		}
	}
}

func TestDaemonStartsWhenTheHoldRunsOut(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	f.queue(t, approvedItem("wi-1", f.serverNow(t)))
	setHold(f.db, budget.PathHoldGlobal, time.Now().Add(time.Hour))
	f.holdCycle(t, d)
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d runs started on hold", n)
	}
	prev := budgetNow
	budgetNow = func() time.Time { return time.Now().Add(time.Hour + time.Minute) }
	t.Cleanup(func() { budgetNow = prev })
	said := f.holdCycle(t, d)
	if n := len(f.run.Executions()); n != 1 || strings.Contains(said, "launches wait") {
		t.Errorf("%d runs started once the hold ran out:\n%s", n, said)
	}
}

func TestDaemonChecksTheHoldFirst(t *testing.T) {
	f, _, req := followUpFixture(t)
	l := f.launcher(t)
	spec := req.Spec
	spec.PR = 8 // a chain that cannot be resolved
	if err := l.CheckLaunch(t.Context(), spec); err != nil {
		t.Fatalf("a chain that cannot be resolved is the launch's to refuse: %v", err)
	}
	setHold(f.db, budget.PathHoldRepo(appSlug), time.Time{})
	wantHeld(t, l.CheckLaunch(t.Context(), spec), `new runs of acme/app are on hold: "Upgrading" (dana, `)
	spec.Repo = "nowhere/known"
	if err := l.CheckLaunch(t.Context(), spec); err != nil {
		t.Errorf("a repository this machine cannot place: %v", err)
	}
}

func TestDaemonHeldResumeKeepsThePause(t *testing.T) {
	for name, hold := range map[string]func(r *pauseRetryRig) (lift func()){
		"the gate's": func(r *pauseRetryRig) func() {
			setHold(r.db, budget.PathHoldGlobal, time.Time{})
			return func() { liftHold(r.cloudFixture, budget.PathHoldGlobal, time.Now()) }
		},
		"the service's": func(r *pauseRetryRig) func() {
			r.grant = heldByService
			return func() { r.grant = nil }
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPauseRetryRig(t)
			l := r.launcherFor(r.d)
			l.tries = &resumeTries{}
			lift := hold(r)
			for range 3 {
				if out := r.tick(t, l); out.Resumed != 0 || len(out.Refused) != 0 {
					t.Fatalf("a held resume: %+v, want it left and nothing said", out)
				}
			}
			e, err := runstore.ReadResumeIndex(context.Background(), r.pausesBucket(t), appSlug, r.p.run)
			if err != nil || name == "the gate's" && e != nil {
				t.Errorf("the index holds %+v, %v, want nothing", e, err)
			}
			read, err := r.pauses(t, r.d, nil).Pauses(context.Background())
			if err != nil || len(read) != 1 || read[0].ResumedBy != "" {
				t.Errorf("pauses %+v, %v, want one nothing resumed", read, err)
			}
			lift()
			if out := r.tick(t, l); out.Resumed != 1 {
				t.Errorf("the first tick after the hold: %+v, want the pause resumed", out)
			}
		})
	}
}

func TestDaemonHeldFollowUpAndLadder(t *testing.T) {
	t.Run("follow-up", func(t *testing.T) {
		f := newDaemonFixture(t)
		d, _ := f.running(t, "")
		at := f.serverNow(t).Add(-72 * time.Hour)
		w := approvedItem("wi-1", at)
		w.Phase, w.RunID, w.Attempts = orchestrator.PhaseRunning, fuID, 1
		s := orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
			Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{w}, Intents: []orchestrator.Intent{{
				ID: orchestrator.IntentID(w.ID, 1), RunID: fuID, SpecDigest: orchestrator.SpecDigest(w), ApprovalAt: w.Approved.At, At: at, PR: 7}}}
		f.putState(t, s)
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		before := bucketFiles(t, f.cloudFixture)
		wantOneHoldLine(t, f.holdCycle(t, d))
		wantNothing(t, f.cloudFixture, before)
		if it := f.state(t).Intents[0]; it.Outcome != "" {
			t.Errorf("a follow-up held for three days is %q", it.Outcome)
		}
	})
	t.Run("ladder", func(t *testing.T) {
		f, _ := ladderWireFixture(t)
		// Of the repository a launch finds in the config file.
		items := []orchestrator.WorkItem{f.stalledRun(t, "acme/app", "20261101-090000-cccc"), f.stalledRun(t, "acme/app", "20261101-090000-dddd")}
		f.stalledRun(t, "acme/app", triageRunID) // the fixture's own has no whole task
		s := f.state(t)
		s.WorkItems, s.Intents = items, spent(items)
		f.putState(t, s)
		ladderOn(t, f, true)
		f.rebuild(t)
		launch := f.d.tick.Ladder.Launch
		f.stubLadder(t)
		f.d.tick.Ladder.Launch = launch
		setHold(f.db, budget.PathHoldGlobal, time.Time{})
		before := bucketFiles(t, f.cloudFixture)
		wantOneHoldLine(t, f.holdCycle(t, f.d))
		wantNothing(t, f.cloudFixture, before)
		if d := f.state(t).Decisions; len(d) != 0 {
			t.Errorf("a held ladder asked %+v", d)
		}
		for _, w := range items {
			if got := f.item(t, w.ID); got.Phase != w.Phase {
				t.Errorf("%s is %s", w.ID, got.Phase)
			}
		}
	})
}

func TestDaemonHoldClocks(t *testing.T) {
	reads := &holdReads{}
	reads.use(t)
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	refresh := func() func(string) bool {
		before := reads.n.Load()
		d.refreshCaps(f.ctx)
		if n := reads.n.Load() - before; n != 1 {
			t.Errorf("one cycle read the holds %d times for its clocks", n)
		}
		return func(repo string) bool { return time.Since(d.tick.ClearSince(repo)) < time.Minute }
	}
	if held := refresh(); held("acme/app") || held("nowhere/known") {
		t.Error("a clock stands with no hold")
	}
	setHold(f.db, budget.PathHoldRepo(appSlug), time.Time{})
	if held := refresh(); !held("acme/app") || held("nowhere/known") {
		t.Error("a repository's hold: want its own clock to stand and no other")
	}
	f.db.Set(budget.PathHold, nil)
	setHold(f.db, budget.PathHoldGlobal, time.Time{})
	// A policy that cannot be read must not leave the last cycle's holds.
	f.db.DenyRead(projectpolicy.PathRulesMarker())
	if held := refresh(); !held("acme/app") || !held("nowhere/known") {
		t.Error("the project's hold: want every clock to stand")
	}
	f.db.DenyRead("")
	f.db.Set(budget.PathHold, nil)
	reads.fail = true
	if held := refresh(); !held("acme/app") || !held("nowhere/known") {
		t.Error("holds that cannot be read: want every clock to stand")
	}
}

func TestLadderFactsLeaveOutTimeOnHold(t *testing.T) {
	f := newLadderReadFixture(t)
	for name, tc := range map[string]struct{ clear, want time.Duration }{
		"on hold": {0, 0}, "ended an hour ago": {time.Hour, time.Hour}, "ended before the run": {5 * time.Hour, 3 * time.Hour},
	} {
		var asked string
		f.triage.clearSince = func(repo string) time.Time { asked = repo; return orchestratorTestNow.Add(-tc.clear) }
		if got := f.facts(t); got.Elapsed != tc.want || asked != "acme/app" {
			t.Errorf("%s: elapsed %s of %q, want %s", name, got.Elapsed, asked, tc.want)
		}
	}
	f.triage.clearSince = func(string) time.Time { return time.Time{} }
	if got := f.facts(t); got.Elapsed != 3*time.Hour {
		t.Errorf("never on hold: elapsed %s", got.Elapsed)
	}
}

// ladderAt moves the ladder's clock, which outlives the lease.
func ladderAt(t *testing.T, f *triageFixture, at time.Time) {
	t.Helper()
	f.db.SetClock(func() time.Time { return at })
	if _, err := f.d.lease.Acquire(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.d.refreshCaps(t.Context())
}

func TestDaemonLadderClimbsToRungTwoAfterAHold(t *testing.T) {
	f, items := ladderWireFixture(t)
	ladderOn(t, f, true)
	f.rebuild(t)
	rec := f.stubLadder(t)
	f.triage.clearSince = orchestratorTriageSeams(f.d).Read.(*orchestratorTriage).clearSince
	f.step(t)
	row := f.d.tick.Ladder.Thresholds.Rows[rigor.Pro]
	later := orchestratorTestNow.Add(time.Duration((row.CeilingHours + 48) * float64(time.Hour)))
	liftHold(f.cloudFixture, budget.PathHoldGlobal, later.Add(-time.Duration(row.R2Hours*float64(time.Hour))))
	ladderAt(t, f, later)
	f.step(t) // the rebases give their slots back
	f.step(t)
	n := 0
	for _, req := range rec.launched {
		if req.Recipe == orchestrator.RecipeEscalate {
			n++
		}
	}
	if d := f.state(t).Decisions; n != len(items) || len(d) != 0 {
		t.Errorf("%d stronger passes for %d items, asked %+v", n, len(items), d)
	}
}

func TestDaemonLadderMergeWaitLeavesOutAHold(t *testing.T) {
	f := newLadderE2E(t)
	f.prov.State.Checks[triageHeadSHA] = []gitprov.CheckRun{{Status: "pending"}}
	f.cycles(4)
	liftHold(f.cloudFixture, budget.PathHoldGlobal, orchestratorTestNow.Add(25*time.Hour))
	ladderAt(t, f.triageFixture, orchestratorTestNow.Add(26*time.Hour))
	f.cycles(1)
	if d := f.state(t).Decisions; len(d) != 0 {
		t.Fatalf("asked an hour after the hold: %+v", d)
	}
	ladderAt(t, f.triageFixture, orchestratorTestNow.Add(32*time.Hour))
	f.cycles(1)
	if d := f.state(t).Decisions; len(d) != 1 || !strings.Contains(d[0].Question, "ci_unknown") {
		t.Errorf("seven hours after the hold: %+v, want the wait asked about", d)
	}
}

// The launches read the config afresh, so the clocks must know what they know.
func TestDaemonHoldClocksKnowARepositoryAddedSince(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.running(t, "")
	d.launcher.newCycle()
	lc := *d.env.lc
	lc.Repos = maps.Clone(lc.Repos)
	lc.Repos["acme/added"] = lc.Repos["acme/app"]
	fresh := &cloudEnv{lc: &lc}
	slug, err := fresh.repoSlug(withoutCheckout(f.ctx), "acme/added", checkoutOf(withoutCheckout(f.ctx), "acme/added"))
	if err != nil {
		t.Fatal(err)
	}
	setHold(f.db, budget.PathHoldRepo(slug), time.Time{})
	d.refreshCaps(f.ctx)
	d.launcher.checkEnv = fresh
	if at := d.clearSince("acme/added"); time.Since(at) > time.Minute {
		t.Errorf("clear since %s, want its clock to stand", at)
	}
	// In a cycle that checks no launch, the clock reads the config itself.
	path := os.Getenv("FUGARO_CONFIG")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	added := strings.Replace(string(raw), "repos:\n", "repos:\n  acme/added: { provider: github, workflows: [ci] }\n", 1)
	if err := os.WriteFile(path, []byte(added), 0o600); err != nil {
		t.Fatal(err)
	}
	d.launcher.newCycle()
	if at := d.clearSince("acme/added"); time.Since(at) > time.Minute {
		t.Errorf("clear since %s with no launch checked, want its clock to stand", at)
	}
}

func TestDaemonHoldMovesAPausedRunsDeadline(t *testing.T) {
	f, d, cs := crashDaemon(t, true, false)
	f.db.Set(runstore.PauseNodePath(appSlug, cs.runID), runstore.PauseNode{Launcher: "dana@example.com", ResumeAt: f.now.Add(-10 * time.Hour).UnixMilli(), Chain: cs.runID})
	deadline := func(status runstore.Status) time.Duration {
		t.Helper()
		if err := f.runStore(t, cs.runID).WriteRecord(f.ctx, &runstore.Record{Version: 1, RunID: cs.runID, Status: status, StartedAt: f.now.Add(-20 * time.Hour)}); err != nil {
			t.Fatal(err)
		}
		d.refreshCaps(f.ctx)
		reports, err := d.tick.Runs.Runs(f.ctx, []string{cs.runID})
		if err != nil {
			t.Fatal(err)
		}
		return reports[0].Deadline.Sub(f.now).Round(time.Hour)
	}
	if got := deadline(runstore.StatusPaused); got != -7*time.Hour {
		t.Errorf("no hold: the deadline is %s away", got)
	}
	setHold(f.db, budget.PathHoldRepo(appSlug), time.Time{})
	if got := deadline(runstore.StatusPaused); got != 3*time.Hour {
		t.Errorf("on hold: the deadline is %s away, want the run's whole limit", got)
	}
	if got := deadline(runstore.StatusRunning); got != -17*time.Hour {
		t.Errorf("a run in progress: the deadline is %s away, want its own", got)
	}
}

func TestLaunchHoldsWithNoDatabase(t *testing.T) {
	if got, err := launchHolds(t.Context(), &localcfg.Config{}); err != nil || got.Global != nil || len(got.Repos) != 0 {
		t.Errorf("launchHolds = %+v, %v, want none", got, err)
	}
}
