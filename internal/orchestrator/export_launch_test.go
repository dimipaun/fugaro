package orchestrator

import (
	"context"
	"time"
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

// LadderLaunchable is what rungs 0 and 2 are held to before a launch.
func LadderLaunchable(s State, w WorkItem) bool { return ladderLaunchable(s, nil, w) }

// LaunchMove is one cycle's launchMove of item id, over the nodes as they stand.
func LaunchMove(ctx context.Context, t *Tick, now time.Time, id string, m Move, facts func(context.Context, WorkItem) (MoveFacts, error)) (bool, string, Report, error) {
	c := &cycle{tick: t, now: stamp(now)}
	if err := c.load(ctx); err != nil {
		return false, "", c.rep, err
	}
	c.counts = CountsOfAll(t.Caps.own(c.states()), c.now)
	w, _ := c.state.Item(id)
	started, why, err := c.launchMove(ctx, w, m, facts)
	return started, why, c.rep, err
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
