package orchestrator_test

//fugaro:labels orchestrator

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// A run can rewrite the pull request number in its own record (F12). These hold
// that a number which is somebody else's finishes, fails and starts nothing.

func TestRecordPRThatIsNotTheItems(t *testing.T) {
	for name, state := range map[string]orchestrator.MergeState{"merged": orchestrator.MergeMerged, "closed": orchestrator.MergeClosed} {
		t.Run(name, func(t *testing.T) {
			now := o6Now()
			a, it := mergeReviewItem("wi-a", mergeRepo, mergeRunA, now.Add(-time.Hour))
			b := mergeDependent("wi-b", mergeRepo, []string{"wi-a"}, now.Add(-time.Hour))
			h := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{it}), now, mergeRunC)
			h.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
			h.reads.states[mergeKey(mergeRepo, 12)] = state
			h.tick.Land.Host = ownHost{&landHost{}, h.harness, 12}
			sw := newSweep(t, h.harness, now)
			for range 4 {
				if err := sw.cycle(time.Minute); err != nil {
					t.Fatal(err)
				}
				if got := h.mergePhase("wi-a"); got != orchestrator.PhaseReview || len(h.launcher.asked) != 0 {
					t.Fatalf("the item is %s and its dependent started %v", got, h.launcher.asked)
				}
			}
			q := sw.questions()
			if len(q) != 1 || !strings.Contains(q[0].Question, "wi-a") || !strings.Contains(q[0].Question, "not this item's own work") {
				t.Fatalf("questions %+v, want one about wi-a", q)
			}
			if len(q[0].Question) > 160 {
				t.Errorf("the question is %d characters: %s", len(q[0].Question), q[0].Question)
			}
			sw.answer(q[0].ID)
			if err := sw.cycle(time.Minute); err != nil || len(sw.questions()) != 0 {
				t.Errorf("asked again after the answer: %+v, %v", sw.questions(), err)
			}
		})
	}
}

// The host not answering is not an answer, and neither is no host to ask.
func TestRecordPRUnreadLeavesReview(t *testing.T) {
	for name, host := range map[string]orchestrator.LandHost{
		"refused": &landHost{factsErr: errors.New("no answer")}, "another number": &landHost{}, "no host": nil,
	} {
		now := o6Now()
		w, it := mergeReviewItem("wi-1", mergeRepo, mergeRunA, now.Add(-time.Hour))
		h := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
		h.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
		h.reads.states[mergeKey(mergeRepo, 12)] = orchestrator.MergeMerged
		h.tick.Land.Host = host
		if h.step(); h.mergePhase("wi-1") != orchestrator.PhaseReview || len(h.lines.lines) != 1 {
			t.Errorf("%s: %s, log %q", name, h.mergePhase("wi-1"), h.lines.lines)
		}
	}
}

// An installation that recorded no account of its own, and a run from before the
// base was recorded, still finish by the branch; another branch never does.
func TestRecordPRWithNoKnownAuthor(t *testing.T) {
	for branch, want := range map[string]orchestrator.Phase{
		"fugaro/" + mergeRunA + "--a-title": orchestrator.PhaseDone,
		"fugaro/" + mergeRunC + "--other":   orchestrator.PhaseReview,
		"feature/mine":                      orchestrator.PhaseReview,
	} {
		now := o6Now()
		w, it := mergeReviewItem("wi-1", mergeRepo, mergeRunA, now.Add(-time.Hour))
		h := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
		h.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
		h.reads.states[mergeKey(mergeRepo, 12)] = orchestrator.MergeMerged
		f := landPR(mergeRunA, 12)
		f.Authors, f.Read.PR.AuthorID, f.Read.AuthorUUID, f.Read.PR.SourceBranch = nil, "", "", branch
		h.tick.Land.Host = &landHost{facts: map[string]orchestrator.LandFacts{mergeRunA: f}}
		if h.step(); h.mergePhase("wi-1") != want {
			t.Errorf("%s: %s, want %s", branch, h.mergePhase("wi-1"), want)
		}
	}
}

// A person launched an adopted run, on a pull request that may be anybody's.
func TestRecordPROfAnAdoptedItem(t *testing.T) {
	now := o6Now()
	w, it := mergeReviewItem("wi-1", mergeRepo, mergeRunA, now.Add(-time.Hour))
	w.Adopted = true
	h := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
	h.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
	h.reads.states[mergeKey(mergeRepo, 12)] = orchestrator.MergeMerged
	h.tick.Land.Host = ownHost{&landHost{}, h.harness, 12}
	if h.step(); h.mergePhase("wi-1") != orchestrator.PhaseDone {
		t.Errorf("the item is %s", h.mergePhase("wi-1"))
	}
}

func TestRecordPRIsNotRetriedOn(t *testing.T) {
	for _, state := range []orchestrator.MergeState{orchestrator.MergeOpen, orchestrator.MergeMerged} {
		h, f := retryHarness(t, 12, state)
		h.tick.Land.Host = ownHost{&landHost{}, h.harness, 12}
		rep := h.step()
		if s := h.state(); len(f.got)+len(h.launcher.asked) != 0 || len(s.Intents) != 1 || s.WorkItems[0].Phase != orchestrator.PhaseFailed ||
			!errors.Is(rep.BusyErr, orchestrator.ErrFollowUpBusy) {
			t.Fatalf("%s: item %+v, follow-ups %+v, runs %v, busy %v", state, s.WorkItems[0], f.got, h.launcher.asked, rep.BusyErr)
		}
		// A person's new approval starts over.
		h.approveAgain(t)
		h.step()
		wantFresh(t, h, f, retryRun)
	}
}

func TestRecordPRIsNotBumped(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	h.tick.Land.Host = ownHost{&landHost{}, h, 12}
	rep := h.step()
	if len(f.got) != 0 || rep.PinErr == nil || !strings.Contains(rep.PinErr.Error(), "not this item's own work") {
		t.Fatalf("follow-ups %+v, said %v", f.got, rep.PinErr)
	}
}
