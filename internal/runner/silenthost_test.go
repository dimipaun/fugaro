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
// cancel --now included, and the record claims no push it cannot know of.
func TestSilentHostHoldsTheRunForItsReserve(t *testing.T) {
	const reserve = 5 * time.Second
	for name, tc := range map[string]struct{ atPush, cancelNow bool }{
		"before finalize":    {},
		"as the push starts": {atPush: true},
		"cancel --now":       {cancelNow: true},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0") // accepts, and never answers
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l.Close() })
			cfg := strings.Replace(prCfg(t, 1, ", early_draft: false, checkpoints: false"), "finalize_reserve: 30s", "finalize_reserve: "+reserve.String(), 1)
			h := newHarness(t, cfg, nil)
			var silent time.Time
			fallSilent := func() {
				testutil.Git(t, h.deps.WorkDir, "remote", "set-url", "origin", "http://"+l.Addr().String()+"/x.git")
				silent = time.Now()
			}
			if tc.atPush {
				runner.SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
					if rec.PushingHead != "" && silent.IsZero() {
						fallSilent()
					}
					return s.WriteRecord(ctx, rec)
				})
			}
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			h.agent.steps = []step{implementVerified, func(t *testing.T, sctx context.Context, req agent.Request) (agent.Result, error) {
				res, err := review("ship", 0)(t, sctx, req)
				if !tc.atPush {
					fallSilent()
				}
				if tc.cancelNow {
					if err := h.store.RequestCancelNow(context.Background()); err != nil {
						t.Fatal(err)
					}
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
			if tc.atPush != (rec.PushingHead != "") || tc.atPush != slices.Contains(rec.CutHeads, rec.HeadSHA) {
				t.Errorf("pushing_head = %q, cut_heads = %q", rec.PushingHead, rec.CutHeads)
			}
			// The settle's own reads and the kill of a git that hangs come on top.
			if took := time.Since(silent); took > reserve+20*time.Second {
				t.Errorf("the run ended %s after the host fell silent", took)
			}
		})
	}
}
