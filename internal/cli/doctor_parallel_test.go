package cli

//fugaro:labels doctor

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func sleepStage(id string, d time.Duration) doctorStage {
	return doctorStage{id: id, group: "Installation", run: func(context.Context) doctorStageOut {
		time.Sleep(d)
		return doctorStageOut{checks: []doctorCheck{{ID: id, OK: true}}}
	}}
}

func noShared(context.Context) doctorShared { return doctorShared{} }

func phases(ctx context.Context, shared func(context.Context) doctorShared, stages ...doctorStage) []doctorStageOut {
	outs, _ := runDoctorPhases(ctx, shared, func(doctorShared) []doctorStage { return stages }, nil)
	return outs
}

func TestDoctorRunsChecksInParallel(t *testing.T) {
	start := time.Now()
	phases(context.Background(), noShared, sleepStage("a", 400*time.Millisecond), sleepStage("b", 400*time.Millisecond))
	if d := time.Since(start); d > 700*time.Millisecond {
		t.Fatalf("two 400ms checks took %v, want them side by side", d)
	}
}

func TestDoctorRunsAtMostEightChecksAtOnce(t *testing.T) {
	var cur, peak atomic.Int32
	var stages []doctorStage
	for i := 0; i < 24; i++ {
		stages = append(stages, doctorStage{id: fmt.Sprint(i), group: "Jobs & images", run: func(context.Context) doctorStageOut {
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			cur.Add(-1)
			return doctorStageOut{}
		}})
	}
	phases(context.Background(), noShared, stages...)
	if got := peak.Load(); got != 8 {
		t.Fatalf("peak concurrency = %d, want 8", got)
	}
}

func TestDoctorSharedReadsRunFirst(t *testing.T) {
	var done atomic.Bool
	shared := func(context.Context) doctorShared {
		time.Sleep(150 * time.Millisecond)
		done.Store(true)
		return doctorShared{projOK: true}
	}
	var sawDone, sawShared atomic.Bool
	outs, sh := runDoctorPhases(context.Background(), shared, func(sh doctorShared) []doctorStage {
		return []doctorStage{{id: "s", group: "Installation", run: func(context.Context) doctorStageOut {
			sawDone.Store(done.Load())
			sawShared.Store(sh.projOK)
			return doctorStageOut{}
		}}}
	}, nil)
	if len(outs) != 1 || !sh.projOK || !sawDone.Load() || !sawShared.Load() {
		t.Fatalf("stage ran before the shared reads finished or without their result: %v %v", sawDone.Load(), sawShared.Load())
	}
}

func TestDoctorCheckTimesOut(t *testing.T) {
	old := doctorStageTimeout
	doctorStageTimeout = 100 * time.Millisecond
	t.Cleanup(func() { doctorStageTimeout = old })
	hung := doctorStage{id: "hung", group: "Credentials", run: func(context.Context) doctorStageOut {
		time.Sleep(5 * time.Second)
		return doctorStageOut{}
	}}
	start := time.Now()
	outs := phases(context.Background(), noShared, hung, sleepStage("fast", 0))
	if d := time.Since(start); d > time.Second {
		t.Fatalf("a hung check held doctor for %v", d)
	}
	c := outs[0].checks
	if len(c) != 1 || !c[0].Skipped || c[0].Severity != "info" || c[0].OK || c[0].Problem != "Credentials: a check timed out" || c[0].ID != "timeout-hung" {
		t.Fatalf("hung check = %+v", c)
	}
	if len(outs[1].checks) != 1 || outs[1].checks[0].ID != "fast" {
		t.Fatalf("the fast check was lost: %+v", outs[1])
	}
}

func TestDoctorHonoursTheCallersDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hung := doctorStage{id: "hung", group: "Credentials", run: func(context.Context) doctorStageOut {
		time.Sleep(10 * time.Second)
		return doctorStageOut{}
	}}
	start := time.Now()
	outs := phases(ctx, noShared, hung, sleepStage("fast", 0))
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("doctor ran %v past a 2s caller deadline less its second", d)
	}
	if !outs[0].checks[0].Skipped || outs[1].checks[0].ID != "fast" {
		t.Fatalf("outs = %+v", outs)
	}
}

func TestDoctorSharedReadsHonourTheDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	hung := func(context.Context) doctorShared {
		time.Sleep(10 * time.Second)
		return doctorShared{projOK: true}
	}
	start := time.Now()
	outs, sh := runDoctorPhases(ctx, hung, func(doctorShared) []doctorStage {
		return []doctorStage{sleepStage("x", 0)}
	}, nil)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("a hung shared read held doctor for %v", d)
	}
	if sh.projOK || len(outs) != 1 {
		t.Fatalf("a read that timed out must come back unread: %+v %d", sh, len(outs))
	}
}

func TestDoctorOrderIsStable(t *testing.T) {
	var stages []doctorStage
	for i := 0; i < 6; i++ {
		stages = append(stages, sleepStage(fmt.Sprint(i), time.Duration(6-i)*30*time.Millisecond))
	}
	outs := phases(context.Background(), noShared, stages...)
	for i, o := range outs {
		if o.checks[0].ID != fmt.Sprint(i) {
			t.Fatalf("output %d is %s: order must be registration order", i, o.checks[0].ID)
		}
	}
}
