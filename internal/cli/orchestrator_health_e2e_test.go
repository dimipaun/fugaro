package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/watch"
)

// TestHealthEndToEnd: a daemon meets a GitHub 502, is reset and recovers, and
// stops. One streaming `watch --json` reads all three, and each cycle's node is
// what it reads them from.
func TestHealthEndToEnd(t *testing.T) {
	f := newDaemonFixture(t)
	old := watch.OrchestratorPoll
	watch.OrchestratorPoll = 50 * time.Millisecond
	t.Cleanup(func() { watch.OrchestratorPoll = old })
	d, out := f.daemon(t, "")
	d.breakers = &orchestrator.Breakers{Store: orchestrator.NewDaemonHealth(d.db, d.id, d.lease, d.db.ServerNow), Now: func() time.Time {
		now, _ := d.db.ServerNow()
		return now
	}}

	cmd := NewRootCmd()
	stream := &lockedBuf{}
	cmd.SetOut(stream)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"watch", "--json"})
	wctx, stopWatch := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(wctx) }()
	defer func() {
		stopWatch()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	// seen waits for the stream's newest orchestrator line to satisfy ok.
	seen := func(what string, ok func(watch.JSONOrchestrator) bool) {
		t.Helper()
		var last *watch.JSONOrchestrator
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			lines := strings.Split(strings.TrimSpace(stream.String()), "\n")
			var doc watch.JSONDoc
			if json.Unmarshal([]byte(lines[len(lines)-1]), &doc) != nil || doc.Orchestrator == nil {
				continue
			}
			if last = doc.Orchestrator; ok(*last) {
				return
			}
		}
		t.Errorf("watch never read %s; last %+v; the daemon said:\n%s", what, last, out.String())
	}

	cycles := 0
	d.wake = func(context.Context) error {
		switch cycles++; cycles {
		case 1:
			seen("healthy", func(l watch.JSONOrchestrator) bool { return l.State == watch.OrchHealthy })
			// The 502 arrives between cycles, as any call's would.
			_ = d.breakers.Call(func() error {
				return orchestrator.TagDep(orchestrator.DepGitHub, fmt.Errorf("Authorization: Bearer abcdefghijklmnop0123456789: %w", &googleapi.Error{Code: 502}))
			}, orchestrator.DepGitHub)
		case 2:
			seen("degraded", func(l watch.JSONOrchestrator) bool {
				return l.State == watch.OrchDegraded && len(l.Breakers) == 1 && l.Breakers[0].Kind != "" &&
					l.Breakers[0].OpenedAt != "" && strings.Contains(l.Breakers[0].LastError, "[REDACTED]")
			})
			if _, _, err := execute(t, "orchestrator", "breaker", "reset", "github"); err != nil {
				t.Error(err)
			}
		case 3:
			// The next call is the probe at once, with the cool-off unexpired.
			if err := d.breakers.Call(func() error { return nil }, orchestrator.DepGitHub); err != nil {
				t.Errorf("the reset did not take effect: %v", err)
			}
		case 4:
			seen("recovery", func(l watch.JSONOrchestrator) bool { return l.State == watch.OrchHealthy && len(l.Breakers) == 0 })
			f.cancel()
			return context.Canceled
		}
		return nil
	}
	if err := d.start(f.ctx); err != nil {
		t.Fatal(err)
	}
	// The daemon is gone and its lease with it.
	seen("down", func(l watch.JSONOrchestrator) bool { return l.State == watch.OrchDown })
}

// TestHealthEndToEndNeedsThePerson: what the cycle wrote lists the question
// that waits on a person, and a daemon without the lease writes nothing.
func TestHealthEndToEndNeedsThePerson(t *testing.T) {
	f := newDaemonFixture(t)
	ctx := context.Background()
	d, _ := f.daemon(t, "")
	h := orchestrator.NewDaemonHealth(d.db, d.id, d.lease, d.db.ServerNow)
	states := []orchestrator.State{{
		WorkItems: []orchestrator.WorkItem{{ID: "7", RunID: "20261002-090000-abcd", Phase: orchestrator.PhaseReview}},
		Decisions: []orchestrator.Decision{{ID: "20261002-090000-abcd-triage", WaitingOn: orchestrator.OnPerson,
			Question: "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789 " + strings.Repeat("why ", 80)}},
	}}
	if err := h.Cycle(ctx, nil, states, nil, nil); !errors.Is(err, orchestrator.ErrLeaseLost) {
		t.Fatalf("a write without the lease: %v", err)
	}
	if _, found, err := orchestrator.ReadHealth(ctx, d.db, d.id); err != nil || found {
		t.Fatalf("found %v, %v", found, err)
	}
	if _, err := d.lease.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.Cycle(ctx, nil, states, nil, nil); err != nil {
		t.Fatal(err)
	}
	// A failed cycle keeps the last finished one and what it listed.
	if err := h.Cycle(ctx, errors.New("boom"), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	got, _, err := orchestrator.ReadHealth(ctx, d.db, d.id)
	if err != nil || got.LastCycle.IsZero() || got.LastError != "boom" || got.Counts.Active != 1 || got.Counts.NeedsPerson != 1 || len(got.NeedsPerson) != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
	if n := got.NeedsPerson[0]; n.ID != "7" || strings.Contains(n.Reason, "ghp_") || len([]rune(n.Reason)) > 140 {
		t.Fatalf("%+v", n)
	}
}

// TestHealthEndToEndLeaseFromALaterRelease: watch shows the age of a beat whose
// node carries a field this release does not know.
func TestHealthEndToEndLeaseFromALaterRelease(t *testing.T) {
	f := newBudgetFixture(t, "")
	f.db.Set("orchestrator/"+orchestratorTestID+"/lease", map[string]any{"holder": "20261002-090000-aaaa", "at": "2026-01-01T00:00:00Z", "later": true})
	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil || !strings.Contains(out, `"orchestrator":{"state":"down"`) {
		t.Fatalf("%v: %s", err, out)
	}
}

// takenOver is a lease guard whose check passes while another daemon writes the
// health node, as one that took the lease a moment later would.
type takenOver struct{ write func() }

func (g takenOver) Held(context.Context) (bool, error) { g.write(); return true, nil }

// TestHealthEndToEndTakeover: the write of a daemon that lost the id between
// its lease check and its put does not land.
func TestHealthEndToEndTakeover(t *testing.T) {
	f := newDaemonFixture(t)
	ctx := context.Background()
	d, _ := f.daemon(t, "")
	h := orchestrator.NewDaemonHealth(d.db, d.id, takenOver{func() {
		f.db.Set("orchestrator/"+orchestratorTestID+"/health", map[string]any{"last_error": "the new holder's"})
	}}, d.db.ServerNow)
	if err := h.Cycle(ctx, errors.New("stale"), nil, nil, nil); !errors.Is(err, rtdb.ErrPrecondition) {
		t.Fatalf("the stale write: %v", err)
	}
	got, _, err := orchestrator.ReadHealth(ctx, d.db, d.id)
	if err != nil || got.LastError != "the new holder's" {
		t.Fatalf("%+v, %v", got, err)
	}
}
