package runner

import (
	"context"
	"errors"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// errCancelNow is a push not made because of fugaro cancel --now.
var errCancelNow = errors.New("not pushed: " + cancelNowPrefix)

// settleTimeout bounds the read of the remote after a push was cut short: a
// stopped container has seconds left, and its ending is still to be saved.
const settleTimeout = 5 * time.Second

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
	landed := err == nil
	if err != nil && ctx.Err() != nil {
		// Cut short: only the remote knows whether it landed.
		// shortcut: a push the host is still applying reads as not landed;
		// read again after a pause if a record is ever seen to miss one.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
		defer cancel()
		tip, terr := r.repo.RemoteTip(sctx, r.rec.Branch)
		if terr != nil {
			r.d.Log.Warn("reading the branch after a push was cut short failed; it may have landed", "err", r.redact(terr.Error()))
			return err
		}
		landed = tip == sha
	}
	r.rec.PushingHead = ""
	if landed {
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
	if h := r.rec.PushingHead; h != "" {
		reason += ", but an earlier push of " + shortSHA(h) + " may have landed"
	}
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
