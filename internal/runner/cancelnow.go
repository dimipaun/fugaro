package runner

import (
	"context"
	"errors"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// errCancelNow is a push not made because of fugaro cancel --now.
var errCancelNow = errors.New("not pushed: " + cancelNowPrefix)

// settleTimeout bounds the reads of the remote after a push that failed without
// a refusal: a stopped container has about 10 seconds, and its ending is still
// to be saved.
const (
	settleTimeout = 3 * time.Second
	settlePoll    = 500 * time.Millisecond
	// readWaitDelay: a killed read's own child can hold its output open past
	// the read's limit.
	readWaitDelay = 100 * time.Millisecond
)

// push is the one way a run's commits leave it: refused after a cancel --now or
// over a person's commit (errUndone), and on the record before and after, so a run killed at any point of it does
// not read as one that pushed nothing. A push that failed on the way (a dropped
// connection) and landed is a success. ctx is the one do pushes under.
func (r *run) push(ctx context.Context, sha string, do func() error) error {
	if r.cancelNow(ctx) {
		return errCancelNow
	}
	kept, dropped, err := r.checkPersonCommits(ctx, sha)
	if err != nil {
		return err
	}
	r.recordCarried(kept, dropped)
	if start := r.workBase(); gitops.IsFullSHA(start) {
		r.repo.Start = start
	}
	r.rec.PushingHead = sha
	r.save(ctx)
	err = do()
	ahead := errors.Is(err, gitops.ErrOriginAhead)
	if ahead {
		err = nil
	}
	// A failed LFS upload sent no ref, so nothing of it can land.
	landed, cut := err == nil, err != nil && !errors.Is(err, gitops.ErrLFSUpload) && (ctx.Err() != nil || !pushRefused(err))
	if cut {
		tip, serr := r.settlePush(ctx, sha)
		if serr != nil {
			r.d.Log.Warn("a push failed and the branch could not be read; it may have landed", "err", r.redact(serr.Error()))
			r.rec.NoteCut(sha) // the next push takes PushingHead over
			r.save(ctx)
			return err
		}
		landed = tip == sha
		// Over someone else's commit the push's lease can no longer hold.
		cut = !errors.Is(err, gitops.ErrForeignTip) || tip == "" || tip == r.rec.PushedHead || r.follow != nil && tip == r.follow.startSHA
	}
	r.rec.PushingHead = ""
	switch {
	case landed:
		r.rec.PushedHead = sha
		if !ahead { // else what is over sha may be a cut push that landed late
			r.rec.CutHead, r.rec.CutHeads = "", nil
		}
	case cut:
		r.rec.CutHead = sha
		r.rec.NoteCut(sha)
	case errors.Is(err, gitops.ErrMayHaveLanded):
		r.rec.NoteCut(sha)
	}
	r.save(ctx)
	if landed && err != nil {
		r.d.Log.Warn("a push failed but landed", "sha", shortSHA(sha), "err", r.redact(err.Error()))
	}
	if landed && ctx.Err() == nil {
		return nil
	}
	return err
}

// pushRefused reports whether err says the push did not land. ErrForeignTip
// does not: PushExisting also returns it when its own push landed and the
// connection dropped. After ErrLFSUpload the branch can be at the commit only
// by the agent's own push, without its LFS objects.
func pushRefused(err error) bool {
	var rej *gitops.PushRejected
	return errors.As(err, &rej) || errors.Is(err, gitops.ErrBranchGone) || errors.Is(err, gitops.ErrNotFastForward) || errors.Is(err, gitops.ErrLFSUpload)
}

// settlePush is the branch's tip on the remote after a push of sha that failed:
// it reads until that is sha or settleTimeout passes, since the host may still
// be applying it and a read can fail in passing. An error is a remote that never
// answered.
// shortcut: a push applied later than settleTimeout reads as not landed, and
// only cut_heads names it; wait longer only if the container's time allows it.
func (r *run) settlePush(ctx context.Context, sha string) (tip string, err error) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	repo := *r.repo
	repo.WaitDelay = readWaitDelay
	for read := false; ; {
		now, rerr := repo.RemoteTip(sctx, r.rec.Branch)
		switch {
		case rerr == nil && now == sha:
			return now, nil
		case rerr == nil:
			tip, read, err = now, true, nil
		case !read:
			err = rerr
		}
		select {
		case <-sctx.Done():
			return tip, err
		case <-time.After(settlePoll):
		}
	}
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
