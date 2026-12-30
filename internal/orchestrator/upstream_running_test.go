package orchestrator_test

import (
	"context"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// runningRecord is upRecord of a run still going, with its pull request open.
func runningRecord(pubs ...runstore.Publication) *runstore.Record {
	rec := upRecord(pubs...)
	rec.Status, rec.PR = runstore.StatusRunning, &runstore.PRRef{Number: 7}
	return rec
}

func libAt(status runstore.PublicationStatus) runstore.Publication {
	return runstore.Publication{Name: "lib", Version: "1.0.0-abc", Status: status}
}

// runningHarness is upHarness with the upstream's attempt open and its run going.
func runningHarness(t *testing.T, rec *runstore.Record, edit func(*orchestrator.WorkItem)) *harness {
	t.Helper()
	now := o6Now()
	a, it := o6OpenItem("a", upRun, now, now)
	b := workItemOf("b")
	edit(&b)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, o6ApprovedBy(b, now)}, []orchestrator.Intent{it}), now, "20261107-120000-bbbb")
	h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}}
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return rec, nil }
	return h
}

// wantWaiting is b queued, with nothing started and nobody asked.
func wantWaiting(t *testing.T, h *harness) {
	t.Helper()
	h.step()
	got := h.state()
	if p := itemPhase(t, got, "b"); p != orchestrator.PhaseQueued || len(h.launcher.asked) != 0 || len(got.Decisions) != 0 {
		t.Fatalf("b is %s, launches %v, decisions %+v, want it waiting", p, h.launcher.asked, got.Decisions)
	}
	if p := itemPhase(t, got, "a"); p != orchestrator.PhaseRunning {
		t.Fatalf("a is %s, so this proves nothing about a running upstream", p)
	}
}

func TestRunningUpstreamUnlocksPublication(t *testing.T) {
	for _, status := range []runstore.PublicationStatus{runstore.PublicationPublished, runstore.PublicationReused} {
		h := runningHarness(t, runningRecord(libAt(status)), byPublication)
		h.step()
		if len(h.launcher.specs) != 1 {
			t.Fatalf("%s: %d launches, want b's", status, len(h.launcher.specs))
		}
		in := h.launcher.specs[0].PublicationInputs
		if len(in) != 1 || in[0].Version != "1.0.0-abc" || in[0].Run != upRun || in[0].PR != 7 {
			t.Fatalf("%s: b was launched on %+v", status, in)
		}
	}
}

func TestRunningUpstreamFailedPublicationWaits(t *testing.T) {
	published := libAt(runstore.PublicationPublished)
	ready := runningRecord(published)
	ready.Status, ready.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	both := func(w *orchestrator.WorkItem) { w.PublicationsFrom = []string{"a:lib", "a:other"} }
	for name, tc := range map[string]struct {
		rec  *runstore.Record
		edit func(*orchestrator.WorkItem)
	}{
		"failed":                 {runningRecord(libAt(runstore.PublicationFailed)), byPublication},
		"missing":                {runningRecord(), byPublication},
		"twice":                  {runningRecord(published, published), byPublication},
		"one of two names":       {runningRecord(published), both},
		"no record":              {nil, byPublication},
		"an earlier ready run's": {ready, byPublication},
	} {
		t.Run(name, func(t *testing.T) { wantWaiting(t, runningHarness(t, tc.rec, tc.edit)) })
	}
}

func TestRunningUpstreamNeverUnlocksItemContext(t *testing.T) {
	rec := runningRecord(libAt(runstore.PublicationPublished))
	for name, edit := range map[string]func(*orchestrator.WorkItem){
		"context alone":             byContext,
		"context and a publication": func(w *orchestrator.WorkItem) { byContext(w); byPublication(w) },
	} {
		t.Run(name, func(t *testing.T) { wantWaiting(t, runningHarness(t, rec, edit)) })
	}
}

func TestRunningUpstreamWithoutPRWaits(t *testing.T) {
	rec := runningRecord(libAt(runstore.PublicationPublished))
	rec.PR = nil
	wantWaiting(t, runningHarness(t, rec, byPublication))
}

// A plan with no reading of the records starts nothing on a running upstream.
func TestRunningUpstreamNilMapWaits(t *testing.T) {
	h := runningHarness(t, runningRecord(libAt(runstore.PublicationPublished)), byPublication)
	view := orchestrator.RunView{Runs: []orchestrator.Run{{RunID: upRun, Started: true}}}
	if got := orchestrator.Plan(h.state(), view, h.tick.Caps, o6Now()); len(got) != 0 {
		t.Fatalf("planned %+v", got)
	}
}

// Past running, a record still going is none: today's answers stand.
func TestReviewUpstreamIgnoresRunningRecord(t *testing.T) {
	rec := runningRecord(libAt(runstore.PublicationPublished))
	h := upHarness(t, orchestrator.PhaseReview, rec, byContext)
	h.step()
	if got := h.state(); len(got.Intents) != 0 || len(got.Decisions) != 0 {
		t.Fatalf("@item: intents %+v, decisions %+v, want it waiting", got.Intents, got.Decisions)
	}
	h = upHarness(t, orchestrator.PhaseDone, rec, byPublication)
	h.step()
	h.step()
	if got := h.state(); len(got.Intents) != 0 || itemPhase(t, got, "b") != orchestrator.PhaseBlocked {
		t.Fatalf("publication: intents %+v, b %s, want it blocked", got.Intents, itemPhase(t, got, "b"))
	}
}

func TestBumpIgnoresRunningUpstreamRecord(t *testing.T) {
	h, f := bumpHarness(t, bumpState(t, bumpNow, 1))
	read := h.tick.Upstream
	h.tick.Upstream = func(ctx context.Context, repo string, ids []string) (*runstore.Record, error) {
		rec, err := read(ctx, repo, ids)
		rec.Status, rec.PR = runstore.StatusRunning, &runstore.PRRef{Number: 7}
		return rec, err
	}
	h.step()
	if len(f.got) != 0 {
		t.Fatalf("bumped off a running record: %+v", f.got)
	}
}

// The stalled step's follow-up reads no pins, so upstreamState alone holds it.
func TestRunningUpstreamHoldsAStalledFollowUp(t *testing.T) {
	now := o6Now()
	for name, tc := range map[string]struct {
		status runstore.PublicationStatus
		edit   func(*orchestrator.WorkItem)
		want   int
	}{
		"published":          {runstore.PublicationPublished, byPublication, 1},
		"publication failed": {runstore.PublicationFailed, byPublication, 0},
		"@item":              {runstore.PublicationPublished, byContext, 0},
	} {
		t.Run(name, func(t *testing.T) {
			a, ai := o6OpenItem("a", upRun, now, now)
			b, bi := o6FailedItem("b", now.Add(-time.Hour), now.Add(-30*time.Minute))
			tc.edit(&b)
			b = o6ApprovedBy(b, now.Add(-time.Hour))
			bi.SpecDigest = orchestrator.SpecDigest(b)
			h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{ai, bi}), now, "20261107-120500-ff01")
			h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true, PRNumber: 7}}
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
				return runningRecord(libAt(tc.status)), nil
			}
			seams := &stalledSeams{read: stalledOnce(42, failure.VerifyTimeout)}
			h.tick.Stalled = seams.seams()
			h.step()
			if len(seams.launch) != tc.want {
				t.Fatalf("%d follow-ups, want %d", len(seams.launch), tc.want)
			}
		})
	}
}

// The ladder's resume waits for review, whatever its upstream published early.
func TestRunningUpstreamHoldsTheLadderResume(t *testing.T) {
	now := o6Now()
	at := now.Add(-2 * time.Hour)
	for phase, want := range map[orchestrator.Phase]bool{orchestrator.PhaseRunning: false, orchestrator.PhaseReview: true} {
		b := spentItem(t, "b", now, at)
		b.Phase = orchestrator.PhaseFailed
		byPublication(&b)
		b.Escalation = atRung1(now.Add(-90*time.Minute), 0)
		a, ai := o6OpenItem("a", upRun, now, now)
		a.Phase = phase
		s := tickState(t, now, []orchestrator.WorkItem{a, b}, append(twoAttempts("b", at, now.Add(-100*time.Minute), b), ai))
		if _, ok := orchestrator.LadderLaunch(s, b, orchestrator.RunView{}, o6Caps(), now); ok != want {
			t.Errorf("upstream %s: the resume is planned: %v, want %v", phase, ok, want)
		}
	}
}
