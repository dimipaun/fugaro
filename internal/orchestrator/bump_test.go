package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

var bumpNow = time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)

// bumpHarness is a tick over s whose wi-1 run left PR 12 and whose upstream
// records publish java-api.
func bumpHarness(t *testing.T, s orchestrator.State) (*harness, *followUps) {
	t.Helper()
	s.WorkItems[1].Repo = "owner/upstream"
	h := newHarness(t, s, bumpNow, bumpRun, "20261107-110000-eeee")
	f := &followUps{}
	h.tick.FollowUp = f
	h.reader.reports = []orchestrator.RunReport{{RunID: bumpFirstRun, Started: true, PRNumber: 12}}
	h.tick.Upstream = func(_ context.Context, repo string, _ []string) (*runstore.Record, error) {
		name := "java-api"
		if repo != "owner/upstream" {
			name = "py-api"
		}
		return &runstore.Record{
			RunID:        "20261107-080000-cccc",
			Publications: []runstore.Publication{{Name: name, Version: "1.2.0-abc", Status: runstore.PublicationPublished}},
		}, nil
	}
	return h, f
}

func bumpNames(req orchestrator.FollowUpRequest) string {
	var out []string
	for _, b := range req.Spec.ReleaseBump {
		out = append(out, b.Name)
	}
	return strings.Join(out, ",")
}

func TestBumpOnUpstreamDone(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	h.step()
	if len(f.got) != 1 {
		t.Fatalf("%d follow-ups, want one", len(f.got))
	}
	spec := f.got[0].Spec
	if spec.PR != 12 || bumpNames(f.got[0]) != "java-api" || len(h.launcher.asked) != 0 {
		t.Fatalf("spec %+v", spec)
	}
	if want := []string{"owner/other", "owner/upstream"}; !slices.Equal(spec.Context, want) {
		t.Fatalf("context %v, want %v", spec.Context, want)
	}
	if len(spec.PublicationInputs) != 1 || spec.PublicationInputs[0].Version != "1.2.0-abc" || spec.PublicationInputs[0].Repo != "owner/upstream" {
		t.Fatalf("inputs %+v", spec.PublicationInputs)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseReview {
		t.Fatalf("phase %s", w.Phase)
	}
}

func TestBumpWaitsForEveryUpstream(t *testing.T) {
	two := func(phase orchestrator.Phase) orchestrator.State {
		s := bumpState(t, bumpNow, 1)
		up := s.WorkItems[1]
		up.ID, up.Repo, up.Phase = "up2", "owner/second", phase
		s.WorkItems = append(s.WorkItems, up)
		s.WorkItems[0].PublicationsFrom = []string{"up:java-api", "up2:py-api"}
		digest := orchestrator.SpecDigest(s.WorkItems[0])
		return mustApply(t, s, orchestrator.Person, "owner", bumpNow, approveOp("wi-1", digest))
	}
	h, f := bumpHarness(t, two(orchestrator.PhaseReview))
	h.step()
	if len(f.got) != 0 {
		t.Fatalf("bumped with an open upstream: %+v", f.got)
	}
	h, f = bumpHarness(t, two(orchestrator.PhaseDone))
	h.step()
	if len(f.got) != 1 || bumpNames(f.got[0]) != "java-api,py-api" {
		t.Fatalf("follow-ups %+v", f.got)
	}
}

// A downstream that reaches review after its upstream merged is bumped too.
func TestBumpAfterLateLaunch(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	s.WorkItems[0].Phase = orchestrator.PhaseRunning
	h, f := bumpHarness(t, s)
	h.step()
	if len(f.got) != 0 {
		t.Fatalf("bumped a running item: %+v", f.got)
	}
	s = h.state()
	s = mustApply(t, s, orchestrator.Daemon, "d", bumpNow, phaseOp("wi-1", ptr(orchestrator.PhaseReview), nil))
	h, f = bumpHarness(t, s)
	h.step()
	if len(f.got) != 1 {
		t.Fatalf("%d follow-ups", len(f.got))
	}
}

// A restarted daemon derives the same answer from the node.
func TestBumpAfterRestart(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	h.step()
	restarted := *h.tick
	restarted.Now = clockAt(bumpNow.Add(time.Second))
	if _, err := restarted.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 1 {
		t.Fatalf("%d follow-ups after a restart, want the one", len(f.got))
	}
}

func TestBumpWaitsForNextAt(t *testing.T) {
	for next, want := range map[int64]int{bumpNow.Unix() + 1: 0, bumpNow.Unix(): 1} {
		s := bumpState(t, bumpNow, 1)
		s.WorkItems[0].Bump = &orchestrator.BumpState{Tries: 1, NextAt: next}
		h, f := bumpHarness(t, s)
		h.step()
		if len(f.got) != want {
			t.Errorf("next_at %d: %d follow-ups, want %d", next-bumpNow.Unix(), len(f.got), want)
		}
	}
}

func TestBumpNotAgainWhenDone(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	s.WorkItems[0].Bump = &orchestrator.BumpState{Done: true}
	h, f := bumpHarness(t, s)
	h.step()
	if len(f.got) != 0 {
		t.Fatalf("bumped again: %+v", f.got)
	}
}

func TestBumpSkips(t *testing.T) {
	for name, c := range map[string]struct {
		state func(*orchestrator.State)
		tick  func(*harness)
	}{
		"held": {state: func(s *orchestrator.State) {
			s.Facts[orchestrator.HoldFactKey("wi-1")] = orchestrator.Fact{Value: "wait", By: orchestrator.Person}
		}},
		"never approved": {state: func(s *orchestrator.State) { s.WorkItems[0].Approved, s.WorkItems[0].SpentApprovalAt = nil, nil }},
		"edited since":   {state: func(s *orchestrator.State) { s.WorkItems[0].Brief = "another" }},
		"no pr":          {tick: func(h *harness) { h.reader.reports = nil }},
		"no launcher":    {tick: func(h *harness) { h.tick.FollowUp = nil }},
		"kill switch":    {tick: func(h *harness) { h.tick.Caps.KillSwitch = true }},
		"claimed":        {tick: func(h *harness) { h.tick.Claims = heldElsewhere{} }},
		"paused": {state: func(s *orchestrator.State) {
			s.Decisions = append(s.Decisions, orchestrator.Decision{ID: orchestrator.WorkspaceDecisionID + "-1", Question: "go on?", WaitingOn: orchestrator.OnPerson, At: bumpNow})
		}},
	} {
		s := bumpState(t, bumpNow, 1)
		if c.state != nil {
			c.state(&s)
		}
		h, f := bumpHarness(t, s)
		if c.tick != nil {
			c.tick(h)
		}
		rep := h.step()
		if len(f.got) != 0 || (name == "claimed" && rep.Skipped != 1) {
			t.Errorf("%s: %d follow-ups, skipped %d", name, len(f.got), rep.Skipped)
		}
	}
}

func TestBumpRespectsRoom(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	other := s.WorkItems[0]
	other.ID, other.Phase = "wi-2", orchestrator.PhaseReview
	other.Approved = nil
	s.WorkItems = append(s.WorkItems, other)
	s = mustApply(t, s, orchestrator.Person, "owner", bumpNow, approveOp("wi-2", orchestrator.SpecDigest(other)))
	h, f := bumpHarness(t, s)
	h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: other.RunID, Started: true, PRNumber: 12})
	h.tick.Caps.MaxPerCycle = 1
	h.step()
	if len(f.got) != 1 {
		t.Fatalf("%d follow-ups with room for one", len(f.got))
	}
}

// A launch error leaves the intent; the next try reuses its run id.
func TestBumpReissuesOnError(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	f.refuse = errors.New("the backend is down")
	if _, err := h.tick.Step(context.Background()); err == nil {
		t.Fatal("a launch error did not fail the cycle")
	}
	f.refuse = nil
	h.tick.Now = clockAt(bumpNow.Add(orchestrator.ClaimTTL))
	h.step()
	if len(f.got) != 2 || f.got[1].RunID != f.got[0].RunID || f.got[1].Spec.PR != 12 {
		t.Fatalf("follow-ups %+v", f.got)
	}
}

func TestBumpBusyBlocksAfter24h(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
	h.step()
	h.tick.Now = clockAt(bumpNow.Add(24*time.Hour - time.Second))
	if rep := h.step(); rep.Outcome != orchestrator.CycleInFlight {
		t.Fatalf("a cycle waiting on a busy bump ended %q", rep.Outcome)
	}
	if w, _ := h.state().Item("wi-1"); w.Phase != orchestrator.PhaseReview {
		t.Fatalf("blocked early: %+v", w)
	}
	h.tick.Now = clockAt(bumpNow.Add(24 * time.Hour))
	h.step()
	s := h.state()
	w, _ := s.Item("wi-1")
	if w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "24h") || strings.Contains(w.Note, "orchestrator:") || !strings.Contains(w.Note, "a pause stands") || s.Intents[1].Outcome != orchestrator.OutcomeAbandoned {
		t.Fatalf("item %+v, intent %+v", w, s.Intents[1])
	}
}

// A bump that waits holds no max_running slot, and takes one when it starts.
func TestBumpWaitingIsNotRunning(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	h, f := bumpHarness(t, s)
	f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
	h.tick.Caps.MaxRunning = 1
	h.step()

	s = h.state()
	queued := s.WorkItems[0]
	queued.ID, queued.Phase, queued.Context, queued.PublicationsFrom, queued.Approved = "wi-2", orchestrator.PhaseQueued, nil, nil, nil
	queued.RunID, queued.Attempts, queued.SpentApprovalAt = "", 0, nil
	s.WorkItems = append(s.WorkItems, queued)
	s = mustApply(t, s, orchestrator.Person, "owner", bumpNow, approveOp("wi-2", orchestrator.SpecDigest(queued)))
	h, f = bumpHarness(t, s)
	f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
	h.tick.Caps.MaxRunning = 1
	h.mint.runs = []string{"20261107-120000-ffff"}
	// Past ClaimTTL the bump's re-issue is planned first, and hands its slot on.
	h.tick.Now = clockAt(bumpNow.Add(orchestrator.ClaimTTL))
	h.step()
	if len(h.launcher.asked) != 1 {
		t.Fatalf("the waiting bump held the only slot: items %v", h.launcher.asked)
	}

	// wi-2 now runs in the only slot, so the bump is not asked.
	h.reader.reports = append(h.reader.reports, orchestrator.RunReport{RunID: h.launcher.asked[0], Started: true})
	asked := len(f.got)
	h.tick.Now = clockAt(bumpNow.Add(time.Hour))
	h.step()
	if len(f.got) != asked {
		t.Fatalf("a waiting bump was started past max_running: %d", len(f.got)-asked)
	}
}

func TestBumpContextCap(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	s.WorkItems[0].Context = []string{"owner/a", "owner/b", "owner/c", "owner/d", "owner/e"}
	s = mustApply(t, s, orchestrator.Person, "owner", bumpNow, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))
	h, f := bumpHarness(t, s)
	rep := h.step()
	if len(f.got) != 0 || !errors.Is(rep.PinErr, orchestrator.ErrContextPin) {
		t.Fatalf("follow-ups %d, pin %v", len(f.got), rep.PinErr)
	}
	s.WorkItems[0].Context[4] = "owner/upstream"
	s = mustApply(t, s, orchestrator.Person, "owner", bumpNow, approveOp("wi-1", orchestrator.SpecDigest(s.WorkItems[0])))
	h, f = bumpHarness(t, s)
	h.step()
	if len(f.got) != 1 || len(f.got[0].Spec.Context) != 5 {
		t.Fatalf("follow-ups %+v", f.got)
	}
}

func TestBumpHeldWaitingIsNotAsked(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
	h.step()
	s := h.state()
	s.Facts = map[string]orchestrator.Fact{orchestrator.HoldFactKey("wi-1"): {Value: "wait", By: orchestrator.Person}}
	h, f = bumpHarness(t, s)
	h.tick.Now = clockAt(bumpNow.Add(orchestrator.ClaimTTL))
	h.step()
	if len(f.got) != 0 {
		t.Fatalf("a held item's bump was asked: %+v", f.got)
	}
}

// busyFor is a launcher busy for one item's follow-ups.
type busyFor struct {
	followUps
	item string
}

func (b *busyFor) LaunchFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) error {
	_ = b.followUps.LaunchFollowUp(ctx, req)
	if req.Item.ID == b.item {
		return orchestrator.ErrFollowUpBusy
	}
	return nil
}

// A busy bump plans the node again: the one re-issued beside it is not.
func TestBumpReissuedOnceOverAReplan(t *testing.T) {
	s := bumpState(t, bumpNow, 1)
	other := s.WorkItems[0]
	other.ID, other.Approved = "wi-2", nil
	s.WorkItems = append(s.WorkItems, other)
	s = mustApply(t, s, orchestrator.Person, "owner", bumpNow, approveOp("wi-2", orchestrator.SpecDigest(other)))
	h, f := bumpHarness(t, s)
	f.refuse = fmt.Errorf("%w: a pause stands", orchestrator.ErrFollowUpBusy)
	h.step()
	s = h.state()
	h, _ = bumpHarness(t, s)
	b := &busyFor{item: "wi-2"}
	h.tick.FollowUp = b
	h.tick.Now = clockAt(bumpNow.Add(orchestrator.ClaimTTL))
	h.step()
	if len(b.got) != 2 {
		t.Fatalf("%d follow-ups asked, want each bump once", len(b.got))
	}
}

// The inputs are what the pull request's own run was launched with.
func TestBumpKeepsTheRunsPins(t *testing.T) {
	for repo, want := range map[string]string{"owner/upstream": "1.0.0-old", "owner/elsewhere": "1.2.0-abc"} {
		s := bumpState(t, bumpNow, 1)
		s.Intents[0].PublicationInputs = []orchestrator.PublicationInput{{Name: "java-api", Version: "1.0.0-old", Run: "20261107-070000-dddd", Repo: repo, PR: 7}}
		h, f := bumpHarness(t, s)
		h.step()
		if len(f.got) != 1 || f.got[0].Spec.PublicationInputs[0].Version != want {
			t.Errorf("run's input from %s: %+v", repo, f.got)
		}
	}
}
