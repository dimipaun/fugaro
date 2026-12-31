package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

func onHold() error {
	return &orchestrator.LaunchHeld{By: "a hold on new runs", Err: errors.New("new runs are on hold"), CycleGoesOn: true, NewRuns: true}
}

// heldNow is ClearSince while a hold stands on every repository.
func heldNow(now orchestrator.ServerNow) func(string) time.Time {
	return func(string) time.Time { at, _ := now(); return at }
}

func clearFrom(at time.Time, repos *[]string) func(string) time.Time {
	return func(repo string) time.Time {
		*repos = append(*repos, repo)
		return at
	}
}

func TestHoldKeepsTheItem(t *testing.T) {
	now := o6Now()
	h := newSweep(t, newHarness(t, readyNode(t, now, "wi-1", now.Add(-time.Minute)), now, sweepRun), now)
	held := map[string]error{"wi-1": onHold()}
	h.tick.Launcher = checkingLauncher{h.launcher, held}
	h.tick.ClearSince = heldNow(h.clock.now)
	for range 3 {
		if err := h.cycle(48 * time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	s := h.state()
	if w, _ := s.Item("wi-1"); w.Phase != orchestrator.PhaseQueued || w.Attempts != 0 || len(s.Intents) != 0 || len(s.Decisions) != 0 {
		t.Fatalf("item %+v, intents %+v, decisions %+v", w, s.Intents, s.Decisions)
	}
	delete(held, "wi-1")
	if err := h.cycle(time.Minute); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.launcher.started, []string{sweepRun}) {
		t.Errorf("started %v once the hold ends", h.launcher.started)
	}
}

func TestHoldOfOneRepoStartsAnother(t *testing.T) {
	now := o6Now()
	at := now.Add(-time.Minute)
	h := newHarness(t, o6Node(t, now, unreadableRepoItem("wi-1", "owner/repo", at), unreadableRepoItem("wi-2", "other/place", at)), now,
		"20261107-120000-aaaa")
	h.tick.Launcher = checkingLauncher{h.launcher, map[string]error{"wi-1": onHold()}}
	h.step()
	if !slices.Equal(h.launcher.started, []string{"20261107-120000-aaaa"}) || h.launcher.specs[0].Repo != "other/place" {
		t.Errorf("started %v for %+v, want the other repository's item", h.launcher.started, h.launcher.specs)
	}
}

type countedPRs struct{ asked []string }

func (c *countedPRs) PRNumber(_ context.Context, runID string) (int, bool, error) {
	c.asked = append(c.asked, runID)
	return 0, false, nil
}

type noLabelers struct{}

func (noLabelers) LabelerFor(context.Context, string) (gitprov.Labeler, error) {
	return nil, errors.New("no host")
}

func TestHoldKeepsTheCycleGoing(t *testing.T) {
	now := o6Now()
	const oldRun = "20261106-090000-aaaa"
	old, oldIntent := o6OpenItem("wi-old", oldRun, now.Add(-30*time.Hour), now.Add(-20*time.Hour))
	review, reviewIntent := mergeReviewItem("wi-review", mergeRepo, mergeRunA, now.Add(-time.Hour))
	queued := o6Item("wi-new", orchestrator.PhaseQueued, now.Add(-time.Minute))
	h := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{old, review, queued},
		[]orchestrator.Intent{oldIntent, reviewIntent}), now)
	h.tick.Launcher = checkingLauncher{h.launcher, map[string]error{"wi-new": onHold()}}
	h.tick.ClearSince = heldNow(h.clock.now)
	h.reader.reports = []orchestrator.RunReport{{RunID: oldRun, Started: true}, mergeReport(mergeRunA, 7)}
	h.reads.states[mergeKey(mergeRepo, 7)] = orchestrator.MergeMerged
	triage := &triageStub{}
	h.tick.Triage = orchestrator.TriageSeams{Read: triage, Act: triage, Log: triage}
	prs := &countedPRs{}
	h.tick.Labels = orchestrator.LabelSeams{Labelers: noLabelers{}, PRs: prs, Log: h.lines}
	resume := &resumeStub{}
	h.tick.Pauses = &pauseStub{paused: []orchestrator.PausedRun{pauseOfPR(t, "acme/web", oldRun, dueNode(now), "paused", 4721, orchestrator.MergeMerged)}}
	h.tick.Resume = resume

	rep, err := h.tick.Step(context.Background())
	if err != nil || rep.Outcome == orchestrator.CycleFailed || rep.Held != 1 || len(h.launcher.asked) != 0 {
		t.Fatalf("report %+v, %v, launches %v", rep, err, h.launcher.asked)
	}
	if h.mergePhase("wi-review") != orchestrator.PhaseDone || rep.Triaged != 1 || len(prs.asked) == 0 || len(resume.closed) != 1 {
		t.Errorf("merge %s, triaged %d, labels asked %v, closed %d", h.mergePhase("wi-review"), rep.Triaged, prs.asked, len(resume.closed))
	}
}

func TestHoldReissueIsNotCounted(t *testing.T) {
	h := openSweep(t, time.Hour)
	h.launcher.refuse = onHold()
	h.tick.ClearSince = heldNow(h.clock.now)
	for range 5 {
		if err := h.cycle(24 * time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	s := h.state()
	if w, _ := s.Item("wi-1"); w.Phase != orchestrator.PhaseRunning || s.Intents[0].Outcome != "" || len(h.node().Refused) != 0 || len(h.questions()) != 0 {
		t.Errorf("item %s, intent %+v, counts %+v, questions %+v", w.Phase, s.Intents[0], h.node().Refused, h.questions())
	}
}

func TestReissueRefusalsGetADeadlineAfterAHold(t *testing.T) {
	h := openSweep(t, 72*time.Hour)
	h.launcher.refuse = errors.New("the task no longer parses")
	lifted := h.clock.at
	var asked []string
	h.tick.ClearSince = clearFrom(lifted, &asked)
	for _, d := range []time.Duration{time.Minute, time.Minute, time.Minute, 12*time.Minute - time.Second} {
		if err := h.cycle(d); err == nil {
			t.Fatal("a refusal did not end the cycle")
		}
		if it := h.state().Intents[0]; it.Outcome != "" {
			t.Fatalf("%s after the hold the attempt is %q", h.clock.at.Sub(lifted), it.Outcome)
		}
	}
	if err := h.cycle(time.Second); err != nil {
		t.Fatal(err)
	}
	s := h.state()
	if s.Intents[0].Outcome != orchestrator.OutcomeAbandoned {
		t.Errorf("a whole deadline after the hold the attempt is %q", s.Intents[0].Outcome)
	}
	if len(asked) == 0 || asked[0] != s.WorkItems[0].Repo {
		t.Errorf("asked about %v, want the item's repository", asked)
	}
}

func TestHeldFollowUpsAreSaidOnce(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	f.refuse = fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, onHold())
	if rep := h.step(); rep.BusyErr != nil || len(rep.HeldErrs) != 1 || rep.HeldErrs[0].Error() != "new runs are on hold" {
		t.Errorf("a held follow-up: busy %v, held %v", rep.BusyErr, rep.HeldErrs)
	}
	l, r, _ := refusedItem(t)
	r.launchErr = f.refuse
	if rep := l.step(); rep.LadderErr != nil || len(rep.HeldErrs) != 1 || rep.HeldErrs[0].Error() != "new runs are on hold" {
		t.Errorf("a held ladder: ladder %v, held %v", rep.LadderErr, rep.HeldErrs)
	}
}

// Only a hold is every launch's one cause: any other wait keeps its item.
func TestPoolHeldFollowUpsKeepTheirOwnLine(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	f.refuse = fmt.Errorf("wi-1: %w: %w", orchestrator.ErrFollowUpBusy, heldPool())
	if rep := h.step(); rep.BusyErr == nil || !strings.Contains(rep.BusyErr.Error(), "wi-1: ") || len(rep.HeldErrs) != 0 {
		t.Errorf("a follow-up with no pool: busy %v, held %v", rep.BusyErr, rep.HeldErrs)
	}
	l, r, _ := refusedItem(t)
	r.launchErr = fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, heldPool())
	if rep := l.step(); rep.LadderErr == nil || !strings.Contains(rep.LadderErr.Error(), "wi-1: ") || len(rep.HeldErrs) != 0 {
		t.Errorf("a ladder with no pool: ladder %v, held %v", rep.LadderErr, rep.HeldErrs)
	}
}

func TestBusyFollowUpGetsADayAfterAHold(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	f.refuse = fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, onHold())
	h.step()
	h.clock.at = o6Now().Add(72 * time.Hour)
	var asked []string
	for _, clear := range []time.Duration{0, -time.Hour, -24*time.Hour + time.Second} {
		h.tick.ClearSince = clearFrom(h.clock.at.Add(clear), &asked)
		h.step()
		if it := h.state().Intents[1]; it.Outcome != "" {
			t.Fatalf("clear since %s: the attempt is %q", clear, it.Outcome)
		}
	}
	h.tick.ClearSince = clearFrom(h.clock.at.Add(-24*time.Hour), &asked)
	h.step()
	s := h.state()
	if w := s.WorkItems[0]; w.Phase != orchestrator.PhaseBlocked || s.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
		t.Fatalf("a day after the hold: item %+v, intent %+v", w, s.Intents[1])
	}
	if asked[0] != s.WorkItems[0].Repo {
		t.Errorf("asked about %q, want the item's repository", asked[0])
	}
}

func TestLadderHeldIsNotAsked(t *testing.T) {
	h, l, now := refusedItem(t)
	l.launchErr = fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, onHold())
	at := func(d time.Duration) {
		h.tick.Now = clockAt(now.Add(d))
		h.step()
	}
	h.tick.ClearSince = func(string) time.Time { at, _ := h.tick.Now(); return at }
	for _, d := range []time.Duration{0, 48 * time.Hour, 72 * time.Hour} {
		at(d)
	}
	var asked []string
	h.tick.ClearSince = clearFrom(now.Add(72*time.Hour), &asked)
	at(95 * time.Hour)
	if n := len(h.state().Decisions); n != 0 {
		t.Fatalf("asked %d times within a day of the hold", n)
	}
	at(96 * time.Hour)
	if _, ok := h.state().Decision("wi-1-escalation"); !ok {
		t.Fatal("still busy a day after the hold, and nobody was asked")
	}
	if w, _ := h.state().Item("wi-1"); len(asked) == 0 || asked[0] != w.Repo {
		t.Errorf("asked about %v, want the item's repository", asked)
	}
}

func TestLadderHeldPoolIsStillAsked(t *testing.T) {
	h, l, now := refusedItem(t)
	l.launchErr = fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, heldPool())
	for _, d := range []time.Duration{0, 24 * time.Hour} {
		h.tick.Now = clockAt(now.Add(d))
		h.step()
	}
	if _, ok := h.state().Decision("wi-1-escalation"); !ok {
		t.Fatal("a missing pool was not asked about after a day")
	}
}

func TestLadderRunHeldIsNotAsked(t *testing.T) {
	for name, tc := range map[string]struct {
		clear time.Duration
		asks  bool
	}{"on hold": {0, false}, "a day after": {-24 * time.Hour, true}} {
		t.Run(name, func(t *testing.T) {
			h, l, now := refusedItem(t)
			read := reading(rigor.Pro, time.Hour, headA)
			read.Running, read.RunningSince = "20261107-110000-c0de", now.Add(-72*time.Hour)
			l.reads["wi-1"] = read
			var asked []string
			h.tick.ClearSince = clearFrom(now.Add(tc.clear), &asked)
			h.step()
			if _, ok := h.state().Decision("wi-1-escalation"); ok != tc.asks {
				t.Errorf("asked %v, want %v", ok, tc.asks)
			}
		})
	}
}

// A run that cannot be read keeps its slot for as long as a hold stands.
func TestLadderUnreadRunKeepsItsSlotUnderAHold(t *testing.T) {
	for name, tc := range map[string]struct {
		clear  time.Duration
		starts int
	}{"on hold": {0, 0}, "a day after": {-24 * time.Hour, 1}} {
		t.Run(name, func(t *testing.T) {
			h, l, now := refusedItem(t)
			h.tick.Caps.MaxRunning = 1
			read := reading(rigor.Pro, time.Hour, headA)
			read.Running = "20261107-110000-c0de"
			l.reads["wi-1"] = read
			h.step()
			l.readErr = errors.New("the host did not answer")
			later := now.Add(72 * time.Hour)
			h.tick.Now = clockAt(later)
			var asked []string
			h.tick.ClearSince = clearFrom(later.Add(tc.clear), &asked)
			h.step()
			s, etag, err := h.node.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s.WorkItems = append(s.WorkItems, o6Item("wi-2", orchestrator.PhaseQueued, now))
			if err := h.node.Save(t.Context(), s, etag); err != nil {
				t.Fatal(err)
			}
			h.step()
			if got := len(h.launcher.started); got != tc.starts {
				t.Errorf("started %d, want %d", got, tc.starts)
			}
		})
	}
}

// The stamp is the head's first wait, here for CI, and the hold comes after it.
func TestLadderMergeWaitLeavesOutAHold(t *testing.T) {
	now := o6Now()
	m := landable(t, now, mergeJudgeRun)
	unjudged := mergePass(headA)
	unjudged.JudgeRun, unjudged.JudgeScored, unjudged.Verdict = "", false, runstore.MergeJudge{}
	m.reader.reads["wi-1"] = unjudged
	act := func(at time.Time) {
		t.Helper()
		m.setClock(at)
		m.act("wi-1", r3Step(escalation.CeilingAutoMerge), escalation.ReasonR2Clean, r3Read(headA))
	}
	waiting := "ladder-r3-wait-" + headA[:8]
	m.host.checks = []gitprov.CheckRun{{Status: "pending"}}
	act(now)
	m.host.checks = mergeGreen()

	m.seams.ClearSince = heldNow(func() (time.Time, bool) { return m.now, true })
	m.stub.launchErr = fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, onHold())
	m.setClock(now.Add(time.Hour))
	if _, err := m.seams.Beyond()(t.Context(), m.item("wi-1"), r3Step(escalation.CeilingAutoMerge), escalation.ReasonR2Clean, r3Read(headA)); !errors.Is(err, orchestrator.ErrFollowUpBusy) {
		t.Fatalf("the judge's launch on hold: %v", err)
	}

	lifted := now.Add(25 * time.Hour)
	var asked []string
	m.seams.ClearSince = clearFrom(lifted, &asked)
	m.stub.launchErr = nil
	act(lifted)
	if len(m.stub.launched) != 1 {
		t.Fatalf("launched %+v, want the judge", m.stub.launched)
	}
	for _, d := range []time.Duration{time.Minute, 6 * time.Hour} {
		act(lifted.Add(d))
		waitedOut(t, m, headA, waiting, string(orchestrator.GateJudgeSpent))
	}
	if len(asked) == 0 || asked[0] != m.item("wi-1").Repo {
		t.Errorf("asked about %v, want the item's repository", asked)
	}
	act(lifted.Add(6*time.Hour + time.Minute))
	refusedAt(t, m, headA, waiting, string(orchestrator.GateJudgeSpent))
}
