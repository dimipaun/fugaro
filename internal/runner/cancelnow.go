package runner

import (
	"context"
	"errors"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// errCancelNow is a push not made because of fugaro cancel --now.
var errCancelNow = errors.New("not pushed: " + cancelNowPrefix)

// push is the one way a run's commits leave it: refused after a cancel --now,
// and on the record before and after, so a run killed at any point of it does
// not read as one that pushed nothing. ctx is the one do pushes under.
func (r *run) push(ctx context.Context, sha string, do func() error) error {
	if r.cancelNow(ctx) {
		return errCancelNow
	}
	r.rec.PushingHead = sha
	r.save(ctx)
	err := do()
	if err != nil && ctx.Err() != nil {
		return err // cut short: whether it landed is not known
	}
	r.rec.PushingHead = ""
	if err == nil {
		r.rec.PushedHead = sha
	}
	r.save(ctx)
	return err
}

// cancelNow reports whether the cancel marker is a --now one. It is read on a
// context of its own: the SIGTERM that follows the marker has ended the run's.
func (r *run) cancelNow(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusCallTimeout)
	defer cancel()
	now, err := r.d.Store.CancelNowRequested(cctx)
	if err != nil {
		r.d.Log.Warn("reading the cancel marker before a push failed; pushing", "err", r.redact(err.Error()))
	}
	return now
}

// endCancelNow ends a run stopped by cancel --now before its push. The ending
// is saved first, since the container has seconds left; the work follows, into
// the runs bucket. A first run's early draft says it stopped, and a
// follow-up's pull request is left as it was.
func (r *run) endCancelNow(ctx context.Context, records []verify.Record) {
	r.markCancelled()
	early := r.follow == nil && r.rec.PR != nil
	outcome := runstore.OutcomeNone
	if early {
		outcome = runstore.OutcomeDraft
	}
	end := func(reason string) {
		if h := r.haltValue(); h != nil {
			r.rec.Halt = h
			r.recordEnd(runstore.StatusHalted, outcome, haltClass(h.Reason), (&HaltError{*h}).Error()+"; "+reason)
			return
		}
		r.recordEnd(runstore.StatusCancelled, outcome, failure.Cancelled, reason)
	}
	reason := cancelNowPrefix + "; nothing more was pushed"
	end(reason)
	r.save(ctx)
	if r.follow == nil || r.rec.HeadSHA != r.follow.startSHA {
		reason += " (" + r.saveWork(ctx, "") + ")"
		end(reason)
	}
	r.d.Log.Warn("the run ended without pushing", "reason", r.rec.Reason)
	r.storeEnded(ctx, records)
	if early {
		stopped := "**Stopped:** " + inlineText(r.redact(reason))
		if err := r.settleText(ctx, r.rec.PR.Number, r.sectionLines(stopped, r.updated("stopped"))); err != nil {
			r.d.Log.Warn("updating the pull request status failed", "err", r.redact(err.Error()))
		}
	}
}
