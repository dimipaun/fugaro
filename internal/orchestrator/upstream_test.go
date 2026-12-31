package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const upRun = "20261107-080000-aaaa"

// upHarness is a tick over upstream "a" in phase and an approved, queued "b"
// that edit made name it; rec is what upstreamRecord answers for a.
func upHarness(t *testing.T, phase orchestrator.Phase, rec *runstore.Record, edit func(*orchestrator.WorkItem)) *harness {
	t.Helper()
	now := o6Now()
	a := workItemOf("a")
	a.Phase, a.RunID = phase, upRun
	b := workItemOf("b")
	edit(&b)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, o6ApprovedBy(b, now)}, nil), now, "20261107-120000-bbbb")
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return rec, nil }
	indexed(h, o6Now().Add(time.Minute))
	return h
}

// indexed makes at the moment the run index is folded through.
func indexed(h *harness, at time.Time) {
	h.tick.IndexedThrough = func(context.Context) (time.Time, error) { return at, nil }
}

func byContext(w *orchestrator.WorkItem)     { w.Context = []string{"owner/repo@item:a"} }
func byPublication(w *orchestrator.WorkItem) { w.PublicationsFrom = []string{"a:lib"} }

func upRecord(pubs ...runstore.Publication) *runstore.Record {
	return &runstore.Record{RunID: upRun, PushedHead: strings.Repeat("a", 40), Publications: pubs}
}

func itemPhase(t *testing.T, s orchestrator.State, id string) orchestrator.Phase {
	t.Helper()
	w, ok := s.Item(id)
	if !ok {
		t.Fatalf("no item %s", id)
	}
	return w.Phase
}

// The daemon leaves the item it blocks approved, and it still waits on a person.
func TestBlockedByTheDaemonNeedsAPerson(t *testing.T) {
	h := upHarness(t, orchestrator.PhaseCancelled, nil, byContext)
	h.step()
	s := h.state()
	b, ok := s.Item("b")
	if !ok || b.Phase != orchestrator.PhaseBlocked || b.Approved == nil {
		t.Fatalf("want b blocked and still approved: %+v", b)
	}
	if !s.NeedsPerson(b) {
		t.Error("a blocked item needs a person")
	}
}

func TestReadyUnlock(t *testing.T) {
	published := upRecord(runstore.Publication{Name: "lib", Version: "1.0.0", Status: runstore.PublicationReused})
	for name, tc := range map[string]struct {
		phase    orchestrator.Phase
		rec      *runstore.Record
		edit     func(*orchestrator.WorkItem)
		launches int
	}{
		"@item at review":           {orchestrator.PhaseReview, upRecord(), byContext, 1},
		"@item at done":             {orchestrator.PhaseDone, nil, byContext, 1},
		"@item with no ready run":   {orchestrator.PhaseReview, nil, byContext, 0},
		"@item still queued":        {orchestrator.PhaseQueued, upRecord(), byContext, 0},
		"publication taken":         {orchestrator.PhaseReview, published, byPublication, 1},
		"publication of a new kind": {orchestrator.PhaseReview, upRecord(runstore.Publication{Name: "lib", Status: "later"}), byPublication, 0},
	} {
		t.Run(name, func(t *testing.T) {
			h := upHarness(t, tc.phase, tc.rec, tc.edit)
			h.step()
			got := h.state()
			n := 0
			for _, it := range got.Intents {
				if orchestrator.IntentItem(it.ID) == "b" {
					n++
				}
			}
			if n != tc.launches || len(got.Decisions) != 0 {
				t.Fatalf("b was launched %d times (want %d), decisions %+v", n, tc.launches, got.Decisions)
			}
		})
	}
}

// TestUpstreamWaitsAreKeptPerNode: a later node's upstream step must not drop
// an earlier node's waits, nor lend its own to an item of the same id.
func TestUpstreamWaitsAreKeptPerNode(t *testing.T) {
	now := o6Now()
	pending := upRecord(runstore.Publication{Name: "lib", Status: "later"})
	a := workItemOf("a")
	a.Phase, a.RunID = orchestrator.PhaseDone, upRun
	b := workItemOf("b")
	byPublication(&b)
	waiting := []orchestrator.WorkItem{a, o6ApprovedBy(b, now)}
	ready := []orchestrator.WorkItem{o6ApprovedBy(workItemOf("b"), now)}
	for name, tc := range map[string]struct {
		main, shard []orchestrator.WorkItem
		want        orchestrator.CycleOutcome
	}{
		"an earlier node waits":        {waiting, nil, orchestrator.CycleIdle},
		"one id, the later node waits": {ready, waiting, orchestrator.CycleEmpty},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, tickState(t, now, tc.main, nil), now)
			h.withShard(t, orchestrator.ShardBacklog, tickState(t, now, tc.shard, nil))
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return pending, nil }
			// Nothing launches, so the outcome is read off what is left to start.
			h.tick.Caps.KillSwitch = true
			if rep := h.step(); rep.Outcome != tc.want {
				t.Fatalf("the cycle ended %q, want %q", rep.Outcome, tc.want)
			}
		})
	}
}

func TestPlainDependsStillWaitsForMerge(t *testing.T) {
	h := upHarness(t, orchestrator.PhaseReview, upRecord(), func(w *orchestrator.WorkItem) { w.DependsOn = []string{"a"} })
	h.step()
	if got := h.state(); len(got.Intents) != 0 {
		t.Fatalf("a plain dependency started at review: %+v", got.Intents)
	}
}

func TestDeadUpstreamBlocks(t *testing.T) {
	failed := runstore.Publication{Name: "lib", Status: runstore.PublicationFailed}
	ok := runstore.Publication{Name: "lib", Status: runstore.PublicationPublished}
	for name, tc := range map[string]struct {
		phase orchestrator.Phase
		rec   *runstore.Record
		edit  func(*orchestrator.WorkItem)
	}{
		"cancelled":           {orchestrator.PhaseCancelled, nil, byContext},
		"failed, no attempt":  {orchestrator.PhaseFailed, nil, byContext},
		"publication failed":  {orchestrator.PhaseReview, upRecord(failed), byPublication},
		"publication missing": {orchestrator.PhaseDone, nil, byPublication},
		"publication twice":   {orchestrator.PhaseReview, upRecord(ok, ok), byPublication},
	} {
		t.Run(name, func(t *testing.T) {
			h := upHarness(t, tc.phase, tc.rec, tc.edit)
			h.step()
			h.step() // an absent publication is a fact only on the second look
			got := h.state()
			if p := itemPhase(t, got, "b"); p != orchestrator.PhaseBlocked {
				t.Fatalf("b is %s, not blocked", p)
			}
			w, _ := got.Item("b")
			if len(got.Decisions) != 1 || !strings.HasPrefix(w.Note, "daemon: upstream a ") || len(got.Intents) != 0 {
				t.Fatalf("decisions %+v, note %q, intents %+v", got.Decisions, w.Note, got.Intents)
			}
			rev := h.rev()
			h.step()
			if h.rev() != rev {
				t.Fatalf("a second tick wrote again: %+v", h.state().Decisions)
			}
		})
	}
}

func TestDeadUpstreamBlocksNotALaunchedItem(t *testing.T) {
	now := o6Now()
	a := workItemOf("a")
	a.Phase = orchestrator.PhaseCancelled
	b, it := o6OpenItem("b", upRun, now, now)
	byContext(&b)
	b = o6ApprovedBy(b, now)
	it.SpecDigest = orchestrator.SpecDigest(b)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{it}), now)
	h.reader.reports = []orchestrator.RunReport{{RunID: upRun, Started: true}}
	h.step()
	got := h.state()
	if p := itemPhase(t, got, "b"); p != orchestrator.PhaseRunning || len(got.Decisions) != 1 {
		t.Fatalf("b is %s with decisions %+v", p, got.Decisions)
	}
}

func TestDeadUpstreamBlocksNothingWhileARetryIsPending(t *testing.T) {
	now := o6Now()
	a, it := o6OpenItem("a", upRun, now.Add(-2), now.Add(-1))
	a.Phase, it.Outcome = orchestrator.PhaseFailed, orchestrator.OutcomeFailed
	b := workItemOf("b")
	byContext(&b)
	h := newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, b}, []orchestrator.Intent{it}), now, "20261107-120000-bbbb")
	h.step()
	got := h.state()
	if p := itemPhase(t, got, "b"); p != orchestrator.PhaseQueued || len(got.Decisions) != 0 {
		t.Fatalf("b is %s with decisions %+v while a's retry stands", p, got.Decisions)
	}
}

// An upstream named only by context or publications_from is kept, as one named
// by depends_on is.
func TestRetentionKeepsAnUpstream(t *testing.T) {
	now := o6Now()
	for name, edit := range map[string]func(*orchestrator.WorkItem){"context": byContext, "publications_from": byPublication} {
		t.Run(name, func(t *testing.T) {
			a := workItemOf("a")
			a.Phase = orchestrator.PhaseDone
			b := workItemOf("b")
			edit(&b)
			s := tickState(t, now, []orchestrator.WorkItem{a, b}, nil)
			_, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{
				{Op: orchestrator.OpWorkItemArchive, Archive: &orchestrator.ArchiveOp{ID: "a", Outcome: "done"}},
			}}, orchestrator.Actor{Class: orchestrator.Session, Name: "owner", Now: now})
			if err == nil || !strings.Contains(err.Error(), "named by") {
				t.Errorf("archiving a named upstream: %v", err)
			}
			// Enough aged, abandoned items that the compaction takes what it may.
			big := agedItemsState(t, now, 30)
			b = workItemOf("b")
			edit(&b)
			// The same field, naming one of the abandoned items.
			for k, e := range b.Context {
				b.Context[k] = strings.Replace(e, "item:a", "item:wi-old-ab", 1)
			}
			for k, e := range b.PublicationsFrom {
				b.PublicationsFrom[k] = strings.Replace(e, "a:", "wi-old-ab:", 1)
			}
			big.WorkItems = append(big.WorkItems, b)
			got, rep := orchestrator.Compact(big, now)
			if _, ok := got.Item("wi-old-ab"); !ok || len(rep.Aged) == 0 {
				t.Errorf("the compaction aged %d items and kept the named one: %v", len(rep.Aged), ok)
			}
		})
	}
}

// Forty dead dependents are more than one patch takes: the ones left for the
// next cycle must not launch meanwhile.
func TestDeadUpstreamPastOnePatchLaunchesNone(t *testing.T) {
	now := o6Now()
	a := workItemOf("a")
	a.Phase, a.RunID = orchestrator.PhaseReview, upRun
	items := []orchestrator.WorkItem{a}
	for i := range 40 {
		w := workItemOf(fmt.Sprintf("b%02d", i))
		byPublication(&w)
		items = append(items, o6ApprovedBy(w, now))
	}
	h := newHarness(t, tickState(t, now, items, nil), now, "20261107-120000-bbbb")
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
		return upRecord(runstore.Publication{Name: "lib", Status: runstore.PublicationFailed}), nil
	}
	indexed(h, now.Add(time.Minute))
	h.step()
	h.step()
	h.step()
	got := h.state()
	if len(got.Intents) != 0 {
		t.Fatalf("%d dependents of a failed publication launched", len(got.Intents))
	}
	for _, w := range got.WorkItems[1:] {
		if w.Phase != orchestrator.PhaseBlocked {
			t.Fatalf("%s is %s, not blocked", w.ID, w.Phase)
		}
	}
}

func TestUpstreamReadErrorHoldsOnlyItsDependents(t *testing.T) {
	now := o6Now()
	a := workItemOf("a")
	a.Phase, a.RunID = orchestrator.PhaseReview, upRun
	b := workItemOf("b")
	byPublication(&b)
	items := []orchestrator.WorkItem{a, o6ApprovedBy(b, now), o6ApprovedBy(workItemOf("c"), now)}
	h := newHarness(t, tickState(t, now, items, nil), now, "20261107-120000-bbbb")
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
		return nil, errors.New("bucket unavailable")
	}
	h.step()
	got := h.state()
	if len(got.Intents) != 1 || orchestrator.IntentItem(got.Intents[0].ID) != "c" || len(got.Decisions) != 0 {
		t.Fatalf("intents %+v, decisions %+v, want c alone launched", got.Intents, got.Decisions)
	}
}

// The index of an upstream's later runs lags, so what it does not show is no
// fact until it is folded through the moment the daemon first missed it.
func TestUpstreamPublicationMissingWaitsForTheIndex(t *testing.T) {
	now := o6Now()
	other := upRecord()
	going := func(left time.Duration) *runstore.Record {
		rec, end := runningRecord(), now.Add(left)
		rec.Deadline = &end
		return rec
	}
	// Its deadline is set once it has read its configuration.
	starting := func(ago time.Duration) *runstore.Record {
		rec := runningRecord()
		rec.Deadline, rec.StartedAt = nil, now.Add(-ago)
		return rec
	}
	for name, tc := range map[string]struct {
		phase   orchestrator.Phase
		rec     *runstore.Record
		through func(context.Context) (time.Time, error)
		want    orchestrator.Phase
	}{
		"folded before":          {orchestrator.PhaseDone, other, func(context.Context) (time.Time, error) { return now, nil }, orchestrator.PhaseQueued},
		"never folded":           {orchestrator.PhaseDone, other, func(context.Context) (time.Time, error) { return time.Time{}, nil }, orchestrator.PhaseQueued},
		"unreadable":             {orchestrator.PhaseDone, other, func(context.Context) (time.Time, error) { return now.Add(time.Hour), errors.New("down") }, orchestrator.PhaseQueued},
		"no reading":             {orchestrator.PhaseDone, other, nil, orchestrator.PhaseQueued},
		"folded since":           {orchestrator.PhaseDone, other, func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseBlocked},
		"merged unready":         {orchestrator.PhaseDone, nil, func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseBlocked},
		"a draft in review":      {orchestrator.PhaseReview, nil, func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseBlocked},
		"a follow-up going":      {orchestrator.PhaseReview, going(time.Hour), func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseQueued},
		"a follow-up starting":   {orchestrator.PhaseReview, starting(time.Minute), func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseQueued},
		"one that never started": {orchestrator.PhaseReview, starting(4 * time.Hour), func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseBlocked},
		"a dead follow-up":       {orchestrator.PhaseReview, going(-time.Hour), func(context.Context) (time.Time, error) { return now.Add(time.Second), nil }, orchestrator.PhaseBlocked},
	} {
		t.Run(name, func(t *testing.T) {
			h := upHarness(t, tc.phase, tc.rec, byPublication)
			h.tick.IndexedThrough = tc.through
			h.step()
			if got := h.state(); itemPhase(t, got, "b") != orchestrator.PhaseQueued || len(got.Decisions) != 0 {
				t.Fatalf("the first look blocked b: %+v", got.Decisions)
			}
			for range 2 {
				h.step()
			}
			got := h.state()
			if p := itemPhase(t, got, "b"); p != tc.want || len(got.Intents) != 0 {
				t.Fatalf("b is %s, intents %+v, want %s and none", p, got.Intents, tc.want)
			}
		})
	}
}

// A follow-up outside the item that the index shows later unblocks the wait.
func TestUpstreamFollowUpFoldedLaterLaunches(t *testing.T) {
	h := upHarness(t, orchestrator.PhaseDone, nil, byPublication)
	indexed(h, time.Time{})
	h.step()
	h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) {
		return upRecord(libVersion("1.0")), nil
	}
	indexed(h, o6Now().Add(time.Minute))
	h.step()
	if got := h.state(); len(got.Intents) != 1 || len(got.Decisions) != 0 {
		t.Fatalf("intents %+v, decisions %+v, want b launched", got.Intents, got.Decisions)
	}
}

// A miss while the upstream was in review says nothing of what merged it.
func TestUpstreamPublicationMissingStartsOverAtTheMerge(t *testing.T) {
	now := o6Now()
	h := upHarness(t, orchestrator.PhaseReview, upRecord(), byPublication)
	indexed(h, now.Add(-time.Minute))
	h.step()
	setPhase(t, h, "a", orchestrator.PhaseDone)
	indexed(h, now.Add(time.Minute))
	h.step()
	if got := h.state(); itemPhase(t, got, "b") != orchestrator.PhaseQueued || len(got.Decisions) != 0 {
		t.Fatalf("the merge's first look blocked b: %+v", got.Decisions)
	}
}

// setPhase is a person's write between two cycles.
func setPhase(t *testing.T, h *harness, id string, phase orchestrator.Phase) {
	t.Helper()
	s, etag, err := h.node.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for i := range s.WorkItems {
		if s.WorkItems[i].ID == id {
			s.WorkItems[i].Phase = phase
		}
	}
	if err := h.node.Save(t.Context(), s, etag); err != nil {
		t.Fatal(err)
	}
}

// A person who queues the item again has the index read past that moment.
func TestUpstreamPublicationMissingStartsOverAtARequeue(t *testing.T) {
	for name, blockedCycles := range map[string]int{"at once": 0, "later": 2} {
		t.Run(name, func(t *testing.T) {
			h := upHarness(t, orchestrator.PhaseDone, nil, byPublication)
			h.step()
			h.step()
			if p := itemPhase(t, h.state(), "b"); p != orchestrator.PhaseBlocked {
				t.Fatalf("b is %s, so this proves nothing", p)
			}
			for range blockedCycles {
				h.step()
			}
			setPhase(t, h, "b", orchestrator.PhaseQueued)
			h.step()
			if p := itemPhase(t, h.state(), "b"); p != orchestrator.PhaseQueued {
				t.Fatalf("b is %s on the first look after its requeue", p)
			}
		})
	}
}

// Upstreams that cannot be looked up are one question once two folds went by,
// and it closes when they read again.
func TestUpstreamUnreadableIsAsked(t *testing.T) {
	now := o6Now()
	down := errors.New("the run index is down")
	for name, fail := range map[string]func(h *harness, at time.Time){
		"the records": func(h *harness, _ time.Time) {
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return nil, down }
		},
		"the index's own state": func(h *harness, _ time.Time) {
			h.tick.IndexedThrough = func(context.Context) (time.Time, error) { return time.Time{}, down }
		},
		"an index that stopped folding": func(h *harness, at time.Time) { indexed(h, at) },
	} {
		t.Run(name, func(t *testing.T) {
			a := workItemOf("a")
			a.Phase, a.RunID = orchestrator.PhaseDone, upRun
			b, c := workItemOf("b"), workItemOf("c")
			byPublication(&b)
			byPublication(&c)
			h := newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{a, o6ApprovedBy(b, now), o6ApprovedBy(c, now)}, nil), now), now)
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return nil, nil }
			fail(h.harness, now.Add(-time.Hour))
			step := func(d time.Duration) {
				t.Helper()
				if err := h.cycle(d); err != nil {
					t.Fatal(err)
				}
			}
			step(0)
			step(time.Minute)
			if w := h.waiting("b"); w.State != orchestrator.WaitUpstream || w.Reason == "" || len(h.questions()) != 0 {
				t.Fatalf("health shows %+v, questions %+v", w, h.questions())
			}
			step(40 * time.Minute)
			step(time.Minute)
			q := h.questions()
			if len(q) != 1 || !strings.Contains(q[0].Question, "run index") {
				t.Fatalf("questions %+v, want one that names the run index", q)
			}
			// It folds again, a moment ago, so what is left is the usual lag.
			h.tick.Upstream = func(context.Context, string, []string) (*runstore.Record, error) { return nil, nil }
			indexed(h.harness, h.clock.at)
			step(time.Second)
			if q := h.questions(); len(q) != 0 {
				t.Fatalf("still asked: %+v", q)
			}
		})
	}
}
