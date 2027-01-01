package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"

	"google.golang.org/api/googleapi"
)

const sweepRun = "20261107-090000-abcd"

// sweepHarness is a tick with the health node behind its sweep, and a clock.
type sweepHarness struct {
	*harness
	clock  *mergeClock
	health *orchestrator.DaemonHealth
}

func newSweep(t *testing.T, h *harness, now time.Time) *sweepHarness {
	t.Helper()
	clock := &mergeClock{at: now}
	health := orchestrator.NewDaemonHealth(rtdbClient(t, h.db), daemonID, &stubLease{held: true}, clock.now)
	h.tick.Now, h.tick.SweepStore = clock.now, health
	return &sweepHarness{harness: h, clock: clock, health: health}
}

// cycle is one cycle after d, with the health write the daemon makes. The
// cycle's own error is the caller's.
func (h *sweepHarness) cycle(d time.Duration) error {
	h.t.Helper()
	h.clock.at = h.clock.at.Add(d)
	_, err := h.tick.Step(context.Background())
	if werr := h.health.Cycle(context.Background(), err, h.tick.States(), nil, h.tick.Sweep()); werr != nil {
		h.t.Fatal(werr)
	}
	return err
}

func (h *sweepHarness) node() orchestrator.Health {
	h.t.Helper()
	n, _, err := orchestrator.ReadHealth(context.Background(), rtdbClient(h.t, h.db), daemonID)
	if err != nil {
		h.t.Fatal(err)
	}
	return n
}

func (h *sweepHarness) waiting(id string) orchestrator.WaitingItem {
	h.t.Helper()
	for _, w := range h.node().Waiting {
		if w.Item == id {
			return w
		}
	}
	h.t.Fatalf("health does not list %s as waiting: %+v", id, h.node().Waiting)
	return orchestrator.WaitingItem{}
}

// questions is the sweep's open questions on the state node.
func (h *sweepHarness) questions() []orchestrator.Decision {
	h.t.Helper()
	var out []orchestrator.Decision
	for _, d := range h.state().Decisions {
		if orchestrator.OverdueQuestion(d.ID) && !d.Resolved() {
			out = append(out, d)
		}
	}
	return out
}

func (h *sweepHarness) answer(id string) {
	h.t.Helper()
	s, etag, err := h.node0().Load(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	s = mustApply(h.t, s, orchestrator.Person, "owner", h.clock.at, orchestrator.Op{
		Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{ID: id, Answer: "stopped it"},
	})
	if err := h.node0().Save(context.Background(), s, etag); err != nil {
		h.t.Fatal(err)
	}
}

func (h *sweepHarness) node0() *orchestrator.Node { return h.harness.node }

func openSweep(t *testing.T, intentAge time.Duration) *sweepHarness {
	t.Helper()
	now := o6Now()
	w, it := o6OpenItem("wi-1", sweepRun, now.Add(-intentAge), now.Add(-intentAge))
	return newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now), now)
}

func TestSweepAbandonsAfterThreeReissues(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = errors.New("the task no longer parses")
	for range 2 {
		if err := h.cycle(time.Minute); err == nil {
			t.Fatal("an unknown refusal did not end the cycle")
		}
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning {
		t.Fatalf("the item is %s after two refusals", w.Phase)
	}
	if err := h.cycle(time.Minute); err != nil {
		t.Fatalf("the third refusal ended the cycle: %v", err)
	}
	s := h.state()
	w, _ := s.Item("wi-1")
	if w.Phase != orchestrator.PhaseFailed || !strings.Contains(w.Note, "no longer parses") || s.Intents[0].Outcome != orchestrator.OutcomeAbandoned {
		t.Fatalf("the item is %s (%q), its attempt %q", w.Phase, w.Note, s.Intents[0].Outcome)
	}
	// Recovery kept the run id, and nothing new starts under the approval.
	h.launcher.refuse = nil
	if err := h.cycle(time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, id := range h.launcher.asked {
		if id != sweepRun {
			t.Errorf("a launch asked for %s", id)
		}
	}
	if len(h.launcher.asked) != 3 || len(h.node().Refused) != 0 {
		t.Errorf("asked %v, counts left %+v", h.launcher.asked, h.node().Refused)
	}
}

// A cancelled run never starts, so its first refusal ends it, and the cycle goes on.
func TestSweepAbandonsACancelledRunAtOnce(t *testing.T) {
	now := o6Now()
	w, it := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
	other := workItemOf("wi-2")
	other.Repo = "acme/other"
	other = o6ApprovedBy(other, now.Add(-time.Hour))
	h := newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{w, other}, []orchestrator.Intent{it}), now, "20261107-100000-bbbb"), now)
	h.launcher.refuseRepos = map[string]error{w.Repo: fmt.Errorf("run abcd: %w", runstore.ErrCancelled)}
	if err := h.cycle(time.Minute); err != nil {
		t.Fatalf("the refusal ended the cycle: %v", err)
	}
	s := h.state()
	w, _ = s.Item("wi-1")
	if w.Phase != orchestrator.PhaseFailed || !strings.Contains(w.Note, "it was cancelled") || s.Intents[0].Outcome != orchestrator.OutcomeAbandoned {
		t.Errorf("the item is %s (%q), its attempt %q", w.Phase, w.Note, s.Intents[0].Outcome)
	}
	if next, _ := s.Item("wi-2"); next.Phase != orchestrator.PhaseRunning {
		t.Errorf("the next approved item is %s", next.Phase)
	}
}

// A fence that fails after it stopped the run is met again as a launch refused
// for that stop, over a restart too, and the note names what came before it.
func TestSweepNamesTheCauseBeforeTheStop(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = errors.New("the task no longer parses")
	fence := errors.New("starting")
	h.tick.Fence = func(context.Context, string, string) (bool, error) { return true, fence }
	for range 3 {
		_ = h.cycle(time.Minute)
	}
	old := h.tick
	h.tick = &orchestrator.Tick{Store: old.Store, Runs: old.Runs, Launcher: old.Launcher, Mint: old.Mint, Caps: old.Caps, Now: old.Now, Notifier: old.Notifier, SweepStore: old.SweepStore, Fence: old.Fence}
	h.launcher.refuse, fence = errors.New("the run was cancelled"), nil
	_ = h.cycle(time.Minute)
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseFailed || !strings.Contains(w.Note, "no longer parses") || strings.Contains(w.Note, "cancelled") {
		t.Errorf("the item is %s (%q)", w.Phase, w.Note)
	}
}

// A fence that wrote no stop settles nothing, so the note names the last refusal.
func TestSweepNamesTheLastCauseWithoutAStop(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = errors.New("the image is missing")
	fence := errors.New("starting")
	h.tick.Fence = func(context.Context, string, string) (bool, error) { return fence == nil, fence }
	for range 3 {
		_ = h.cycle(time.Minute)
	}
	h.launcher.refuse, fence = errors.New("the task no longer parses"), nil
	_ = h.cycle(time.Minute)
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseFailed || !strings.Contains(w.Note, "no longer parses") {
		t.Errorf("the item is %s (%q)", w.Phase, w.Note)
	}
}

func TestSweepAbandonsAfterThreeReissuesOnlyWhenNothingStarted(t *testing.T) {
	for name, set := range map[string]func(*sweepHarness){
		"a run recorded meanwhile": func(h *sweepHarness) { h.tick.Runs = &lateRun{after: 3} },
		"an execution with no record": func(h *sweepHarness) {
			h.tick.Executions = executions{going: true}
		},
		"executions unreadable": func(h *sweepHarness) { h.tick.Executions = executions{err: errors.New("no list")} },
		"the fence says it may start": func(h *sweepHarness) {
			h.tick.Fence = func(context.Context, string, string) (bool, error) { return false, errors.New("starting") }
		},
		"before the deadline": func(h *sweepHarness) { h.clock.at = h.clock.at.Add(-50 * time.Minute) },
	} {
		t.Run(name, func(t *testing.T) {
			h := openSweep(t, time.Hour)
			h.launcher.refuse = errors.New("the task no longer parses")
			set(h)
			for range 3 {
				_ = h.cycle(time.Second)
			}
			if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning {
				t.Errorf("the item is %s (%q)", w.Phase, w.Note)
			}
		})
	}
}

// lateRun reports the run started from its after-th read on.
type lateRun struct{ after, reads int }

func (r *lateRun) Runs(_ context.Context, ids []string) ([]orchestrator.RunReport, error) {
	r.reads++
	var out []orchestrator.RunReport
	for _, id := range ids {
		out = append(out, orchestrator.RunReport{RunID: id, Started: r.reads > r.after})
	}
	return out, nil
}

type executions struct {
	going bool
	err   error
}

func (e executions) RunGoing(context.Context, string) (bool, error) {
	return e.going, e.err
}

func TestSweepUnreadableExecutionGoesToAPerson(t *testing.T) {
	h := openSweep(t, time.Hour)
	end := h.clock.at
	h.reader.reports = []orchestrator.RunReport{{RunID: sweepRun, Started: true, Deadline: end, ExecutionErr: errors.New("the platform no longer has its execution")}}
	if err := h.cycle(14 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if q := h.questions(); len(q) != 0 {
		t.Fatalf("asked before the deadline: %+v", q)
	}
	for range 2 {
		if err := h.cycle(time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	q := h.questions()
	if len(q) != 1 || q[0].WaitingOn != orchestrator.OnPerson || !strings.Contains(q[0].Question, "no longer has its execution") {
		t.Fatalf("questions %+v", q)
	}
	if n := h.node().NeedsPerson; len(n) != 1 || n[0].ID != "wi-1" || !strings.Contains(n[0].Action, q[0].ID) {
		t.Errorf("health needs %+v", n)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning {
		t.Fatalf("the item was moved to %s with nobody asked", w.Phase)
	}
	h.answer(q[0].ID)
	if err := h.cycle(time.Minute); err != nil {
		t.Fatal(err)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseFailed {
		t.Errorf("the item is %s after the answer", w.Phase)
	}
	// Abandoned is a run that never started, and the landing gate reads it so.
	if it := h.state().Intents[0]; it.Outcome != orchestrator.OutcomeCancelled {
		t.Errorf("a run that started ended %s", it.Outcome)
	}
	if len(h.launcher.asked) != 0 {
		t.Errorf("a launch followed: %v", h.launcher.asked)
	}
}

func TestSweepUnreadableExecutionQuestionClosesWhenTheRunReports(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.reader.reports = []orchestrator.RunReport{{RunID: sweepRun, Started: true, Deadline: h.clock.at, ExecutionErr: errors.New("gone")}}
	if err := h.cycle(time.Hour); err != nil || len(h.questions()) != 1 {
		t.Fatalf("%v, questions %+v", err, h.questions())
	}
	h.reader.reports[0].Finished, h.reader.reports[0].Outcome = true, orchestrator.OutcomeSucceeded
	if err := h.cycle(time.Minute); err != nil || len(h.questions()) != 0 {
		t.Fatalf("%v, questions %+v", err, h.questions())
	}
}

// An answer about a run that still goes ends nothing, even once it cannot be
// read.
func TestSweepUnreadableExecutionNeedsItsOwnAnswer(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.reader.reports = []orchestrator.RunReport{{RunID: sweepRun, Started: true, Deadline: h.clock.at}}
	if err := h.cycle(time.Hour); err != nil || len(h.questions()) != 1 {
		t.Fatalf("%v, questions %+v", err, h.questions())
	}
	h.answer(h.questions()[0].ID)
	h.reader.reports[0].ExecutionErr = errors.New("gone")
	if err := h.cycle(time.Minute); err != nil {
		t.Fatal(err)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning || len(h.questions()) != 1 {
		t.Errorf("the item is %s, questions %+v", w.Phase, h.questions())
	}
}

func TestSweepReviewOnlyReports(t *testing.T) {
	now := o6Now()
	w, it := mergeReviewItem("wi-1", mergeRepo, mergeRunA, now.Add(-time.Hour))
	m := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	m.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
	m.reads.open[mergeRepo] = map[int]bool{12: true}
	h := newSweep(t, m.harness, now)
	if err := h.cycle(0); err != nil || h.waiting("wi-1").Overdue {
		t.Fatalf("%v, %+v", err, h.waiting("wi-1"))
	}
	reads := len(m.reads.lists)
	if err := h.cycle(time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := h.waiting("wi-1"); !got.Overdue || got.State != orchestrator.WaitReview || got.Reason != "its pull request is open" {
		t.Errorf("waiting %+v", got)
	}
	if got, _ := h.state().Item("wi-1"); got.Phase != orchestrator.PhaseReview || len(h.questions()) != 0 || len(m.reads.lists) != reads+1 {
		t.Errorf("the item is %s, questions %+v, reads %v", got.Phase, h.questions(), m.reads.lists)
	}
}

func TestSweepReachesPlanNodes(t *testing.T) {
	now := o6Now()
	for _, shard := range []orchestrator.Shard{orchestrator.PlanShard("orders"), orchestrator.ShardBacklog} {
		t.Run(string(shard), func(t *testing.T) {
			h := newSweep(t, newHarness(t, o6Node(t, now), now), now)
			w, it := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
			gone, goneIt := o6OpenItem("wi-2", "20261107-090001-abcd", now.Add(-time.Hour), now.Add(-time.Hour))
			node := h.withShard(t, shard, tickState(t, now, []orchestrator.WorkItem{w, gone}, []orchestrator.Intent{it, goneIt}))
			h.reader.reports = []orchestrator.RunReport{{RunID: goneIt.RunID, Started: true, Deadline: now.Add(-time.Hour), ExecutionErr: errors.New("gone")}}
			h.launcher.refuse = errors.New("the task no longer parses")
			for range 3 {
				_ = h.cycle(time.Minute)
			}
			if got, _ := shardState(t, node).Item("wi-1"); got.Phase != orchestrator.PhaseFailed {
				t.Errorf("wi-1 is %s", got.Phase)
			}
			// The state node is the one a person can answer on.
			q := h.questions()
			if len(q) != 1 {
				t.Fatalf("questions %+v", q)
			}
			h.answer(q[0].ID)
			if err := h.cycle(time.Minute); err != nil {
				t.Fatal(err)
			}
			if got, _ := shardState(t, node).Item("wi-2"); got.Phase != orchestrator.PhaseFailed {
				t.Errorf("wi-2 is %s after the answer", got.Phase)
			}
		})
	}
}

func TestSweepHeldWorkIsNotOverdue(t *testing.T) {
	pause := orchestrator.Decision{ID: orchestrator.BreakerDecisionID + "-x", Question: "q", WaitingOn: orchestrator.OnPerson, At: o6Now()}
	for name, tc := range map[string]struct {
		set   func(*sweepHarness)
		state func(*orchestrator.State)
		by    string
	}{
		"a breaker": {by: "the github breaker", set: func(h *sweepHarness) {
			h.tick.Breakers = &orchestrator.Breakers{Now: func() time.Time { return h.clock.at }, Forge: otherForge}
			h.launcher.refuse = github502()
		}},
		"a cap": {by: "a cap", set: func(h *sweepHarness) {
			h.tick.Caps = withCaps(func(c *orchestrator.Caps) { c.MaxRunning = 0 })
		}},
		"a full project": {by: "a full project", set: func(h *sweepHarness) {
			h.launcher.refuse = &orchestrator.LaunchHeld{By: "a full project", Err: errors.New("1 runs active; max_parallel is 1")}
		}},
		"a pool, for a week": {by: "a pool", set: func(h *sweepHarness) {
			h.launcher.refuse = heldPool()
			for range 7 {
				_ = h.cycle(24 * time.Hour)
				if h.waiting("wi-1").Overdue || len(h.questions()) != 0 {
					h.t.Fatalf("a pool's hold was asked about: %+v", h.questions())
				}
			}
		}},
		"a pause":          {by: "a question", state: func(s *orchestrator.State) { s.Decisions = append(s.Decisions, pause) }},
		"a claim":          {by: "another orchestrator", set: func(h *sweepHarness) { h.tick.Claims = heldElsewhere{} }},
		"another approver": {by: "a daemon of owner", set: func(h *sweepHarness) { h.tick.Caps.Approvers = []string{"someone@example.com"} }},
		"the switch":       {by: "switched off", set: func(h *sweepHarness) { h.tick.Caps.KillSwitch = true }},
		"a person's hold": {by: "a person", state: func(s *orchestrator.State) {
			s.Facts = map[string]orchestrator.Fact{orchestrator.HoldFactKey("wi-1"): {Value: "wait", By: orchestrator.Person}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			s := readyNode(t, now, "wi-1", now.Add(-time.Minute))
			if tc.state != nil {
				tc.state(&s)
			}
			h := newSweep(t, newHarness(t, s, now, sweepRun, "20261107-090001-abcd"), now)
			if tc.set != nil {
				tc.set(h)
			}
			for range 6 {
				_ = h.cycle(20 * time.Minute)
			}
			if got := h.waiting("wi-1"); got.Overdue || !strings.Contains(got.HeldBy, tc.by) {
				t.Errorf("waiting %+v, want held by %s", got, tc.by)
			}
			if w, _ := h.state().Item("wi-1"); w.Phase == orchestrator.PhaseFailed || len(h.questions()) != 0 || len(h.node().Refused) != 0 {
				t.Errorf("the item is %s, questions %+v, counts %+v", w.Phase, h.questions(), h.node().Refused)
			}
		})
	}
}

// A ready item nothing holds goes to a person, and the time it was held does
// not count.
func TestSweepHeldWorkIsNotOverdueUntilItIsFree(t *testing.T) {
	now := o6Now()
	h := newSweep(t, newHarness(t, readyNode(t, now, "wi-1", now.Add(-time.Minute)), now, sweepRun, "20261107-090001-abcd"), now)
	h.tick.Caps.KillSwitch = true
	for range 3 {
		_ = h.cycle(time.Hour)
	}
	h.tick.Caps.KillSwitch = false
	h.tick.Claims = brokenClaims{}
	_ = h.cycle(time.Minute)
	if len(h.questions()) != 0 {
		t.Fatalf("asked as soon as the hold ended: %+v", h.questions())
	}
	for range 3 {
		_ = h.cycle(10 * time.Minute)
	}
	if q := h.questions(); len(q) != 1 || !strings.Contains(q[0].Question, "wi-1 is approved and did not start") {
		t.Errorf("questions %+v, waiting %+v", q, h.node().Waiting)
	}
}

// brokenClaims refuses before an intent is committed, for no reason a hold is.
type brokenClaims struct{ heldElsewhere }

func (brokenClaims) Take(context.Context, orchestrator.ItemRef) (bool, error) {
	return false, errors.New("the claim does not decode")
}

func (c brokenClaims) TakeApproved(ctx context.Context, ref orchestrator.ItemRef, _ time.Time) (bool, error) {
	return c.Take(ctx, ref)
}

// A question the daemon closed is no answer.
func TestSweepUnreadableExecutionClosedByTheDaemonEndsNothing(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.reader.reports = []orchestrator.RunReport{{RunID: sweepRun, Started: true, Deadline: h.clock.at, ExecutionErr: errors.New("gone")}}
	for _, grace := range []string{"15m", "10h", "15m"} {
		h.tick.Deadlines = &projectpolicy.OrchestratorDeadlines{Running: grace}
		if err := h.cycle(time.Hour); err != nil {
			t.Fatal(err)
		}
		if open := len(h.questions()); grace == "10h" && open != 0 {
			t.Fatalf("%d questions stand inside the deadline", open)
		}
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning {
		t.Errorf("the item is %s", w.Phase)
	}
}

func TestSweepCountSurvivesRestart(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = errors.New("the task no longer parses")
	for n := 1; n <= 3; n++ {
		// A new daemon has only what the health node says.
		old := h.tick
		h.tick = &orchestrator.Tick{Store: old.Store, Runs: old.Runs, Launcher: old.Launcher, Mint: old.Mint, Caps: old.Caps, Now: old.Now, Notifier: old.Notifier, SweepStore: old.SweepStore}
		_ = h.cycle(time.Minute)
		if got := h.node().Refused; n < 3 && (len(got) != 1 || got[0].Count != n || got[0].Run != sweepRun) {
			t.Fatalf("after %d refusals the node holds %+v", n, got)
		}
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseFailed {
		t.Errorf("the item is %s after three refusals over three daemons", w.Phase)
	}
}

// A store that cannot be read sweeps nothing: every clock would restart.
func TestSweepCountSurvivesRestartWithAnUnreadableNode(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = errors.New("the task no longer parses")
	h.tick.SweepStore = noSweep{}
	for range 4 {
		_ = h.cycle(time.Minute)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning || h.tick.Sweep() != nil {
		t.Errorf("the item is %s, the sweep %+v", w.Phase, h.tick.Sweep())
	}
}

type noSweep struct{}

func (noSweep) LoadSweep(context.Context) (orchestrator.Sweep, error) {
	return orchestrator.Sweep{}, errors.New("no database")
}

// Another step's question about an item named overdue-something is not the
// sweep's to close.
func TestSweepLeavesOtherQuestionsAlone(t *testing.T) {
	now := o6Now()
	w := workItemOf("overdue-notices")
	w.Phase = orchestrator.PhaseBlocked
	s := o6Node(t, now, w)
	const id = "overdue-notices-upstream"
	s.Decisions = append(s.Decisions, orchestrator.Decision{ID: id, Question: "q", WaitingOn: orchestrator.OnPerson, At: now})
	h := newSweep(t, newHarness(t, s, now), now)
	if err := h.cycle(time.Hour); err != nil {
		t.Fatal(err)
	}
	if d, ok := h.state().Decision(id); !ok || d.Resolved() {
		t.Errorf("the question is %+v", d)
	}
}

func TestSweepSameItemIDInTwoNodes(t *testing.T) {
	now := o6Now()
	t.Run("running", func(t *testing.T) {
		h := openSweep(t, time.Hour)
		const other = "20261107-090001-abcd"
		w, it := o6OpenItem("wi-1", other, now.Add(-time.Hour), now.Add(-time.Hour))
		h.withShard(t, orchestrator.ShardBacklog, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}))
		for _, id := range []string{sweepRun, other} {
			h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: id, Started: true, Deadline: now, ExecutionErr: errors.New("gone")})
		}
		if err := h.cycle(time.Hour); err != nil || len(h.questions()) != 2 {
			t.Errorf("%v, questions %+v", err, h.questions())
		}
	})
	// Neither has a run to tell them apart.
	t.Run("ready", func(t *testing.T) {
		h := newSweep(t, newHarness(t, readyNode(t, now, "wi-1", now.Add(-time.Minute)), now), now)
		h.withShard(t, orchestrator.ShardBacklog, readyNode(t, now, "wi-1", now.Add(-time.Minute)))
		h.tick.Claims = pinnedClaims{}
		for range 3 {
			if err := h.cycle(time.Hour); err != nil {
				t.Fatal(err)
			}
		}
		if q := h.questions(); len(q) != 1 {
			t.Errorf("questions %+v", q)
		}
	})
}

// pinnedClaims refuses before an intent, without ending the cycle.
type pinnedClaims struct{ heldElsewhere }

func (pinnedClaims) Take(context.Context, orchestrator.ItemRef) (bool, error) {
	return false, orchestrator.ErrContextPin
}

func (c pinnedClaims) TakeApproved(ctx context.Context, ref orchestrator.ItemRef, _ time.Time) (bool, error) {
	return c.Take(ctx, ref)
}

func TestOverdueQuestionClasses(t *testing.T) {
	now := o6Now()
	const id = "overdue-running-0123456789ab-to4p80-lost"
	for _, class := range orchestrator.Classes {
		actor := orchestrator.Actor{Class: class, Name: "owner", Now: now}
		for _, add := range []string{id, "overdue-anything"} {
			s := o6Node(t, now)
			_, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{Op: orchestrator.OpDecisionAdd,
				Decision: &orchestrator.DecisionOp{ID: add, Question: "q", WaitingOn: orchestrator.OnPerson}}}}, actor)
			if may := class == orchestrator.Daemon; may != (err == nil) || !may && !errors.Is(err, orchestrator.ErrActorNotAllowed) {
				t.Errorf("a %s added %s: %v", class, add, err)
			}
		}
		s := o6Node(t, now)
		s.Decisions = append(s.Decisions, orchestrator.Decision{ID: id, Question: "q", WaitingOn: orchestrator.OnPerson, At: now})
		_, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{Op: orchestrator.OpDecisionResolve,
			Resolve: &orchestrator.ResolveOp{ID: id, Answer: "a"}}}}, actor)
		if may := class != orchestrator.DecisionAgent; may != (err == nil) || !may && !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Errorf("a %s resolved it: %v", class, err)
		}
	}
}

// TestSweepSaysAnEditedItemsRunIsNotClosed: its attempt is closed and never
// started, so the question must not promise a start.
func TestSweepSaysAnEditedItemsRunIsNotClosed(t *testing.T) {
	now := o6Now()
	w, it := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
	w.Title = "edited since"
	h := newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now), now)
	h.tick.Executions = executions{going: true}
	if err := h.cycle(time.Minute); err != nil {
		t.Fatal(err)
	}
	q := h.questions()
	if len(q) != 1 || !strings.Contains(q[0].Question, "closes by itself") || strings.Contains(q[0].Question, "starts") {
		t.Errorf("asked %+v", q)
	}
}

// A hold that may never lift by itself is asked about once, after a day, and
// the question closes when the run starts.
func TestSweepAsksAboutALaunchHeldForADay(t *testing.T) {
	h := openSweep(t, time.Hour)
	// A refusal counted before the hold began must not silence the question.
	h.launcher.refuse = errors.New("still in flight")
	_ = h.cycle(time.Minute)
	if n := h.node().Refused; len(n) != 1 || n[0].Count != 1 {
		t.Fatalf("counts %+v, want one refusal", n)
	}
	hold := &orchestrator.LaunchHeld{By: "an earlier launch of it", Err: errors.New("Docker does not answer"), CycleGoesOn: true, AskPerson: true}
	h.launcher.refuse = hold
	for range 24 {
		if err := h.cycle(time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	if got := h.waiting("wi-1"); got.Overdue || got.HeldBy != hold.By || len(h.questions()) != 0 {
		t.Fatalf("after 23 hours held: %+v, questions %+v", got, h.questions())
	}
	since := h.waiting("wi-1").Since
	for range 30 {
		if err := h.cycle(time.Hour); err != nil {
			t.Fatal(err)
		}
		if got := h.waiting("wi-1"); !got.Overdue || got.HeldBy != "" || !got.Since.Equal(since) {
			t.Fatalf("past a day: %+v, want overdue since %s", got, since)
		}
	}
	// An hour behind something else is not a new wait.
	for _, err := range []error{heldPool(), hold} {
		h.launcher.refuse = err
		if err := h.cycle(time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	q := h.questions()
	if len(q) != 1 || !strings.Contains(q[0].Question, "on hold for a day: Docker does not answer") {
		t.Fatalf("questions %+v, want the one", q)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseRunning || h.node().Refused[0].Count != 1 {
		t.Errorf("the item is %s, counts %+v", w.Phase, h.node().Refused)
	}
	h.launcher.refuse = nil
	for range 2 {
		if err := h.cycle(time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.questions()) != 0 {
		t.Errorf("the question stands after the start: %+v", h.questions())
	}
}

// Time spent waiting on something else is not time under a hold that asks.
func TestSweepCountsOnlyTheHoldThatAsks(t *testing.T) {
	for name, before := range map[string]error{"a pool": heldPool(), "an error": errors.New("the task no longer parses")} {
		t.Run(name, func(t *testing.T) {
			h := openSweep(t, time.Hour)
			h.launcher.refuse = before
			_ = h.cycle(time.Minute)
			_ = h.cycle(30 * time.Hour)
			h.launcher.refuse = &orchestrator.LaunchHeld{By: "an earlier launch of it", Err: errors.New("Docker does not answer"), CycleGoesOn: true, AskPerson: true}
			for range 2 {
				if err := h.cycle(time.Hour); err != nil {
					t.Fatal(err)
				}
			}
			if got := h.waiting("wi-1"); got.Overdue || got.HeldBy == "" || len(h.questions()) != 0 {
				t.Errorf("two hours in: %+v, questions %+v, want held and no question", got, h.questions())
			}
		})
	}
}

type countedExecutions struct {
	asked *int
	err   error
}

func (e countedExecutions) RunGoing(context.Context, string) (bool, error) {
	*e.asked++
	return false, e.err
}

// In an outage one abandoned attempt asks the platform, and the others are held
// by the breaker it opens. None is closed.
func TestSweepAsksAPlatformThatIsDownOnce(t *testing.T) {
	now := o6Now()
	a, ia := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
	b, ib := o6OpenItem("wi-2", "20261107-090000-bcde", now.Add(-time.Hour), now.Add(-time.Hour))
	a.Title, b.Title = "edited since", "edited since"
	h := newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ia, ib}), now), now)
	h.tick.Breakers = &orchestrator.Breakers{Now: func() time.Time { return h.clock.at }}
	asked := 0
	h.tick.Executions = countedExecutions{&asked, orchestrator.TagDep(orchestrator.DepCloudRun, &googleapi.Error{Code: 503})}
	if err := h.cycle(time.Second); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("the platform was asked %d times in one cycle, want once", asked)
	}
	for _, it := range h.state().Intents {
		if it.Outcome != "" {
			t.Errorf("the attempt %s was closed as %s", it.ID, it.Outcome)
		}
	}
}

// heldElsewhere is a claims seam another orchestrator holds every item of: what
// the plan's own actions and the step's follow-up are both refused by.
type heldElsewhere struct{ err error }

func (h heldElsewhere) Take(context.Context, orchestrator.ItemRef) (bool, error) {
	return false, h.err
}

func (c heldElsewhere) TakeApproved(ctx context.Context, ref orchestrator.ItemRef, _ time.Time) (bool, error) {
	return c.Take(ctx, ref)
}

func (heldElsewhere) Refresh(context.Context, []orchestrator.Held) error { return nil }
