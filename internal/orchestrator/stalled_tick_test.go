package orchestrator_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/stalled"
)

// The stalled-pull-request step's tests (SF4 of docs/stalled-pr-follow-up).
//
// What they drive is the whole of the step: the reading the runs come from, the
// rule's answer, and the one act it asks for. The seams are the test's own, so
// what is pinned here is the tick and not a launcher: which pull request the
// follow-up is told to push forward, and which failure class a stop line names.

// stalledSeams is the three seams the step acts through, as a test sets them:
// one reading for every item, and the follow-ups and landings it was asked for.
type stalledSeams struct {
	read    orchestrator.StalledReading
	readErr error
	asked   []string
	launch  []orchestrator.StalledRequest
	land    []int
}

func (s *stalledSeams) StalledFacts(_ context.Context, item orchestrator.WorkItem) (orchestrator.StalledReading, error) {
	s.asked = append(s.asked, item.ID)
	return s.read, s.readErr
}

func (s *stalledSeams) LaunchStalled(_ context.Context, req orchestrator.StalledRequest) error {
	s.launch = append(s.launch, req)
	return nil
}

func (s *stalledSeams) LandStalled(_ context.Context, _ orchestrator.WorkItem, pr int) error {
	s.land = append(s.land, pr)
	return nil
}

func (s *stalledSeams) seams() orchestrator.StalledSeams {
	return orchestrator.StalledSeams{Read: s, Launch: s, Land: s}
}

// stalledOnce is a reading of one pull request whose run carried the class the
// caller names, oldest first.
func stalledOnce(pr int, classes ...failure.Class) orchestrator.StalledReading {
	read := orchestrator.StalledReading{Read: true, PRNumber: pr}
	for _, class := range classes {
		read.Runs = append(read.Runs, stalled.Run{Class: class, Outcome: runstore.OutcomeDraft})
	}
	return read
}

// TestATickFollowsAStalledPullRequestUp is the rule's launch, carried out: a
// tick over an item whose pull request is stalled starts the one follow-up the
// approval has left, and starts it told which pull request it pushes forward —
// the `--pr` no spec of the item could carry.
//
// The item's own allowance is what the follow-up spends, so the plan this cycle
// makes after the step finds no attempt for it: a step that ran beside the plan
// instead of before it would have the plain retry start the same work without
// the pull request, and the rule's answer would reach no run at all.
func TestATickFollowsAStalledPullRequestUp(t *testing.T) {
	now := o6Now()
	const followID = "20261107-120500-ff01"
	approvedAt := now.Add(-time.Hour)
	w, it := o6FailedItem("wi-1", approvedAt, now.Add(-30*time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now, followID)
	seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.Stalled != 1 {
		t.Fatalf("the tick acted on %d stalled pull request(s) where the node carries one", rep.Stalled)
	}
	if len(seams.asked) != 1 || seams.asked[0] != "wi-1" {
		t.Fatalf("the step read %v, and the node carries one item", seams.asked)
	}
	if len(seams.launch) != 1 {
		t.Fatalf("the step started %d follow-ups, and the rule asked for one", len(seams.launch))
	}
	got := seams.launch[0]
	if got.PRNumber != 42 || got.Item.ID != "wi-1" || got.RunID != followID {
		t.Errorf("the follow-up is %+v, and it is wi-1's run told to push pull request 42 forward", got)
	}
	if len(seams.land) != 0 {
		t.Errorf("the step landed %v, and the rule asked for a follow-up", seams.land)
	}
	if len(h.launcher.asked) != 0 {
		t.Errorf("the plan's own launcher was asked for %v, and the follow-up is the step's to start", h.launcher.asked)
	}
	if rep.Carried != 0 {
		t.Errorf("the plan carried %d action(s) beside the follow-up, and the intent it committed is what spends the allowance", rep.Carried)
	}
	if rep.Outcome != orchestrator.CycleProgress {
		t.Errorf("the cycle ended %q, and a follow-up started is work", rep.Outcome)
	}

	after := h.state()
	if n := len(after.Intents); n != 2 {
		t.Fatalf("the node carries %d intents, and the follow-up is the second", n)
	}
	if w1 := after.WorkItems[0]; w1.Approved != nil {
		t.Errorf("the item still carries the approval its follow-up spent")
	}
	if it2 := intentByID(t, after, "wi-1:2"); it2.RunID != followID {
		t.Errorf("the second attempt records run %q, and the follow-up was started as %q", it2.RunID, followID)
	}
	if len(h.sink.got) != 0 {
		t.Errorf("a follow-up asked a person %+v, and nothing about it waits on one", h.sink.got)
	}
}

// TestTwoVerifyTimeoutsStop is the rule's stop, recorded: two attempts at one
// pull request that failed the same way leave one line on the item naming the
// class of each attempt and the setting a person changes, and one question for
// them — and a second tick over the same stopped pull request adds nothing.
func TestTwoVerifyTimeoutsStop(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w := o6Item("wi-1", orchestrator.PhaseFailed, approvedAt)
	at := approvedAt.UTC()
	w.Approved = nil
	w.SpentApprovalAt = &at
	w.Attempts = orchestrator.ApprovalAttempts
	w.RunID = "20261107-100000-bbbb"
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, twoAttempts("wi-1", approvedAt, now.Add(-100*time.Minute), w)), now)
	seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout, failure.VerifyTimeout)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.Stalled != 1 {
		t.Fatalf("the tick acted on %d stalled pull request(s) where the node carries one", rep.Stalled)
	}
	if len(seams.launch) != 0 || len(seams.land) != 0 {
		t.Fatalf("the step started %d follow-up(s) and landed %v on a spent pull request, and the rule stops it", len(seams.launch), seams.land)
	}
	const line = "stopped: pull request 42 is stalled and will not be tried again; same_class; " +
		"attempts failed verify_timeout, verify_timeout; change workflows.*.timeouts.verify"
	after := h.state()
	w1, ok := after.Item("wi-1")
	if !ok {
		t.Fatalf("the node no longer carries wi-1")
	}
	if w1.Note != line {
		t.Errorf("the item's stop line reads\n  %q\nand it is\n  %q", w1.Note, line)
	}
	d, ok := after.Decision("wi-1-stalled")
	if !ok {
		t.Fatalf("no question was raised about wi-1, and a stop is a person's to clear")
	}
	if d.WaitingOn != orchestrator.OnPerson {
		t.Errorf("the question waits on %q, and only a person changes the setting", d.WaitingOn)
	}
	for _, want := range []string{"wi-1", "verify_timeout", "workflows.*.timeouts.verify"} {
		if !strings.Contains(d.Question, want) {
			t.Errorf("the question %q does not name %q", d.Question, want)
		}
	}
	if rep.Outcome != orchestrator.CycleProgress {
		t.Errorf("the cycle ended %q, and a stop recorded is work", rep.Outcome)
	}

	second := h.step()
	if second.Stalled != 0 {
		t.Errorf("a second tick acted on %d stopped pull request(s), and the rule's answer is recorded", second.Stalled)
	}
	if again := h.state(); len(again.Decisions) != len(after.Decisions) {
		t.Errorf("the second tick left %d question(s) where the first left %d", len(again.Decisions), len(after.Decisions))
	}
}

// TestAStalledQuestionAndALadderQuestionAreTwoNames pins the one thing a name
// derived from an item's id can get wrong: the ladder asks its own question
// about an item, and the two names must differ whatever the id's length. An id
// short enough for either suffix separates them by the suffix alone; an id too
// long for it carries a digest instead, and the digest is what has to disagree.
func TestAStalledQuestionAndALadderQuestionAreTwoNames(t *testing.T) {
	short, long := "wi-1", strings.Repeat("wi", orchestrator.MaxNameRunes)
	for _, itemID := range []string{short, long} {
		stalled := orchestrator.StalledQuestionID(itemID)
		ladder := orchestrator.LadderQuestionID(itemID)
		if stalled == ladder {
			t.Errorf("the stalled question and the ladder's about %q are both %q, and one decision id is one question", itemID, stalled)
		}
		if len(stalled) > orchestrator.MaxNameRunes {
			t.Errorf("the stalled question about %q is %d runes, and the node refuses a name over %d", itemID, len(stalled), orchestrator.MaxNameRunes)
		}
	}
}
