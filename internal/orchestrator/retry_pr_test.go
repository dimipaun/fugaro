package orchestrator_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

const (
	retryFirstRun = "20261107-090000-abcd"
	retryRun      = "20261107-100000-bbbb"
	retryThirdRun = "20261107-110000-cccc"
)

// retryHarness is a daemon over one item whose first attempt failed leaving
// pull request pr, which the host answers as state.
func retryHarness(t *testing.T, pr int, state orchestrator.MergeState) (*mergeWaitHarness, *followUps) {
	t.Helper()
	now := o6Now()
	w, it := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-time.Hour))
	s := o6Node(t, now, w)
	s.Intents = []orchestrator.Intent{it}
	h := newMergeWaitHarness(t, s, now, retryRun, retryThirdRun)
	f := &followUps{}
	h.tick.FollowUp = f
	h.reader.reports = []orchestrator.RunReport{{RunID: retryFirstRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed, PRNumber: pr}}
	h.reads.states[mergeKey(w.Repo, pr)] = state
	return h, f
}

func wantFollowed(t *testing.T, h *mergeWaitHarness, f *followUps, n int, run string) {
	t.Helper()
	if len(h.launcher.asked) != 0 {
		t.Fatalf("a fresh run was started: %v", h.launcher.asked)
	}
	if len(f.got) != n || f.got[n-1].RunID != run || f.got[n-1].Spec.PR != 12 || len(f.got[n-1].Spec.ReleaseBump) != 0 {
		t.Fatalf("follow-ups %+v, want %d, the last %s on 12", f.got, n, run)
	}
}

func wantFresh(t *testing.T, h *mergeWaitHarness, f *followUps, run string) {
	t.Helper()
	if len(f.got) != 0 || len(h.launcher.asked) != 1 || h.launcher.asked[0] != run {
		t.Fatalf("follow-ups %+v, fresh runs %v, want one fresh %s", f.got, h.launcher.asked, run)
	}
}

func TestRetryContinuesTheFailedRunsPullRequest(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	h.step()
	wantFollowed(t, h, f, 1, retryRun)
	s := h.state()
	w := s.WorkItems[0]
	// It is the item's own attempt and not a bump: it spends the approval.
	if it := s.Intents[1]; it.PR != 12 || w.Phase != orchestrator.PhaseRunning || w.RunID != retryRun || w.Approved != nil || w.SpentApprovalAt == nil {
		t.Fatalf("item %+v, intent %+v", w, it)
	}

	// Never started, it is re-issued on the same pull request and run id.
	h.clock.at = h.clock.at.Add(orchestrator.ClaimTTL)
	h.step()
	wantFollowed(t, h, f, 2, retryRun)

	// The third attempt is a person's new approval, and continues it too, even
	// though the second left no pull request on its own record.
	h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: retryRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed})
	h.step()
	h.approveAgain(t)
	h.step()
	wantFollowed(t, h, f, 3, retryThirdRun)
}

// approveAgain is a person approving the item as it now stands.
func (h *mergeWaitHarness) approveAgain(t *testing.T) {
	t.Helper()
	h.approve(t, "wi-1")
}

func (h *mergeWaitHarness) approve(t *testing.T, id string) {
	t.Helper()
	_, etag, err := h.node.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.clock.at = h.clock.at.Add(time.Minute)
	if err := h.node.Save(t.Context(), o6Approve(t, h.state(), id, h.clock.at), etag); err != nil {
		t.Fatal(err)
	}
}

func TestRetryStartsFresh(t *testing.T) {
	for name, c := range map[string]struct {
		pr    int
		state orchestrator.MergeState
	}{
		"the failed run opened none": {0, ""},
		"the pull request is closed": {12, orchestrator.MergeClosed},
	} {
		t.Run(name, func(t *testing.T) {
			h, f := retryHarness(t, c.pr, c.state)
			h.step()
			wantFresh(t, h, f, retryRun)
			if it := h.state().Intents[1]; it.PR != 0 {
				t.Fatalf("a fresh attempt names pull request %d", it.PR)
			}
		})
	}
}

func TestRetryOfAMergedPullRequestIsDone(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeMerged)
	rep := h.step()
	s := h.state()
	if len(f.got)+len(h.launcher.asked) != 0 || len(s.Intents) != 1 || s.WorkItems[0].Phase != orchestrator.PhaseDone || rep.Merged != 1 {
		t.Fatalf("item %+v, follow-ups %+v, runs %v, merged %d", s.WorkItems[0], f.got, h.launcher.asked, rep.Merged)
	}
}

// A new approval over a merged pull request asks for another run.
func TestApprovalAfterAMergeStartsFresh(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeMerged)
	h.approveAgain(t)
	h.step()
	wantFresh(t, h, f, retryRun)
}

func TestRetryWaitsForAnUnreadPullRequest(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	key := mergeKey(h.state().WorkItems[0].Repo, 12)
	h.reads.stateErr[key] = errors.New("no answer")
	before := h.state()
	for range 2 {
		rep := h.step()
		s := h.state()
		if len(f.got)+len(h.launcher.asked) != 0 || len(s.Intents) != 1 || s.WorkItems[0].Phase != before.WorkItems[0].Phase ||
			s.WorkItems[0].Approved == nil || !errors.Is(rep.BusyErr, orchestrator.ErrFollowUpBusy) {
			t.Fatalf("item %+v, follow-ups %+v, runs %v, busy %v", s.WorkItems[0], f.got, h.launcher.asked, rep.BusyErr)
		}
	}
	delete(h.reads.stateErr, key)
	h.step()
	wantFollowed(t, h, f, 1, retryRun)
}

// A busy retry keeps its attempt and its place in max_running.
func TestBusyRetryHoldsItsSlot(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	f.refuse = fmt.Errorf("%w: branch busy", orchestrator.ErrFollowUpBusy)
	s := h.state()
	s.WorkItems = append(s.WorkItems, o6Item("wi-2", orchestrator.PhaseQueued, o6Now()))
	_, etag, err := h.node.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.node.Save(t.Context(), s, etag); err != nil {
		t.Fatal(err)
	}
	h.tick.Caps.MaxRunning = 1
	h.step()
	wantFollowed(t, h, f, 1, retryRun)
	if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseRunning {
		t.Fatalf("item %+v", w)
	}
}

// A retry that cannot start for a day blocks its item with the cause, and its
// slot goes to the next approved item.
func TestBusyRetryBlocksAfter24h(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	f.refuse = fmt.Errorf("%w: branch busy", orchestrator.ErrFollowUpBusy)
	s := h.state()
	s.WorkItems = append(s.WorkItems, o6Item("wi-2", orchestrator.PhaseQueued, o6Now()))
	_, etag, err := h.node.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.node.Save(t.Context(), s, etag); err != nil {
		t.Fatal(err)
	}
	h.tick.Caps.MaxRunning = 1
	h.step()
	h.clock.at = o6Now().Add(24*time.Hour - time.Second)
	h.step()
	if w := h.state().WorkItems[0]; w.Phase != orchestrator.PhaseRunning || len(h.launcher.asked) != 0 {
		t.Fatalf("before the limit: item %+v, runs %v", w, h.launcher.asked)
	}
	// The cycle that blocks it still counts its slot; the next one hands it on.
	h.clock.at = o6Now().Add(24 * time.Hour)
	h.step()
	h.step()
	s = h.state()
	w := s.WorkItems[0]
	if w.Phase != orchestrator.PhaseBlocked || w.Note != "daemon: the follow-up could not start for 24h: branch busy" || s.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
		t.Fatalf("item %+v, intent %+v", w, s.Intents[1])
	}
	if len(h.launcher.asked) != 1 || h.launcher.asked[0] != retryThirdRun || s.WorkItems[1].Phase != orchestrator.PhaseRunning {
		t.Fatalf("the slot was not handed on: runs %v, item %+v", h.launcher.asked, s.WorkItems[1])
	}
}

// A state this release does not know is no answer: nothing starts.
func TestRetryWaitsForAnUnknownPullRequestState(t *testing.T) {
	h, f := retryHarness(t, 12, "queued-for-merge")
	rep := h.step()
	s := h.state()
	if len(f.got)+len(h.launcher.asked) != 0 || len(s.Intents) != 1 || s.WorkItems[0].Approved == nil ||
		!errors.Is(rep.BusyErr, orchestrator.ErrFollowUpBusy) || !strings.Contains(rep.BusyErr.Error(), "queued-for-merge") {
		t.Fatalf("item %+v, follow-ups %+v, runs %v, busy %v", s.WorkItems[0], f.got, h.launcher.asked, rep.BusyErr)
	}
}

// An edited item is other work, perhaps in another repository, and a halted or
// cancelled run was never the retry's to continue.
func TestApprovedAgainStartsFresh(t *testing.T) {
	for name, change := range map[string]func(*orchestrator.State){
		"edited": func(s *orchestrator.State) { s.WorkItems[0].Brief = "Another brief." },
		"halted": func(s *orchestrator.State) { s.Intents[0].Outcome = orchestrator.OutcomeRefused },
	} {
		t.Run(name, func(t *testing.T) {
			h, f := retryHarness(t, 12, orchestrator.MergeOpen)
			s := h.state()
			change(&s)
			_, etag, err := h.node.Load(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if err := h.node.Save(t.Context(), s, etag); err != nil {
				t.Fatal(err)
			}
			h.approveAgain(t)
			h.step()
			wantFresh(t, h, f, retryRun)
		})
	}
}

// Only a further attempt under one approval is a retry, its re-issue included.
func TestRetryIsMarkedForTheGate(t *testing.T) {
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	s := h.state()
	s.WorkItems[0].Escalation = &orchestrator.Escalation{Repo: s.WorkItems[0].Repo, RunID: "20261107-093000-dddd", Rung: escalation.R0, EnteredAt: o6Now(),
		Transitions: []orchestrator.Transition{{To: escalation.R0, Reason: escalation.ReasonRebase, At: o6Now()}}}
	_, etag, err := h.node.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.node.Save(t.Context(), s, etag); err != nil {
		t.Fatal(err)
	}
	h.step()
	h.clock.at = h.clock.at.Add(orchestrator.ClaimTTL)
	h.step()
	wantFollowed(t, h, f, 2, retryRun)
	for i, req := range f.got {
		if !req.Retry || !slices.Contains(req.Own, retryFirstRun) || !slices.Contains(req.Own, retryRun) || !slices.Contains(req.Own, "20261107-093000-dddd") {
			t.Fatalf("follow-up %d: retry %v, own %v", i, req.Retry, req.Own)
		}
		if req.First != retryFirstRun {
			t.Fatalf("follow-up %d: the approval's first attempt is %q, want %q", i, req.First, retryFirstRun)
		}
	}

	h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: retryRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed})
	h.step()
	h.approveAgain(t)
	h.step()
	wantFollowed(t, h, f, 3, retryThirdRun)
	if f.got[2].Retry || f.got[2].First != "" {
		t.Fatal("the first attempt under a new approval is marked a retry")
	}

	// An attempt of its own stands under the approval a bump names.
	now := o6Now()
	bump := &followUps{}
	startBump(t, bumpState(t, now, 1), now, bump)
	if len(bump.got) != 1 || bump.got[0].Retry {
		t.Fatalf("a release bump is marked a retry: %+v", bump.got)
	}
}

func TestAStoppedRetryIsNotPlannedAgain(t *testing.T) {
	const reason = "PR #12 has commits no run pushed; continue it with fugaro run --pr 12"
	h, f := retryHarness(t, 12, orchestrator.MergeOpen)
	f.refuse = fmt.Errorf("%w: %s", orchestrator.ErrFollowUpRefused, reason)
	h.step()
	stopped := func() {
		t.Helper()
		wantFollowed(t, h, f, 1, retryRun)
		s := h.state()
		if w := s.WorkItems[0]; w.Phase != orchestrator.PhaseBlocked || w.Note != "daemon: "+reason || w.Approved != nil || s.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
			t.Fatalf("item %+v, intent %+v", w, s.Intents[1])
		}
	}
	stopped()
	h.clock.at = h.clock.at.Add(time.Hour)
	h.step()
	stopped()
	// A restarted daemon has the node alone.
	h.tick = &orchestrator.Tick{Store: h.node, Runs: h.reader, Launcher: h.launcher, FollowUp: f, Mint: h.mint.mint, Caps: o6Caps(), Now: h.clock.now, Notifier: h.sink, Merge: h.tick.Merge}
	h.clock.at = h.clock.at.Add(time.Hour)
	h.step()
	stopped()
}
