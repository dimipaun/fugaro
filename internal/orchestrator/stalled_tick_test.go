package orchestrator_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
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
// one reading for every item (or one per item where a test needs them to
// differ), and the follow-ups and landings it was asked for. A landing records
// the head it was bound to, because that head is what makes the merge one
// nobody has pushed past (D1243).
type stalledSeams struct {
	read     orchestrator.StalledReading
	readErr  error
	reads    map[string]orchestrator.StalledReading
	errs     map[string]error
	landErr  map[int]error
	asked    []string
	launch   []orchestrator.StalledRequest
	land     []int
	landHead []string
}

func (s *stalledSeams) StalledFacts(_ context.Context, item orchestrator.WorkItem) (orchestrator.StalledReading, error) {
	s.asked = append(s.asked, item.ID)
	if err, ok := s.errs[item.ID]; ok {
		return orchestrator.StalledReading{}, err
	}
	if read, ok := s.reads[item.ID]; ok {
		return read, nil
	}
	return s.read, s.readErr
}

func (s *stalledSeams) LaunchStalled(_ context.Context, req orchestrator.StalledRequest) error {
	s.launch = append(s.launch, req)
	return nil
}

func (s *stalledSeams) LandStalled(_ context.Context, _ orchestrator.WorkItem, pr int, head string) error {
	s.land = append(s.land, pr)
	s.landHead = append(s.landHead, head)
	return s.landErr[pr]
}

func (s *stalledSeams) seams() orchestrator.StalledSeams {
	return orchestrator.StalledSeams{Read: s, Launch: s, Land: s}
}

// stalledHead is the head these readings name: an ordinary commit the lander
// binds a merge to.
const stalledHead = "abc1234"

// stalledOnce is a reading of one pull request whose run carried the class the
// caller names, oldest first.
func stalledOnce(pr int, classes ...failure.Class) orchestrator.StalledReading {
	read := orchestrator.StalledReading{Read: true, PRNumber: pr, Head: stalledHead}
	for _, class := range classes {
		read.Runs = append(read.Runs, stalled.Run{Class: class, Outcome: runstore.OutcomeDraft})
	}
	return read
}

// stalledDraft is a reading of one pull request whose single attempt left a
// draft — the run reported succeeded, so the item folded to `review`, and the
// pull request is stalled because its review did not ship it (F_finding's case).
func stalledDraft(pr int) orchestrator.StalledReading {
	return orchestrator.StalledReading{
		Read:     true,
		PRNumber: pr,
		Head:     stalledHead,
		Runs:     []stalled.Run{{Outcome: runstore.OutcomeDraft}},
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

// stalledShipped is a reading of one pull request whose last attempt left the
// final commit verified and the review shipped — the rule's landing, or, with
// the security flag, the landing a person's word holds.
func stalledShipped(pr int, security bool) orchestrator.StalledReading {
	return orchestrator.StalledReading{
		Read:         true,
		PRNumber:     pr,
		Head:         stalledHead,
		SecurityPath: security,
		Runs: []stalled.Run{
			{Outcome: runstore.OutcomeDraft, Verified: true, Verdict: runstore.VerdictShip},
		},
	}
}

// stalledQuietItem is an item the plan holds nothing for — its attempts are
// spent and no approval stands — so every act a cycle makes over it is the
// step's own and not the plan's beside it. It carries the one attempt it spent,
// because an item nothing has ever run for is one the step does not read at all
// (stalledItem).
func stalledQuietItem(now time.Time) (orchestrator.WorkItem, orchestrator.Intent) {
	w := o6Item("wi-1", orchestrator.PhaseFailed, now.Add(-time.Hour))
	at := now.Add(-time.Hour).UTC()
	w.Approved = nil
	w.SpentApprovalAt = &at
	w.Attempts = orchestrator.ApprovalAttempts
	w.RunID = "20261107-090000-abcd"
	it := orchestrator.Intent{
		ID:         orchestrator.IntentID("wi-1", 1),
		RunID:      w.RunID,
		SpecDigest: orchestrator.SpecDigest(w),
		ApprovalAt: at,
		At:         at,
		Outcome:    orchestrator.OutcomeFailed,
	}
	return w, it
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
	if len(seams.asked) != 1 {
		t.Errorf("the step read %v across the two ticks, and a stopped item's reading is the same one the question answers", seams.asked)
	}
}

// TestANoCredentialStopStartsNothing is the blocker the review found: the rule
// stops a pull request whose last attempt ran out of credential — the class a
// person has to clear (D3623) — and the item is one a plan could still start
// from: failed, with an attempt left under a two-attempt approval. A stop that
// wrote only the note and the question would leave that approval standing, and
// the plan this cycle makes after the step would launch the ordinary retry in
// the very cycle the stop exists to prevent — one failure, and a second run
// that repeats it.
func TestANoCredentialStopStartsNothing(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w, it := o6FailedItem("wi-1", approvedAt, now.Add(-30*time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	seams := &stalledSeams{read: stalledOnce(42, failure.NoCredential)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.Stalled != 1 {
		t.Fatalf("the tick acted on %d stalled pull request(s) where the node carries one", rep.Stalled)
	}
	if len(seams.launch) != 0 {
		t.Fatalf("the step started %v, and the class needs a person before a run can end otherwise", seams.launch)
	}
	if len(h.launcher.asked) != 0 {
		t.Fatalf("the plan started %v after the stop, and the approval the stop cleared is what the retry would have run on", h.launcher.asked)
	}
	after := h.state()
	w1, ok := after.Item("wi-1")
	if !ok {
		t.Fatalf("the node no longer carries wi-1")
	}
	if w1.Approved != nil {
		t.Errorf("the item still carries the approval the stop cleared, and a later plan could launch the retry on it")
	}
	if w1.Note == "" || !strings.Contains(w1.Note, "needs_a_person") {
		t.Errorf("the item's stop line is %q, and it is not one about the class a person has to clear", w1.Note)
	}
	d, ok := after.Decision("wi-1-stalled")
	if !ok {
		t.Fatal("no question was raised, and the class is a person's to clear")
	}
	if !strings.Contains(d.Question, "credentials") {
		t.Errorf("the question %q does not name the setting a person changes", d.Question)
	}
}

// TestAFollowUpAnotherOrchestratorHoldsIsSkipped pins what the step does when
// the item is another orchestrator's: the skip the plan's own actions take,
// counted the same way and remembered in the map the plan reads. The step runs
// before carry, so the write is also the first use of a map that cycle has not
// made yet.
func TestAFollowUpAnotherOrchestratorHoldsIsSkipped(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w, it := o6FailedItem("wi-1", approvedAt, now.Add(-30*time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now, "20261107-120500-ff01")
	h.tick.Claims = heldElsewhere{err: &orchestrator.LaunchHeld{Err: orchestrator.ErrItemClaimed, CycleGoesOn: true}}
	seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.Stalled != 0 {
		t.Errorf("the tick acted on %d pull request(s) another orchestrator holds", rep.Stalled)
	}
	// One skip and not two: the item the step was refused by is remembered as
	// another orchestrator's, so the plan this cycle makes afterwards leaves it
	// out rather than being refused a second time.
	if rep.Skipped != 1 {
		t.Errorf("the cycle counted %d skip(s), and the follow-up is the one", rep.Skipped)
	}
	if len(rep.OldQueue) != 1 || rep.OldQueue[0] != "wi-1" {
		t.Errorf("the cycle names %v, want the item that waits for the old queue", rep.OldQueue)
	}
	if len(seams.launch) != 0 || len(h.launcher.asked) != 0 {
		t.Errorf("a held item was asked of the stalled launcher %v and the plan's %v", seams.launch, h.launcher.asked)
	}
	if after := h.state(); len(after.Intents) != 1 {
		t.Errorf("the held item's state carries %d intent(s), and a skip writes nothing", len(after.Intents))
	}
}

// TestALandingLandsThePullRequestTheRuleAnswered is the rule's second answer,
// carried out: a pull request whose last attempt left the final commit verified
// and the review shipped is merged as it is, and nothing is written about it —
// the merge read is what moves the item to done, the cycle after.
func TestALandingLandsThePullRequestTheRuleAnswered(t *testing.T) {
	now := o6Now()
	w, it := stalledQuietItem(now)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	seams := &stalledSeams{read: stalledShipped(42, false)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.Stalled != 1 {
		t.Fatalf("the tick acted on %d stalled pull request(s) where the node carries one", rep.Stalled)
	}
	if len(seams.land) != 1 || seams.land[0] != 42 {
		t.Fatalf("the step landed %v, and the rule asked for pull request 42", seams.land)
	}
	if len(seams.landHead) != 1 || seams.landHead[0] != stalledHead {
		t.Errorf("the landing was bound to %v, and the rule judged the head %q", seams.landHead, stalledHead)
	}
	if len(seams.launch) != 0 {
		t.Errorf("the step started %v beside the landing, and the landing is the whole of the answer", seams.launch)
	}
	if len(h.launcher.asked) != 0 || rep.Carried != 0 {
		t.Errorf("the plan was asked for %v and carried %d action(s), and the pull request is merged as it is", h.launcher.asked, rep.Carried)
	}
	if rep.Outcome != orchestrator.CycleProgress {
		t.Errorf("the cycle ended %q, and a landing made is work", rep.Outcome)
	}
	after := h.state()
	w1, ok := after.Item("wi-1")
	if !ok {
		t.Fatalf("the node no longer carries wi-1")
	}
	if w1.Note != "" {
		t.Errorf("the landed item carries the note %q, and a landing is not a stop", w1.Note)
	}
	if len(after.Decisions) != 0 {
		t.Errorf("a landing asked %d question(s), and a landing waits on nobody", len(after.Decisions))
	}
}

// TestAStalledSecurityPathIsNotLanded is the landing the security path holds:
// the runs that land above, on a pull request whose changed paths are a
// security path, stop and name it. The flag is the reader's, and the rule
// decides on it — a step that dropped it would merge what only a person may.
func TestAStalledSecurityPathIsNotLanded(t *testing.T) {
	now := o6Now()
	w, it := stalledQuietItem(now)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	seams := &stalledSeams{read: stalledShipped(42, true)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if len(seams.land) != 0 || len(seams.launch) != 0 {
		t.Fatalf("the step landed %v and started %v on a security path, and only a person may land one", seams.land, seams.launch)
	}
	if rep.Stalled != 1 {
		t.Fatalf("the tick acted on %d stalled pull request(s) where the node carries one", rep.Stalled)
	}
	const line = "stopped: pull request 42 is stalled and will not be tried again; security_path"
	after := h.state()
	if w1, ok := after.Item("wi-1"); !ok || w1.Note != line {
		t.Errorf("the stop line reads %q and it is %q", w1.Note, line)
	}
	d, ok := after.Decision("wi-1-stalled")
	if !ok {
		t.Fatalf("no question was raised about the security path, and only a person may land one")
	}
	if d.WaitingOn != orchestrator.OnPerson || !strings.Contains(d.Question, "security path") {
		t.Errorf("the question is %+v, and it waits on a person and says why", d)
	}
}

// TestAnItemWhosePullRequestIsNotStalledIsLeftAlone is the reading that is not
// a stall: the step asks the rule about a pull request that is stalled, so a
// reader answering "not stalled", or one naming no pull request at all, is an
// item it acts on in no way — no follow-up, no landing, no stop.
func TestAnItemWhosePullRequestIsNotStalledIsLeftAlone(t *testing.T) {
	now := o6Now()
	for _, tt := range []struct {
		name string
		read orchestrator.StalledReading
	}{
		{
			name: "not stalled",
			read: orchestrator.StalledReading{PRNumber: 42, Runs: []stalled.Run{{Class: failure.VerifyTimeout, Outcome: runstore.OutcomeDraft}}},
		},
		{
			name: "no pull request",
			read: orchestrator.StalledReading{Read: true, Runs: []stalled.Run{{Class: failure.VerifyTimeout, Outcome: runstore.OutcomeDraft}}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w, it := stalledQuietItem(now)
			h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
			seams := &stalledSeams{read: tt.read}
			h.tick.Stalled = seams.seams()

			rep := h.step()

			if len(seams.asked) != 1 {
				t.Fatalf("the step read %v, and the node carries one item", seams.asked)
			}
			if rep.Stalled != 0 {
				t.Errorf("the tick acted on %d pull request(s) it was told is not stalled", rep.Stalled)
			}
			if len(seams.launch) != 0 || len(seams.land) != 0 {
				t.Errorf("the step started %v and landed %v on a pull request that is not stalled", seams.launch, seams.land)
			}
			after := h.state()
			if len(after.Decisions) != 0 {
				t.Errorf("a pull request that is not stalled raised %d question(s)", len(after.Decisions))
			}
			if w1, ok := after.Item("wi-1"); !ok || w1.Note != "" {
				t.Errorf("the item carries the note %q, and a reader that answered no stall is not a stop", w1.Note)
			}
		})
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

// TestAStalledStepActsNothingWhileTheDaemonIsStopped pins the guard the step
// shares with the plan: a cycle that is stopped acts on nothing, whatever
// stopped it. The kill switch is a field on the caps; the breaker's pause is a
// question on the node and not the process's, so the second case reads it off
// the state the tick inherited — and either way the reader is not asked,
// because a step that has not reached the rule has read nothing to decide on.
func TestAStalledStepActsNothingWhileTheDaemonIsStopped(t *testing.T) {
	now := o6Now()
	quiet, quietIntent := stalledQuietItem(now)
	base := tickState(t, now, []orchestrator.WorkItem{quiet}, []orchestrator.Intent{quietIntent})

	t.Run("the kill switch", func(t *testing.T) {
		h := newHarness(t, base, now)
		h.tick.Caps = withCaps(func(c *orchestrator.Caps) { c.KillSwitch = true })
		seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
		h.tick.Stalled = seams.seams()

		rep := h.step()

		if rep.Stalled != 0 {
			t.Errorf("the tick acted on %d stalled pull request(s) under the kill switch", rep.Stalled)
		}
		if len(seams.asked) != 0 || len(seams.launch) != 0 || len(seams.land) != 0 {
			t.Errorf("the step read %v, started %v and landed %v under the kill switch", seams.asked, seams.launch, seams.land)
		}
	})

	t.Run("the breaker's question", func(t *testing.T) {
		op, ok := orchestrator.WorkspaceDecision(base, now, "the workspace is stopped")
		if !ok {
			t.Fatal("the refusal raised no question")
		}
		paused := o6Apply(t, base, op, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
		h := newHarness(t, paused, now)
		seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
		h.tick.Stalled = seams.seams()

		rep := h.step()

		if rep.Stalled != 0 {
			t.Errorf("the tick acted on %d stalled pull request(s) while the breaker's question stands", rep.Stalled)
		}
		if len(seams.asked) != 0 || len(seams.launch) != 0 || len(seams.land) != 0 {
			t.Errorf("the step read %v, started %v and landed %v beside the pause", seams.asked, seams.launch, seams.land)
		}
	})
}

// TestAnItemWithARunGoingIsNotFollowedUp pins the five-state word's first
// clause: an item with an attempt that has not reported is live, whatever its
// pull request looks like, and the step leaves it to the loop's own recovery.
// The reader is not asked at all — the open intent on the node is the answer,
// and asking would be a reading of a pull request a run may already be pushing
// forward.
func TestAnItemWithARunGoingIsNotFollowedUp(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w, it := o6OpenItem("wi-1", "20261107-090000-abcd", approvedAt, now.Add(-time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if len(seams.asked) != 0 {
		t.Errorf("the step read %v, and an item with a run going is not one to read", seams.asked)
	}
	if rep.Stalled != 0 || len(seams.launch) != 0 || len(seams.land) != 0 {
		t.Errorf("the tick acted on %d stalled pull request(s), started %v and landed %v behind a run that is going", rep.Stalled, seams.launch, seams.land)
	}
}

// TestAnItemTheLadderCarriesIsNotFollowedUp pins the second item the step
// leaves alone: an item the ladder is carrying is the ladder's to move, and a
// follow-up beside its ledger would push a head a rung 0 rebase or a rung 2
// pass is working on. The reader is not asked, and the ladder's ledger is the
// answer.
func TestAnItemTheLadderCarriesIsNotFollowedUp(t *testing.T) {
	now := o6Now()
	w, it := stalledQuietItem(now)
	w.Escalation = r2Ledger(now, "abc1234", 1)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if len(seams.asked) != 0 {
		t.Errorf("the step read %v, and the ladder is carrying the item", seams.asked)
	}
	if rep.Stalled != 0 || len(seams.launch) != 0 || len(seams.land) != 0 {
		t.Errorf("the tick acted on %d stalled pull request(s), started %v and landed %v beside the ladder's ledger", rep.Stalled, seams.launch, seams.land)
	}
}

// TestAStalledReadThatFailedIsAWarning pins the seam's failure direction: a
// reading that could not be made is not a reading of a pull request with
// nothing to say, and it is the one item's turn that ends — the items beside
// it and the plan after it are other work, and the warning is what the loop's
// log reads (Report.StalledErr). A step that ended the cycle here would hold
// every other launch of the project back over one pull request nobody could
// read, which is the direction a repository's own merge read already refuses.
func TestAStalledReadThatFailedIsAWarning(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	quiet, quietIntent := stalledQuietItem(now)
	live, liveIntent := o6FailedItem("wi-2", approvedAt, now.Add(-30*time.Minute))
	const followID = "20261107-120500-ff04"
	h := newHarness(t, tickState(t, now,
		[]orchestrator.WorkItem{quiet, live}, []orchestrator.Intent{quietIntent, liveIntent}), now, followID)
	seams := &stalledSeams{
		errs:  map[string]error{"wi-1": errors.New("the runs could not be read")},
		reads: map[string]orchestrator.StalledReading{"wi-2": stalledOnce(7, failure.VerifyTimeout)},
	}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.StalledErr == nil || !strings.Contains(rep.StalledErr.Error(), "could not be read") {
		t.Errorf("the cycle's warning is %v, and a read that failed is what the loop's log reads", rep.StalledErr)
	}
	if len(seams.launch) != 1 || seams.launch[0].Item.ID != "wi-2" {
		t.Fatalf("the step started %v, and the item beside the failed read is the one to follow up", seams.launch)
	}
	if rep.Stalled != 1 {
		t.Errorf("the tick acted on %d stalled pull request(s), and one of the two had a reading", rep.Stalled)
	}
	failed, _ := h.state().Item("wi-1")
	if failed.Note != "" {
		t.Errorf("the item whose read failed carries the note %q, and a read that did not happen is not a stop", failed.Note)
	}
}

// TestARefusedLandingDoesNotBlockAnotherItemsLaunch pins what a host that will
// not take a merge costs: the item's own turn, and never the cycle. The refusal
// is recorded as a stop with the host's own closed code, and the item beside it
// — whose rule asks for a follow-up — starts its run all the same. A cycle that
// ended here would stop every launch of the project over one pull request the
// host would not merge.
func TestARefusedLandingDoesNotBlockAnotherItemsLaunch(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	refused, refusedIntent := stalledQuietItem(now)
	live, liveIntent := o6FailedItem("wi-2", approvedAt, now.Add(-30*time.Minute))
	const followID = "20261107-120500-ff05"
	h := newHarness(t, tickState(t, now,
		[]orchestrator.WorkItem{refused, live}, []orchestrator.Intent{refusedIntent, liveIntent}), now, followID)
	seams := &stalledSeams{
		reads: map[string]orchestrator.StalledReading{
			"wi-1": stalledShipped(42, false),
			"wi-2": stalledOnce(7, failure.VerifyTimeout),
		},
		landErr: map[int]error{42: gitprov.ErrHeadMoved},
	}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if len(seams.land) != 1 || seams.land[0] != 42 {
		t.Fatalf("the step landed %v, and the rule asked for pull request 42", seams.land)
	}
	if len(seams.launch) != 1 || seams.launch[0].Item.ID != "wi-2" {
		t.Fatalf("the step started %v, and a refused landing must not hold the item beside it back", seams.launch)
	}
	if rep.Stalled != 2 {
		t.Errorf("the tick acted on %d pull request(s), and a refused landing is a stop counted beside the follow-up", rep.Stalled)
	}
	d, ok := h.state().Decision("wi-1-stalled")
	if !ok {
		t.Fatalf("a refused landing raised no question, and the host's refusal is a person's to read")
	}
	if !strings.Contains(d.Question, "head_moved") {
		t.Errorf("the question %q does not name the host's refusal", d.Question)
	}
}

// TestAStalledPullRequestInReviewRecordsAStop is the case the fold leaves in
// `review` with a stall: a run that reported succeeded and left a draft pull
// request — a review with a blocking finding, the common shape — folds to
// `review`, and no plan starts a follow-up from a phase that waits on a merge.
// The step does nothing silently every cycle instead, which F69 refuses: the
// item's runs still have something to try, so the stop is recorded and the
// person is told the follow-up cannot start from where the item stands.
func TestAStalledPullRequestInReviewRecordsAStop(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	w := o6Item("wi-1", orchestrator.PhaseReview, approvedAt)
	w.RunID = "20261107-090000-abcd"
	w.Attempts = 1
	it := orchestrator.Intent{
		ID:         orchestrator.IntentID("wi-1", 1),
		RunID:      w.RunID,
		SpecDigest: orchestrator.SpecDigest(w),
		ApprovalAt: approvedAt.UTC(),
		At:         now.Add(-30 * time.Minute).UTC(),
		Outcome:    orchestrator.OutcomeSucceeded,
	}
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	seams := &stalledSeams{read: stalledDraft(42)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if rep.Stalled != 1 {
		t.Fatalf("the tick acted on %d stalled pull request(s) where the node carries one", rep.Stalled)
	}
	if len(seams.launch) != 0 || len(h.launcher.asked) != 0 {
		t.Fatalf("the step started %v and the plan %v from an item in review", seams.launch, h.launcher.asked)
	}
	after := h.state()
	d, ok := after.Decision("wi-1-stalled")
	if !ok {
		t.Fatal("a stalled pull request in review recorded nothing, and that silence is what F69 refuses")
	}
	if d.WaitingOn != orchestrator.OnPerson || !strings.Contains(d.Question, "review") {
		t.Errorf("the question is %+v, and it waits on a person and names the review the item is in", d)
	}
	if w1, ok := after.Item("wi-1"); !ok || !strings.Contains(w1.Note, "follow-up cannot start") {
		t.Errorf("the item's note is %q, and it is not a line about the follow-up that cannot start", w1.Note)
	}
}

// TestItemsNothingHasRunForAndStoppedItemsAreNotRead pins the two reads the
// step must not make: an item nothing has ever run for has no pull request of
// ours to read, and an item whose stop is recorded has a question standing that
// answers the same reading every cycle. Reading either is a host call per item
// per cycle for an answer nothing acts on.
func TestItemsNothingHasRunForAndStoppedItemsAreNotRead(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	at := approvedAt.UTC()
	var items []orchestrator.WorkItem
	var intents []orchestrator.Intent
	for i := range 6 {
		// Unapproved and unlaunched: nothing of ours ever ran for the item, so
		// it has no pull request to read.
		w := o6Item("wi-fresh-"+strconv.Itoa(i), orchestrator.PhaseQueued, approvedAt)
		w.Approved = nil
		items = append(items, w)
	}
	for i := range 6 {
		// The stop already stands: the item carries the attempt it spent and the
		// question the stop wrote, so the reading is the same one the question
		// answers. The reading here would launch, so only the skip keeps the
		// step from acting on it.
		id := "wi-stopped-" + strconv.Itoa(i)
		w := o6Item(id, orchestrator.PhaseFailed, approvedAt)
		w.Approved = nil
		w.SpentApprovalAt = &at
		w.Attempts = orchestrator.ApprovalAttempts
		w.RunID = "20261107-090000-abcd"
		items = append(items, w)
		intents = append(intents, orchestrator.Intent{
			ID:         orchestrator.IntentID(id, 1),
			RunID:      w.RunID,
			SpecDigest: orchestrator.SpecDigest(w),
			ApprovalAt: at,
			At:         at,
			Outcome:    orchestrator.OutcomeFailed,
		})
	}
	s := tickState(t, now, items, intents)
	for i := range 6 {
		s.Decisions = append(s.Decisions, orchestrator.Decision{
			ID: "wi-stopped-" + strconv.Itoa(i) + "-stalled", Question: "stopped", WaitingOn: orchestrator.OnPerson, At: now,
		})
	}
	h := newHarness(t, s, now)
	seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
	h.tick.Stalled = seams.seams()

	rep := h.step()

	if len(seams.asked) != 0 {
		t.Errorf("the step read %v, and none of these items has a pull request the step must read", seams.asked)
	}
	if rep.Stalled != 0 || len(seams.launch) != 0 || len(seams.land) != 0 {
		t.Errorf("the step acted on %d pull request(s), started %v and landed %v, and there was nothing to read", rep.Stalled, seams.launch, seams.land)
	}
}

func TestStalledTickNeitherFollowsNorLandsAKeptDraft(t *testing.T) {
	now := o6Now()
	w, it := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	read := stalledShipped(42, false)
	read.Runs[0].DraftOnRequest = true
	seams := &stalledSeams{read: read}
	h.tick.Stalled = seams.seams()

	h.step()

	if len(seams.launch) != 0 || len(h.launcher.asked) != 0 {
		t.Fatalf("a follow-up started on a kept draft: %v %v", seams.launch, h.launcher.asked)
	}
	if len(seams.land) != 0 {
		t.Fatalf("a kept draft was landed: %v", seams.land)
	}
	w1, _ := h.state().Item("wi-1")
	if !strings.Contains(w1.Note, "kept_draft") {
		t.Errorf("the stop line is %q", w1.Note)
	}
}

const stalledTestQuestionID = "wi-1-stalled"

// TestStalledFactsFromState is the landing fence (R8): the upstream facts come
// from the node, so a reading that says "shipped" lands only once the upstream
// is done and bumped.
func TestStalledFactsFromState(t *testing.T) {
	tests := []struct {
		name  string
		phase orchestrator.Phase
		bump  *orchestrator.BumpState
		lands bool
	}{
		{name: "open upstream", phase: orchestrator.PhaseReview},
		{name: "merged, unbumped", phase: orchestrator.PhaseDone},
		{name: "merged, tried but not bumped", phase: orchestrator.PhaseDone, bump: &orchestrator.BumpState{Tries: 1}},
		{name: "merged and bumped", phase: orchestrator.PhaseDone, bump: &orchestrator.BumpState{Bumped: true}, lands: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := o6Now()
			up := o6Item("wi-up", tt.phase, now.Add(-time.Hour))
			up.Approved = nil
			// Failed with an attempt left: a plan could start it in this cycle.
			w, it := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
			w.PublicationsFrom = []string{"wi-up:lib"}
			w.Bump = tt.bump
			w.Approved.SpecDigest = orchestrator.SpecDigest(w)
			it.SpecDigest = orchestrator.SpecDigest(w)
			it.PublicationInputs = []orchestrator.PublicationInput{{Name: "lib", Version: "1.0.0-rc", Run: "20261107-080000-abcd", Repo: up.Repo, PR: 7}}
			h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{up, w}, []orchestrator.Intent{it}), now, "20261107-120000-bbbb", "20261107-120100-cccc", "20261107-120200-dddd")
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
				return upRecord(runstore.Publication{Name: "lib", Version: "1.0.0", Status: runstore.PublicationPublished}), nil
			}
			seams := &stalledSeams{read: stalledShipped(42, false)}
			h.tick.Stalled = seams.seams()
			// A hotfix ladder runs rung 2 at once, and the breaker is real.
			ladder := &ladderStub{t: t, strengths: map[string]int{engineStrong: 10, engineStrongest: 20},
				reads: map[string]orchestrator.LadderReading{
					"wi-1":  reading(rigor.Hotfix, time.Hour, headA),
					"wi-up": {Read: true, Running: "20261107-090000-abcd"},
				}}
			h.tick.Ladder = ladder.seams(escalation.DefaultThresholds())

			h.step()

			if tt.lands {
				if len(seams.land) != 1 {
					t.Fatalf("landed %v, want pull request 42", seams.land)
				}
				return
			}
			for range 3 {
				h.step()
			}
			if len(seams.land) != 0 {
				t.Fatalf("landed %v past its upstream", seams.land)
			}
			if len(ladder.launched) != 0 {
				t.Errorf("the ladder launched %+v for a waiting item", ladder.launched)
			}
			if orchestrator.BreakerOpen(h.state(), now) {
				t.Error("waiting tripped the breaker")
			}
			if n := len(h.state().Intents); len(h.launcher.asked)+len(seams.launch) != 0 || n != 1 {
				t.Errorf("started %v %v with %d intents while waiting", h.launcher.asked, seams.launch, n)
			}
			// It only waits (upstream_pending): nothing recorded, approval kept.
			got, _ := h.state().Item("wi-1")
			if got.Note != "" || got.Approved == nil {
				t.Errorf("note %q, approval %v, want no stop and the approval kept", got.Note, got.Approved)
			}
			if _, asked := h.state().Decision(stalledTestQuestionID); asked {
				t.Error("a waiting item asked a question")
			}
		})
	}
}

// A bump's draft question under its attempt's id is the stop's: no second one.
func TestStalledTickAsksNoSecondQuestionBesideABumps(t *testing.T) {
	now := o6Now()
	w, it := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
	s := tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it})
	s.Decisions = append(s.Decisions, orchestrator.Decision{ID: "wi-1-1-stalled", Question: "read it?", WaitingOn: orchestrator.OnPerson, At: now})
	// The plan still retries the failed item; only the second question is at issue.
	h := newHarness(t, s, now, "20261107-100000-bbbb")
	read := stalledShipped(42, false)
	read.Runs[0].DraftOnRequest = true
	seams := &stalledSeams{read: read}
	h.tick.Stalled = seams.seams()

	h.step()

	if n := len(h.state().Decisions); n != 1 {
		t.Fatalf("%d decisions, want the one", n)
	}
}
