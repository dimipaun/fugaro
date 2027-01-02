package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

func github502() error {
	return orchestrator.TagDep(orchestrator.DepGitHub, &googleapi.Error{Code: 502})
}

func otherForge(repo string) orchestrator.Dependency {
	if repo == "other/place" {
		return orchestrator.DepBitbucket
	}
	return orchestrator.DepGitHub
}

type memBreakers struct{ data []byte }

func (m *memBreakers) LoadBreakers(context.Context) (set orchestrator.BreakerSet, err error) {
	if m.data != nil {
		err = json.Unmarshal(m.data, &set)
	}
	return set, err
}

func (m *memBreakers) SaveBreakers(_ context.Context, set orchestrator.BreakerSet) (err error) {
	m.data, err = json.Marshal(set)
	return err
}

func TestBreakerHoldsOnlyItsDependency(t *testing.T) {
	// The first item's GitHub 502 neither fails the cycle nor stops the
	// Bitbucket one.
	h := twoItems(t, github502())
	b := &orchestrator.Breakers{Forge: otherForge}
	h.tick.Breakers = b
	rep := h.step()
	if rep.Held != 1 || len(h.launcher.started) != 1 {
		t.Fatalf("held %d and started %v, want one of each", rep.Held, h.launcher.started)
	}
	if _, ok := b.Snapshot()["github"]; !ok || len(b.Snapshot()) != 1 {
		t.Fatalf("open breakers %v, want github's alone", b.Snapshot())
	}
	asked := len(h.launcher.asked)
	if _, ok := b.Admit(orchestrator.DepBitbucket, orchestrator.DepCloudRun); !ok {
		t.Error("the github breaker holds another dependency's call")
	}
	h.step()
	if len(h.launcher.asked) != asked {
		t.Errorf("an open breaker let a launch out: %v", h.launcher.asked)
	}
}

// A daemon on Cloud Batch is held by Batch's breaker and not by Cloud Run's.
func TestBreakerOfTheDaemonsPlatformHoldsItsLaunches(t *testing.T) {
	for dep, started := range map[orchestrator.Dependency]int{orchestrator.DepCloudRun: 1, orchestrator.DepCloudBatch: 0} {
		now := o6Now()
		w := unreadableRepoItem("wi-1", "owner/repo", now.Add(-time.Minute))
		h := newHarness(t, o6Node(t, now, w), now, "20261107-120000-aaaa")
		h.tick.Breakers = &orchestrator.Breakers{Compute: orchestrator.DepCloudBatch}
		_ = h.tick.Breakers.Call(func() error { return orchestrator.TagDep(dep, context.DeadlineExceeded) }, dep)
		if _, open := h.tick.Breakers.Snapshot()[string(dep)]; !open {
			t.Fatalf("the %s breaker did not open", dep)
		}
		h.step()
		if got := len(h.launcher.started); got != started {
			t.Errorf("with the %s breaker open %d runs started, want %d", dep, got, started)
		}
	}
}

func TestBreakerHoldsOnlyItsDependencyQueued(t *testing.T) {
	now := o6Now()
	w := unreadableRepoItem("wi-1", "owner/repo", now.Add(-time.Minute))
	h := newHarness(t, o6Node(t, now, w), now, "20261107-120000-aaaa")
	h.tick.Breakers = &orchestrator.Breakers{}
	// The outage was seen by a read alone.
	_ = h.tick.Breakers.Call(github502, orchestrator.DepGitHub)
	rep := h.step()
	s := h.state()
	if got, _ := s.Item("wi-1"); rep.Held != 1 || got.Phase != orchestrator.PhaseQueued || len(s.Intents) != 0 || rep.Outcome != orchestrator.CycleInFlight {
		t.Errorf("held %d, item %s, %d intents, %s; want the item queued with no attempt", rep.Held, got.Phase, len(s.Intents), rep.Outcome)
	}
}

func TestBreakerHoldsOnlyItsDependencyReads(t *testing.T) {
	now := time.Now()
	b := &orchestrator.Breakers{Now: func() time.Time { return now }}
	r := b.MergeReader(failingMergeReader{})
	if _, err := r.State(context.Background(), "owner/repo", 1); err == nil {
		t.Fatal("no error")
	}
	if _, err := r.State(context.Background(), "owner/repo", 1); !errors.Is(err, orchestrator.ErrHeld) {
		t.Errorf("the second read = %v, want it held", err)
	}
	// Past the retry time one probe goes; a call admitted before it that fails
	// late says nothing about it.
	old, _ := b.Admit(orchestrator.DepCloudRun)
	now = now.Add(time.Hour)
	probe, ok := b.Admit(orchestrator.DepGitHub)
	if !ok {
		t.Fatal("no probe")
	}
	old.Done(github502())
	if got := b.Snapshot()["github"]; got.State != "half-open" {
		t.Errorf("after an old call's failure the breaker is %+v", got)
	}
	probe.Done(nil)
	if len(b.Snapshot()) != 0 {
		t.Errorf("after the probe: %v", b.Snapshot())
	}
}

type failingMergeReader struct{}

func (failingMergeReader) ListOpen(context.Context, string) (map[int]bool, bool, error) {
	return nil, true, github502()
}

func (failingMergeReader) State(context.Context, string, int) (orchestrator.MergeState, error) {
	return "", github502()
}

func TestBreakerSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	store := &memBreakers{}
	first := &orchestrator.Breakers{Store: store}
	first.Restore(ctx)
	_ = first.Call(github502, orchestrator.DepGitHub)
	first.Save(ctx)

	second := &orchestrator.Breakers{Store: store}
	second.Restore(ctx)
	if _, ok := second.Admit(orchestrator.DepGitHub); ok {
		t.Fatalf("a restart closed the breaker: %s", store.data)
	}
	if got, want := second.Snapshot()["github"], first.Snapshot()["github"]; got.CoolOffSeconds != want.CoolOffSeconds || !got.RetryAt.Equal(want.RetryAt) || got.LastError == "" {
		t.Errorf("restored %+v, want %+v", got, want)
	}

	// One entry that does not decode, and one in an unknown state, cost their
	// own dependency and no other.
	store.data = []byte(`{"cloud-run":{"state":"open","retry_at":"soon"},"bitbucket":{"state":"ajar"},"github":{"state":"open","retry_at":"2999-01-01T00:00:00Z","new":1}}`)
	third := &orchestrator.Breakers{Store: store}
	third.Restore(ctx)
	if got := third.Snapshot(); len(got) != 1 || got["github"].State != "open" {
		t.Errorf("restored %v, want github's alone", got)
	}
}

func TestBreakerIsPerProject(t *testing.T) {
	a, b := &orchestrator.Breakers{}, &orchestrator.Breakers{}
	_ = a.Call(github502, orchestrator.DepGitHub)
	h := twoItems(t, nil)
	h.launcher.refuseRepos = nil
	h.tick.Breakers = b
	if rep := h.step(); rep.Held != 0 || len(h.launcher.started) != 2 {
		t.Errorf("another project's breaker held %d launches; started %v", rep.Held, h.launcher.started)
	}
}

func TestWorkFailureNeverTrips(t *testing.T) {
	for name, err := range map[string]error{
		"a tagged 404":    orchestrator.TagDep(orchestrator.DepGitHub, &googleapi.Error{Code: 404}),
		"a refused item":  &orchestrator.ItemRefused{Err: errors.New("no title")},
		"an untagged one": errors.New("the work failed"),
	} {
		h := twoItems(t, err)
		h.tick.Breakers = &orchestrator.Breakers{}
		rep, _ := h.tick.Step(context.Background())
		if got := h.tick.Breakers.Snapshot(); len(got) != 0 || rep.Held != 0 {
			t.Errorf("%s: breakers %v, held %d", name, got, rep.Held)
		}
	}
}

// halfOpenGitHub is breakers whose github breaker is past its retry time.
func halfOpenGitHub(dep orchestrator.Dependency) *orchestrator.Breakers {
	now := time.Now()
	b := &orchestrator.Breakers{Now: func() time.Time { return now }}
	_ = b.Call(func() error { return orchestrator.TagDep(dep, &googleapi.Error{Code: 502}) }, dep)
	now = now.Add(time.Hour)
	return b
}

// One repository's 403 once opened the project's breaker, and the issue sync
// reopened it on every probe, so nothing launched again.
func TestWorkFailureNeverTripsOnPermission(t *testing.T) {
	h := twoItems(t, nil)
	h.launcher.refuseRepos = nil
	b := &orchestrator.Breakers{}
	h.tick.Breakers = b
	_ = b.Call(func() error {
		return orchestrator.TagDep(orchestrator.DepGitHub, &googleapi.Error{Code: 403})
	}, orchestrator.DepGitHub)
	if rep := h.step(); rep.Held != 0 || len(h.launcher.started) != 2 {
		t.Errorf("a 403 held %d launches; started %v, breakers %v", rep.Held, h.launcher.started, b.Snapshot())
	}
}

type oneClaimedElsewhere struct{}

func (oneClaimedElsewhere) Take(_ context.Context, ref orchestrator.ItemRef) (bool, error) {
	return ref.Item != "wi-1", nil
}

func (c oneClaimedElsewhere) TakeApproved(ctx context.Context, ref orchestrator.ItemRef, _ time.Time) (bool, error) {
	return c.Take(ctx, ref)
}

func (oneClaimedElsewhere) Refresh(context.Context, []orchestrator.Held) error { return nil }

// A probe taken by a launch that never reached anything goes to the next one.
func TestBreakerHandsBackAnUnusedProbe(t *testing.T) {
	for name, set := range map[string]func(*harness){
		"a blocked item": func(*harness) {},
		"another's claim": func(h *harness) {
			h.launcher.refuseRepos = nil
			h.tick.Claims = oneClaimedElsewhere{}
		},
	} {
		h := twoItems(t, &orchestrator.ItemRefused{Err: errors.New("no title")})
		set(h)
		h.tick.Breakers = halfOpenGitHub(orchestrator.DepGitHub)
		rep := h.step()
		if rep.Held != 0 || len(h.launcher.started) != 1 || len(h.tick.Breakers.Snapshot()) != 0 {
			t.Errorf("%s: held %d, started %v, breakers %v", name, rep.Held, h.launcher.started, h.tick.Breakers.Snapshot())
		}
	}
}

func TestBreakerHandsBackTheDatabaseProbe(t *testing.T) {
	h := twoItems(t, nil)
	h.tick.Breakers = halfOpenGitHub(orchestrator.DepDatabase)
	h.reader.err = errors.New("the bucket said no")
	if _, err := h.tick.Step(context.Background()); err == nil {
		t.Fatal("no error")
	}
	if _, ok := h.tick.Breakers.Admit(orchestrator.DepDatabase); !ok {
		t.Errorf("the probe was not handed back: %v", h.tick.Breakers.Snapshot())
	}
}

func TestBreakerHoldsTheCycleOnTheDatabase(t *testing.T) {
	h := twoItems(t, nil)
	h.tick.Breakers = &orchestrator.Breakers{}
	_ = h.tick.Breakers.Call(func() error {
		return orchestrator.TagDep(orchestrator.DepDatabase, &googleapi.Error{Code: 503})
	}, orchestrator.DepDatabase)
	if rep := h.step(); rep.Held != 1 || len(h.reader.asked) != 0 || len(h.launcher.asked) != 0 {
		t.Errorf("held %d, read %v, launched %v", rep.Held, h.reader.asked, h.launcher.asked)
	}
}

func TestBreakerDatabaseFailureEndsTheCycle(t *testing.T) {
	down := orchestrator.TagDep(orchestrator.DepDatabase, &googleapi.Error{Code: 503})
	h := twoItems(t, down)
	h.tick.Breakers = &orchestrator.Breakers{}
	if _, err := h.tick.Step(context.Background()); !errors.Is(err, down) {
		t.Fatalf("Step = %v, want the database's error", err)
	}
	if got := h.tick.Breakers.Snapshot()["database"]; got.State != "open" || len(h.launcher.asked) != 1 {
		t.Errorf("breaker %+v, launches asked %d", got, len(h.launcher.asked))
	}
}

func TestBreakerHoldsOnlyItsDependencyResume(t *testing.T) {
	now := o6Now()
	h, _, launcher := pauseHarness(t, now, []orchestrator.PausedRun{
		pauseOf(t, "acme/web", "20261107-090000-abcd", dueNode(now), runstore.StatusPaused, ""),
	}, "20261107-120000-abcd")
	h.reader.reports = []orchestrator.RunReport{{RunID: "20261107-090000-abcd", Started: true}}
	h.tick.Breakers = &orchestrator.Breakers{}
	_ = h.tick.Breakers.Call(func() error {
		return orchestrator.TagDep(orchestrator.DepCloudRun, &googleapi.Error{Code: 503})
	}, orchestrator.DepCloudRun)
	rep := h.step()
	if rep.Held != 1 || len(launcher.asked) != 0 || rep.Outcome != orchestrator.CycleInFlight {
		t.Errorf("held %d, resumed %v, %s", rep.Held, launcher.asked, rep.Outcome)
	}
}

// TestBreakerRestoreAndSave: a stored retry time cannot hold a dependency past
// the longest cool-off, and a saved set is not written again.
func TestBreakerRestoreAndSave(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	store := &memBreakers{}
	_ = store.SaveBreakers(context.Background(), orchestrator.BreakerSet{"github": {State: "open", RetryAt: now.Add(24 * time.Hour), CoolOffSeconds: -5}})
	b := &orchestrator.Breakers{Store: store, Now: func() time.Time { return now }}
	b.Restore(context.Background())
	got := b.Snapshot()["github"]
	if !got.RetryAt.Equal(now.Add(15*time.Minute)) || got.CoolOffSeconds != 0 {
		t.Fatalf("%+v", got)
	}
	b.Reset(orchestrator.HealthReset{Requested: map[string]time.Time{"github": now}})
	b.Save(context.Background())
	store.data = nil
	b.Save(context.Background())
	if store.data != nil {
		t.Errorf("a saved set was written again: %s", store.data)
	}
}

// TestBreakerOfThePlatformLeftIsDropped: a daemon that changed platform drops
// the old one's open breaker, from the store as well.
func TestBreakerOfThePlatformLeftIsDropped(t *testing.T) {
	ctx := context.Background()
	for now, left := range map[orchestrator.Dependency]orchestrator.Dependency{"": orchestrator.DepCloudBatch, orchestrator.DepCloudBatch: orchestrator.DepCloudRun} {
		own := now
		if own == "" {
			own = orchestrator.DepCloudRun
		}
		store := &memBreakers{}
		_ = store.SaveBreakers(ctx, orchestrator.BreakerSet{string(left): {State: "open"}, string(own): {State: "open"}})
		b := &orchestrator.Breakers{Store: store, Compute: now}
		b.Restore(ctx)
		b.Save(ctx)
		if set, err := store.LoadBreakers(ctx); err != nil || len(set) != 1 || set[string(own)].State != "open" {
			t.Errorf("on %s: stored %v (%v), want its own breaker alone", own, set, err)
		}
	}
}

// TestBreakerResetNotReplayed: a request applied before a restart is not
// applied again, one older than the incident never is, and a stored dependency
// this release does not know is dropped.
func TestBreakerResetNotReplayed(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	store := &memBreakers{}
	first := &orchestrator.Breakers{Store: store, Now: clock}
	first.Restore(ctx)
	fail := func() error { return github502() }
	_ = first.Call(fail, orchestrator.DepGitHub)
	held := func(b *orchestrator.Breakers) bool {
		tk, ok := b.Admit(orchestrator.DepGitHub)
		tk.Release()
		return !ok
	}
	first.Reset(orchestrator.HealthReset{Requested: map[string]time.Time{"github": now.Add(-time.Minute)}})
	if !held(first) {
		t.Fatal("a request older than opened_at was applied")
	}
	req := orchestrator.HealthReset{Requested: map[string]time.Time{"github": now}}
	first.Reset(req)
	_ = first.Call(fail, orchestrator.DepGitHub) // the probe fails
	first.Save(ctx)
	second := &orchestrator.Breakers{Store: store, Now: clock}
	second.Restore(ctx)
	second.Reset(req)
	if !held(second) {
		t.Fatal("the restart replayed the request")
	}
	_ = store.SaveBreakers(ctx, orchestrator.BreakerSet{"later": {State: "open"}})
	third := &orchestrator.Breakers{Store: store, Now: clock}
	third.Restore(ctx)
	if got := third.Snapshot(); len(got) != 0 {
		t.Errorf("an unknown dependency was restored: %v", got)
	}
}
