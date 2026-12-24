package cli

//fugaro:labels orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

type storedBreakers struct{ set orchestrator.BreakerSet }

func (s storedBreakers) LoadBreakers(context.Context) (orchestrator.BreakerSet, error) {
	return s.set, nil
}

func (storedBreakers) SaveBreakers(context.Context, orchestrator.BreakerSet) error { return nil }

// The daemon's tick notifies through the desktop sink, and its loop hands that
// sink the breakers.
func TestDaemonNotifiesTheDesktop(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	if state, err := d.lease.Acquire(f.ctx); err != nil || !state.Held {
		t.Fatalf("taking the lease: %+v, %v", state, err)
	}
	// Before newTick, which hands the set to the tick.
	d.breakers = &orchestrator.Breakers{Store: storedBreakers{orchestrator.BreakerSet{"github": {
		State: string(orchestrator.DepOpen), CoolOffSeconds: 60,
		OpenedAt: time.Now(), RetryAt: time.Now().Add(time.Hour),
	}}}}
	tick, err := d.newTick(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	d.tick = tick
	if d.desktop == nil || tick.Notifier != orchestrator.Notifier(d.desktop) {
		t.Fatalf("the tick notifies %T, want the desktop sink", tick.Notifier)
	}
	var shown []string
	d.desktop.GOOS = "darwin"
	d.desktop.Run = func(_ context.Context, _ string, args ...string) error {
		shown = append(shown, strings.Join(args, " "))
		return nil
	}
	d.once = true
	if err := d.loop(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(shown) != 1 || !strings.Contains(shown[0], "the github breaker is still open") {
		t.Fatalf("shown = %q", shown)
	}
}
