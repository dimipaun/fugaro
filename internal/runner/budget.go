package runner

import (
	"context"
	"errors"
	"fmt"
	"github.com/dimipaun/fugaro/internal/failure"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
)

// ErrCancelled is the context cause when a cancel marker was seen.
var ErrCancelled = errors.New("run cancelled")

// Budget tracks the run's time: every stage must end before Total-Reserve so
// finalize always has Reserve left (design §4.5).
type Budget struct {
	Start   time.Time
	Total   time.Duration
	Reserve time.Duration
	Stage   time.Duration
	// StopFraction is the share of Total after which the loop starts no new
	// review or fix round: the owner's stop rule of 2026-11-08 makes a run
	// finalize at the stop, and the stop is the earlier of the mode's review
	// rounds being spent and this threshold. Zero means the default
	// (config.DefaultReviewStopFraction), and so does a fraction that is
	// negative or not a number: a caller that says nothing gets the rule.
	// A Total of zero or less has no threshold at all.
	StopFraction float64
	Now          func() time.Time
}

func (b Budget) finalizeAt() time.Time { return b.Start.Add(b.Total - b.Reserve) }

// stopAt is the moment the loop must stop starting rounds, and whether one can
// be computed at all.
func (b Budget) stopAt() (time.Time, bool) {
	f := b.StopFraction
	if f <= 0 || f != f {
		f = config.DefaultReviewStopFraction
	}
	if b.Total <= 0 {
		return b.Start, false
	}
	return b.Start.Add(time.Duration(float64(b.Total) * f)), true
}

// PastStop reports whether the loop must go to finalize rather than start
// another review or fix round: the fraction of Total has elapsed. It is asked
// between rounds only, so a round already running is never cut by it — the
// finalize reserve is what bounds a stage.
func (b Budget) PastStop() bool {
	at, ok := b.stopAt()
	if !ok {
		return false
	}
	return !b.Now().Before(at)
}

// Exhausted reports whether only the finalize reserve is left.
func (b Budget) Exhausted() bool { return !b.Now().Before(b.finalizeAt()) }

// StageContext bounds one stage by the stage timeout and the finalize reserve.
func (b Budget) StageContext(parent context.Context) (context.Context, context.CancelFunc) {
	deadline := b.Now().Add(b.Stage)
	if f := b.finalizeAt(); f.Before(deadline) {
		deadline = f
	}
	return context.WithDeadline(parent, deadline)
}

// StepDeadline bounds one non-model step — the render, and the probe a later
// release adds — by its own timeout d and by the run's finalize reserve, the
// same two limits StageContext gives a stage: d from now, or the reserve's
// deadline when that comes first. It is separate because such a step is not a
// stage: no model call, no stage timeout, its own timeouts.render (design
// artifact-runs.md §3, §6: the timeout is the compute cap).
//
// byReserve says which of the two bounds applied, so a step that ends at this
// deadline can say which one cut it: the reserve holds whatever d asks for
// (design §4.5), and reporting such a step as a timeout of d would blame a
// bound that never fired (runRender).
func (b Budget) StepDeadline(d time.Duration) (deadline time.Time, byReserve bool) {
	deadline = b.Now().Add(d)
	if f := b.finalizeAt(); f.Before(deadline) {
		return f, true
	}
	return deadline, false
}

// WatchCancel returns a context cancelled with ErrCancelled once check
// reports a cancel request. The returned stop function ends the watch.
//
// onCancel, when not nil, is called just before the cancel, so the run
// records it the moment the marker is seen. It returns false when a halt
// was recorded first: the context is still cancelled, but the run's
// outcome stays the halt.
func WatchCancel(parent context.Context, check func(context.Context) (bool, error), every time.Duration, onCancel func() bool) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if ok, err := check(ctx); err == nil && ok {
					if onCancel != nil {
						onCancel()
					}
					cancel(ErrCancelled)
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(nil) }
}

// interruptedPrefix starts the reason of a stage stopped by the execution
// being stopped (SIGTERM), when no cancel marker says why.
const interruptedPrefix = "interrupted (execution stopped)"

// cancelNowPrefix starts the reason when the marker is there and the
// execution was stopped at once: fugaro cancel --now.
const cancelNowPrefix = "cancelled (stopped by fugaro cancel --now)"

// cancelPrefix is cancelNowPrefix for a marker that is not a --now one: the
// grace of a plain cancel ran out.
const cancelPrefix = "cancelled (stopped by fugaro cancel)"

// clockClass is the class of a stage that StageError says ran out of a clock,
// "" for every other ending.
func clockClass(stageCtx context.Context, b Budget) failure.Class {
	var halt *HaltError
	switch {
	case errors.As(context.Cause(stageCtx), &halt), errors.Is(context.Cause(stageCtx), ErrCancelled),
		!errors.Is(stageCtx.Err(), context.DeadlineExceeded):
		return ""
	case b.Exhausted():
		return failure.TimeBudgetExhausted
	}
	return failure.StageTimeout
}

// StageError explains why a stage ended early, for the run record and draft PR.
func StageError(stage string, stageCtx context.Context, b Budget, err error) string {
	var halt *HaltError
	switch {
	case errors.As(context.Cause(stageCtx), &halt):
		return fmt.Sprintf("halted during %s: %s", stage, halt.Halt.Detail)
	case errors.Is(context.Cause(stageCtx), ErrCancelled):
		return "cancelled during " + stage
	case errors.Is(stageCtx.Err(), context.DeadlineExceeded) && b.Exhausted():
		return "time budget exhausted during " + stage
	case errors.Is(stageCtx.Err(), context.DeadlineExceeded):
		return fmt.Sprintf("stage %s timed out after %s", stage, b.Stage)
	case stageCtx.Err() != nil && errors.Is(context.Cause(stageCtx), context.Canceled):
		// The runner's own context was cancelled from outside (SIGTERM),
		// with no cancel marker read here: not a stage failure.
		return interruptedPrefix + " during " + stage
	default:
		return fmt.Sprintf("stage %s failed: %v", stage, err)
	}
}
