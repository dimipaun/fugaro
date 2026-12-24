package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/orchestrator"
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
