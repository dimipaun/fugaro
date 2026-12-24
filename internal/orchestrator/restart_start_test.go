package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// A start's cycle makes four writes: the claim, the intent, the launch and the
// claim's re-stamp. A daemon killed on either side of each, and restarted,
// makes exactly one run.

const startRun = "20261107-120000-%04d"

// startWorld is what outlives a daemon: the database, the platform's runs by id
// and the clock. It is also the daemon's way to all of them, so that it can die
// at a write.
type startWorld struct {
	t     *testing.T
	db    *rtdb.Client
	clock *mergeClock
	runs  []string
	// silent is a platform that has not yet written the run's record.
	silent bool
	asked  []string
	minted int
	// writes names the daemon's writes so far; killAt is the one it dies at,
	// from 1, on the far side of it when after is set.
	writes []string
	killAt int
	after  bool
}

type killed struct{}

func (w *startWorld) write(name string, do func() error) error {
	w.writes = append(w.writes, name)
	die := len(w.writes) == w.killAt
	if die && !w.after {
		panic(killed{})
	}
	err := do()
	if die {
		if err != nil {
			w.t.Fatalf("the %s write the daemon was to die after failed: %v", name, err)
		}
		panic(killed{})
	}
	return err
}

func (w *startWorld) GetETag(ctx context.Context, path string, out any) (string, bool, error) {
	return w.db.GetETag(ctx, path, out)
}

func (w *startWorld) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	return w.write(path, func() error { return w.db.PutIfMatch(ctx, path, etag, v) })
}

// Launch is idempotent by run id, as the platform's launch claim is.
func (w *startWorld) Launch(_ context.Context, _ orchestrator.Spec, runID string) (string, error) {
	w.asked = append(w.asked, runID)
	return runID, w.write("launch", func() error {
		if !slices.Contains(w.runs, runID) {
			w.runs = append(w.runs, runID)
		}
		return nil
	})
}

func (w *startWorld) Runs(_ context.Context, ids []string) ([]orchestrator.RunReport, error) {
	var out []orchestrator.RunReport
	for _, id := range ids {
		if !w.silent && slices.Contains(w.runs, id) {
			out = append(out, orchestrator.RunReport{RunID: id, Started: true})
		}
	}
	return out, nil
}

func (w *startWorld) mint(time.Time) (string, error) {
	w.minted++
	return fmt.Sprintf(startRun, w.minted), nil
}

// startOrch is one orchestrator of the project: its id, and the plan node that
// carries the one plan task both orchestrators hold.
type startOrch struct {
	id   string
	plan *orchestrator.Node
}

func seedStart(t *testing.T, w *startWorld, agentID string) startOrch {
	t.Helper()
	now := w.clock.at
	cg4SeedNode(t, w.db, agentID, orchestrator.ShardState, o6Node(t, now))
	plan := cg4SeedNode(t, w.db, agentID, orchestrator.PlanShard(cg4Plan(t)), o6Node(t, now, cg4PlanItem("wi-1", now.Add(-time.Minute))))
	return startOrch{id: agentID, plan: plan}
}

func cg4Plan(t *testing.T) string {
	t.Helper()
	plan, _, ok := strings.Cut(cg4PlanTask, "/")
	if !ok {
		t.Fatalf("the plan task %q names no plan", cg4PlanTask)
	}
	return plan
}

// start is one daemon from its boot: nothing but what the database holds. It
// runs one cycle for each delay and reports whether it was killed.
func (w *startWorld) start(o startOrch, delays ...time.Duration) (dead bool) {
	w.t.Helper()
	node := func(shard orchestrator.Shard) *orchestrator.Node {
		n, err := orchestrator.NewNode(orchestrator.NodeOptions{DB: w, AgentID: o.id, Role: orchestrator.RoleOrchestrator, Shard: shard})
		if err != nil {
			w.t.Fatal(err)
		}
		return n
	}
	health := orchestrator.NewDaemonHealth(w.db, o.id, &stubLease{held: true}, w.clock.now)
	tick := &orchestrator.Tick{
		Store:      node(orchestrator.ShardState),
		Nodes:      []orchestrator.Store{node(orchestrator.PlanShard(cg4Plan(w.t)))},
		Runs:       w,
		Launcher:   w,
		Mint:       w.mint,
		Caps:       o6Caps(),
		Claims:     cg4Claim(w.t, w, o.id, w.clock.now),
		Now:        w.clock.now,
		SweepStore: health,
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(killed); !ok {
				panic(r)
			}
			dead = true
		}
	}()
	for _, d := range delays {
		w.clock.at = w.clock.at.Add(d)
		_, err := tick.Step(context.Background())
		if err != nil {
			w.t.Fatalf("the cycle ended as %v", err)
		}
		if err := health.Cycle(context.Background(), err, tick.States(), nil, tick.Sweep()); err != nil {
			w.t.Fatal(err)
		}
	}
	return false
}

func newStartWorld(t *testing.T) *startWorld {
	t.Helper()
	return &startWorld{t: t, db: rtdbClient(t, gcpfake.NewRTDB(t)), clock: &mergeClock{at: o6Now()}}
}

// startCycles reach at once, past the claim window and past every deadline.
var startCycles = []time.Duration{0, orchestrator.ClaimTTL + time.Minute, 2 * time.Hour}

// killPoints calls f for a death before and after each write of a start.
func killPoints(t *testing.T, f func(t *testing.T, killAt int, after bool)) {
	clean := newStartWorld(t)
	clean.start(seedStart(t, clean, cg4First), 0)
	// A write a start gains is a kill point gained: name it here.
	if len(clean.writes) != 4 {
		t.Fatalf("a start writes %q, not the claim, the intent, the launch and the re-stamp", clean.writes)
	}
	for i, name := range []string{"claim", "intent", "launch", "re-stamp"} {
		for _, after := range []bool{false, true} {
			side := "before "
			if after {
				side = "after "
			}
			t.Run(side+name, func(t *testing.T) { f(t, i+1, after) })
		}
	}
}

func (w *startWorld) wantOneStart(o startOrch) {
	w.t.Helper()
	s, _, err := o.plan.Load(context.Background())
	if err != nil {
		w.t.Fatal(err)
	}
	if len(w.runs) != 1 {
		w.t.Fatalf("the platform holds the runs %q, not one", w.runs)
	}
	i := item(w.t, s, "wi-1")
	if i.Phase != orchestrator.PhaseRunning || i.RunID != w.runs[0] {
		w.t.Errorf("the item is %s under %q, and the run is %s", i.Phase, i.RunID, w.runs[0])
	}
	if len(s.Intents) != 1 || s.Intents[0].RunID != w.runs[0] || s.Intents[0].Outcome != "" {
		w.t.Errorf("the intents are %+v, not the one open attempt of %s", s.Intents, w.runs[0])
	}
}

func TestRestartDuringStart(t *testing.T) {
	killPoints(t, func(t *testing.T, killAt int, after bool) {
		// A silent platform makes the restart launch again, which is only one
		// run under the same id.
		for _, silent := range []bool{false, true} {
			w := newStartWorld(t)
			o := seedStart(t, w, cg4First)
			w.killAt, w.after, w.silent = killAt, after, silent
			if !w.start(o, 0) {
				t.Fatal("the daemon was not killed")
			}
			w.killAt = 0
			if w.start(o, startCycles...) {
				t.Fatal("the restarted daemon died")
			}
			w.wantOneStart(o)
		}
	})
}

func TestTwoOrchestratorsOneStart(t *testing.T) {
	killPoints(t, func(t *testing.T, killAt int, after bool) {
		w := newStartWorld(t)
		first, second := seedStart(t, w, cg4First), seedStart(t, w, cg4Rival)
		w.killAt, w.after = killAt, after
		if !w.start(first, 0) {
			t.Fatal("the daemon was not killed")
		}
		claimed := killAt > 1 || after
		asked := len(w.asked)
		w.killAt = 0
		w.start(second, startCycles...)
		w.start(first, startCycles...)

		// Whoever took the claim starts the one run; the other starts nothing.
		winner, loser := first, second
		if !claimed {
			winner, loser = second, first
		}
		w.wantOneStart(winner)
		if claimed && len(w.asked) > asked && w.asked[asked] != w.runs[0] {
			t.Errorf("after the kill the platform was asked for %q", w.asked[asked:])
		}
		s, _, err := loser.plan.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if i := item(t, s, "wi-1"); i.Phase != orchestrator.PhaseQueued || len(s.Intents) != 0 {
			t.Errorf("the other orchestrator's item is %s with the intents %+v", i.Phase, s.Intents)
		}
	})
}
