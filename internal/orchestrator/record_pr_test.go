package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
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
			for range 3 {
				h.step()
				h.clock.at = h.clock.at.Add(time.Minute)
			}
			w, _ := h.state().Item("wi-a")
			if w.Phase != orchestrator.PhaseBlocked || w.Approved != nil || !strings.Contains(w.Note, "not its own work") || len(h.launcher.asked) != 0 {
				t.Fatalf("the item is %+v and its dependent started %v", w, h.launcher.asked)
			}
			if got := h.sink.got; len(got) != 1 || got[0].Kind != orchestrator.NotifyDecisionNeeded || len(got[0].Text) > 140 {
				t.Errorf("a person was told %+v", got)
			}
			// Both things the note offers work.
			cancel := orchestrator.Patch{BaseRev: h.state().Rev, Ops: []orchestrator.Op{cancelOp("wi-a", "not now")}}
			if _, err := orchestrator.Apply(h.state(), cancel, orchestrator.Actor{Class: orchestrator.Person, Name: "owner", Now: h.clock.at}); err != nil {
				t.Errorf("cancelled: %v", err)
			}
			h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: mergeRunC})
			h.approve(t, "wi-a")
			if h.step(); len(h.launcher.asked) != 1 || h.mergePhase("wi-a") == orchestrator.PhaseBlocked {
				t.Errorf("approved again: %s, launched %v", h.mergePhase("wi-a"), h.launcher.asked)
			}
		})
	}
}

// Whatever a person did at the merge, the item's own pull request finishes it; an
// unknown author leaves the branch and the fork to tell.
func TestRecordPRGuards(t *testing.T) {
	authorless := func(f *orchestrator.LandFacts) { f.Authors = nil }
	for name, tc := range map[string]struct {
		change func(*orchestrator.LandFacts)
		err    error
		want   orchestrator.Phase
	}{
		"its own":                     {func(*orchestrator.LandFacts) {}, nil, orchestrator.PhaseDone},
		"merged into another base":    {func(f *orchestrator.LandFacts) { f.Read.PR.Base = "release" }, nil, orchestrator.PhaseDone},
		"the account cannot be read":  {authorless, errors.New("no name"), orchestrator.PhaseDone},
		"another account":             {func(f *orchestrator.LandFacts) { f.Read.PR.AuthorID, f.Read.AuthorUUID = "someone", "" }, nil, orchestrator.PhaseBlocked},
		"a fork":                      {func(f *orchestrator.LandFacts) { f.Read.Fork = true }, nil, orchestrator.PhaseBlocked},
		"a fork, the account unknown": {func(f *orchestrator.LandFacts) { f.Read.Fork = true; f.Authors = nil }, errors.New("no name"), orchestrator.PhaseBlocked},
	} {
		now := o6Now()
		w, it := mergeReviewItem("wi-1", mergeRepo, mergeRunA, now.Add(-time.Hour))
		h := newMergeWaitHarness(t, tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it}), now)
		h.reader.reports = []orchestrator.RunReport{mergeReport(mergeRunA, 12)}
		h.reads.states[mergeKey(mergeRepo, 12)] = orchestrator.MergeMerged
		f := landPR(mergeRunA, 12)
		tc.change(&f)
		h.tick.Land.Host = &partialFacts{&landHost{}, f, tc.err}
		if h.step(); h.mergePhase("wi-1") != tc.want {
			t.Errorf("%s: %s, want %s", name, h.mergePhase("wi-1"), tc.want)
		}
	}
}

// partialFacts answers what it read beside the error, as the daemon's host does.
type partialFacts struct {
	*landHost
	f   orchestrator.LandFacts
	err error
}

func (h *partialFacts) LandFacts(context.Context, string, string) (orchestrator.LandFacts, error) {
	return h.f, h.err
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
		"fugaro/" + mergeRunC + "--other":   orchestrator.PhaseBlocked,
		"feature/mine":                      orchestrator.PhaseBlocked,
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
