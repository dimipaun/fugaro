package runner_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestFinalRecordWriteIsRetriedWithAFreshToken: the run's final result.json is
// the only object that still carries work that is done, so a write that failed
// -- the storage token refused at the moment the run outlived the identity it
// bootstrapped with -- is tried once more with the cached token dropped (the
// retry asks the service for a fresh one), and the run ends with its record
// written rather than infra_error with the work lost.
//
// The failure is planted on the write whose record carries FinishedAt, which
// only the final write does: every save before it is a stage's, and only the
// final one runs after the run has ended. A permanent failure -- a refusal,
// a bucket that is gone -- fails the same way on the retry, which is where
// the retry stops.
func TestFinalRecordWriteIsRetriedWithAFreshToken(t *testing.T) {
	g := newBK(t, "", "off", "")
	h := g.harness
	h.deps.Execution = exec1
	var mu sync.Mutex
	var finals, failures int
	runner.SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
		if rec.FinishedAt != nil {
			mu.Lock()
			finals++
			first := failures == 0
			if first {
				failures++
			}
			mu.Unlock()
			if first {
				return errors.New("the credentials service refused this run's storage token (403)")
			}
		}
		return s.WriteRecord(ctx, rec)
	})
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec == nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a run whose first final write failed must finish on the retry: rec = %+v, err = %v", rec, err)
	}
	if finals != 2 {
		t.Fatalf("the final record write was attempted %d times, want the retry", finals)
	}
	if _, err := h.store.ReadRecord(context.Background()); err != nil {
		t.Fatalf("the run's record is not in the bucket: %v", err)
	}
}

// TestFinalRecordWriteIsNotRetriedForever: a failure that is not the token's
// is reported the same way the second time and the run still ends
// infra_error, so the one retry cannot hide a write that will never land.
func TestFinalRecordWriteIsNotRetriedForever(t *testing.T) {
	g := newBK(t, "", "off", "")
	h := g.harness
	h.deps.Execution = exec1
	var mu sync.Mutex
	var finals int
	runner.SetWriteRecord(t, func(s *runstore.Store, ctx context.Context, rec *runstore.Record) error {
		if rec.FinishedAt != nil {
			mu.Lock()
			finals++
			mu.Unlock()
			return errors.New("the bucket is gone")
		}
		return s.WriteRecord(ctx, rec)
	})
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err == nil {
		t.Fatalf("a write that never lands must be reported: rec = %+v", rec)
	}
	if finals != 2 {
		t.Fatalf("the final record write was attempted %d times, want the one retry and no more", finals)
	}
}
