package runner_test

//fugaro:labels core

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestSilentHostHoldsTheRunForItsReserve: a host that stops answering before
// finalize, or as its push starts, holds the run for about its finalize reserve,
// and a stopped container for seconds. The work is saved, and the record claims
// no push it cannot know of.
func TestSilentHostHoldsTheRunForItsReserve(t *testing.T) {
	for name, tc := range map[string]struct {
		atPush, stopped, cancelNow bool
		reserve                    time.Duration
		status                     runstore.Status
	}{
		"before finalize":            {reserve: 5 * time.Second, status: runstore.StatusInfraError},
		"as the push starts":         {atPush: true, reserve: 5 * time.Second, status: runstore.StatusInfraError},
		"stopped as the push starts": {atPush: true, stopped: true, reserve: time.Minute, status: runstore.StatusInfraError},
		// A reserve no stopped container has: only the stop itself ends these in time.
		"stopped":      {stopped: true, reserve: time.Minute, status: runstore.StatusInfraError},
		"cancel --now": {stopped: true, cancelNow: true, reserve: time.Minute, status: runstore.StatusCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0") // accepts, and never answers
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l.Close() })
			cfg := strings.Replace(prCfg(t, 1, ", early_draft: false, checkpoints: false"), "finalize_reserve: 30s", "finalize_reserve: "+tc.reserve.String(), 1)
			h := newHarness(t, cfg, nil)
			var silent, ended time.Time
			fallSilent := func() {
				testutil.Git(t, h.deps.WorkDir, "remote", "set-url", "origin", "http://"+l.Addr().String()+"/x.git")
				silent = time.Now()
			}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			runner.SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
				if tc.atPush && rec.PushingHead != "" && silent.IsZero() {
					fallSilent()
					if tc.stopped {
						stop()
					}
				}
				if rec.Status != runstore.StatusRunning && ended.IsZero() {
					ended = time.Now()
				}
				return s.WriteRecord(ctx, rec)
			})
			h.agent.steps = []step{implementVerified, func(t *testing.T, sctx context.Context, req agent.Request) (agent.Result, error) {
				res, err := review("ship", 0)(t, sctx, req)
				if !tc.atPush {
					fallSilent()
				}
				if tc.cancelNow {
					if err := h.store.RequestCancelNow(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				if tc.stopped && !tc.atPush {
					stop()
					return blockUntilDone(t, sctx, req)
				}
				return res, err
			}}
			rec, err := runner.Run(ctx, h.deps)
			if rec == nil {
				t.Fatalf("no record: %v", err)
			}
			if silent.IsZero() || remoteHasBranch(t, h) || rec.PushedHead != "" || rec.Outcome != runstore.OutcomeNone {
				t.Fatalf("err = %v, record = %+v", err, rec)
			}
			if tc.stopped && ended.Sub(silent) > 10*time.Second {
				t.Errorf("the ending was recorded %s after the stop, and the container has 10 seconds", ended.Sub(silent))
			}
			// Only a container stopped before the push does not try it.
			if tried := tc.atPush || !tc.stopped; tried != (rec.PushingHead != "") || tried != slices.Contains(rec.CutHeads, rec.HeadSHA) {
				t.Errorf("pushing_head = %q, cut_heads = %q", rec.PushingHead, rec.CutHeads)
			}
			if rec.Status != tc.status || !strings.Contains(rec.Reason, "work.bundle") {
				t.Errorf("status %s, reason %q, want %s and where the work is", rec.Status, rec.Reason, tc.status)
			}
			readWork(t, h)
			held := tc.reserve
			if tc.stopped {
				held = 0
			}
			// The settle's own reads and the kill of a git that hangs come on top.
			if took := time.Since(silent); took > held+20*time.Second {
				t.Errorf("the run ended %s after the host fell silent", took)
			}
		})
	}
}
