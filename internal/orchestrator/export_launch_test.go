package orchestrator

import (
	"context"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// The windows the spawn caps count over. They are exposed so the launcher's
// tests place an intent inside the window a case is about rather than at an
// offset beside it: a window that moved would move the tests with it, and a
// test that means to sit just inside the hour has to know how long it is.
const (
	WindowMinute = windowMinute
	WindowHour   = windowHour
	WindowDay    = windowDay
)

// LaunchMove is one cycle's launchMove of item id, over the nodes as they stand.
// With no facts it reads the judge step's own.
func LaunchMove(ctx context.Context, t *Tick, now time.Time, id string, m Move, facts func(context.Context, WorkItem) (MoveFacts, error)) (bool, string, Report, error) {
	c := &cycle{tick: t, now: stamp(now)}
	if err := c.load(ctx); err != nil {
		return false, "", c.rep, err
	}
	c.counts, c.reports = CountsOfAll(t.Caps.own(c.states()), c.now), map[string]RunReport{}
	reports, err := t.Runs.Runs(ctx, c.openRunIDs())
	if err != nil {
		return false, "", c.rep, err
	}
	for _, r := range reports {
		c.reports[r.RunID] = r
	}
	c.readLadders(ctx)
	w, _ := c.state.Item(id)
	if facts == nil {
		facts = c.moveFacts
	}
	started, why, err := c.launchMove(ctx, w, m, facts)
	return started, why, c.rep, err
}

// Judge is one cycle's judge step for item id of the n-th node, 0 for the state
// node, and the sweep after it, over the nodes as they stand.
func Judge(ctx context.Context, t *Tick, now time.Time, n int, id string) (Judged, MoveFacts, error) {
	c := &cycle{tick: t, now: stamp(now)}
	if err := c.load(ctx); err != nil {
		return Judged{}, MoveFacts{}, err
	}
	c.counts = CountsOfAll(t.Caps.own(c.states()), c.now)
	c.bind(n)
	w, _ := c.state.Item(id)
	got, err := c.nextMove(ctx, w)
	facts, _ := c.moveFacts(ctx, w)
	c.settle()
	if err == nil && t.SweepStore != nil {
		t.loadSweep(ctx)
		c.reports, c.carried = map[string]RunReport{}, map[int]bool{0: true, n: true}
		c.bind(0)
		err = c.sweep(ctx)
	}
	return got, facts, err
}

// SplitMove is one cycle's splitMove of item id, over the nodes as they stand.
func SplitMove(ctx context.Context, t *Tick, now time.Time, id string, m Move, pieces []runstore.MovePiece, facts func(context.Context, WorkItem) (MoveFacts, error)) (bool, string, error) {
	c := &cycle{tick: t, now: stamp(now)}
	if err := c.load(ctx); err != nil {
		return false, "", err
	}
	w, _ := c.state.Item(id)
	return c.splitMove(ctx, w, m, pieces, facts)
}

// LandMove is one cycle's landMove of item id, over the nodes as they stand.
func LandMove(ctx context.Context, t *Tick, now time.Time, id string, m Move) (bool, string, error) {
	c := &cycle{tick: t, now: stamp(now)}
	if err := c.load(ctx); err != nil {
		return false, "", err
	}
	w, _ := c.state.Item(id)
	return c.landMove(ctx, w, m)
}
