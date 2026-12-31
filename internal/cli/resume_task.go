package cli

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// resumeTask is the task of the run that continues a paused one, shared by the
// hand resume and the daemon's so the two cannot come apart. The branch comes
// from the launcher-written task alone, never the job-written record, which a
// run's own agent can rewrite; the pull request comes from the record, the only
// reader of it. A pause with no pull request leaves pr unset and the run opens
// it at its first push.
func resumeTask(ts *task.Spec, rec *runstore.Record, pausedID, runID string) task.Spec {
	next := *ts
	next.RunID = runID
	next.Branch = cmp.Or(ts.Branch, ts.RunBranch, "fugaro/"+pausedID)
	next.RunBranch = ""
	next.PR = 0
	if rec.PR != nil && rec.PR.Number > 0 {
		next.PR = rec.PR.Number
	}
	next.PreviousRun = pausedID
	next.PreviousRunNewest = false // the paused task's own, about another run
	// The stored list is never reused; fix_ci is inherited.
	if next.KnownFailures != nil {
		next.KnownFailures = nil
		if ts.KnownFailures.FixCI {
			next.KnownFailures = &task.KnownFailures{FixCI: true}
		}
	}
	next.Resumes = pausedID
	return next
}

// prepareResume names the one run that continues a pause and stores its task,
// for the daemon and for `fugaro resume`: every attempt, whoever makes it, is of
// the run the pause's index entry names (D5183). The entry and the stored task
// sit where the repository's job can write, so the entry gives a run ID only,
// and the task is derived again and must match. started is a resume that already
// has its launch: nothing is left to do. A launch still in flight is a
// *launchGoing.
func prepareResume(ctx context.Context, env *cloudEnv, slug, paused string, ts *task.Spec, rec *runstore.Record, resumeAt, now time.Time, warn io.Writer) (next task.Spec, started bool, err error) {
	if held := env.holdGate(ctx, slug); held != nil {
		// A resume that already started is still named, and nothing is indexed for
		// one that has not.
		e, err := runstore.ReadResumeIndex(ctx, env.bucket.Bucket, slug, paused)
		if err != nil || e == nil {
			return next, false, held
		}
		if going, err := resumerGoing(ctx, runstore.Open(env.bucket.Bucket, slug, e.Resumer), paused); err != nil || !going {
			return next, false, held
		}
		return resumeTask(ts, rec, paused, e.Resumer), true, nil
	}
	run, err := pauseResumer(ctx, env, slug, paused, resumeAt, now)
	if err != nil {
		return next, false, err
	}
	next = resumeTask(ts, rec, paused, run)
	s := runstore.Open(env.bucket.Bucket, slug, run)
	if going, err := resumerGoing(ctx, s, paused); err != nil || going {
		return next, going, err
	}
	// Read before anything is asked for: a second ask would only wait for this
	// launch, or on the ticket route take its ticket away.
	c, err := s.ReadClaim(ctx)
	switch {
	case err == nil && now.Sub(c.At) < claimTTL:
		return next, false, resumeInFlight(&next, c.At)
	case err != nil && !errors.Is(err, runstore.ErrNotFound):
		return next, false, remote(err)
	}
	if err := knownFailuresGate(ctx, env, &runOptions{}, slug, &next, warn); err != nil {
		return next, false, err
	}
	fresh := next.KnownFailures
	err = createTask(withHoldClear(ctx, slug), env, s, &next, warn)
	if errors.Is(err, errDifferentTask) || taskNotJSON(err) {
		return next, false, userErr("run %s holds another task than the resume of %s, so nothing started; `fugaro cancel %s` ends the pause",
			task.ShortRun(run), task.ShortRun(paused), paused)
	}
	if err != nil {
		return next, false, resumeTaskErr(err, paused)
	}
	// createTask keeps a stored task, and its list may be the job's own writing.
	next.KnownFailures = fresh
	return next, false, restampKnownFailures(ctx, env, s, &next, warn)
}

// resumerGoing reports whether the run of s resumes paused and has started.
func resumerGoing(ctx context.Context, s *runstore.Store, paused string) (bool, error) {
	// A task this release cannot use may be a newer one's, and its run going.
	have, err := s.ReadTask(ctx)
	if !taskUnusable(err) && (err != nil || have.RunID != s.RunID() || have.Resumes != paused) {
		return false, nil
	}
	return readResumerStarted(ctx, s)
}

// resumeTaskErr is err, or the way out where the task it is about is one only a
// newer release can use.
func resumeTaskErr(err error, paused string) error {
	if !taskUnusable(err) || taskNotJSON(err) {
		return err
	}
	return userErr("resuming %s needs a newer fugaro: `brew upgrade dimipaun/tap/fugaro && fugaro update`; to give up, `fugaro cancel %s`",
		task.ShortRun(paused), safetext.Field(paused))
}

// pauseResumer is the run a pause's index entry names, written first for a pause
// that has none, and always read back: the first writer's run is everybody's.
func pauseResumer(ctx context.Context, env *cloudEnv, slug, paused string, resumeAt, now time.Time) (string, error) {
	unusable := func(err error) error {
		return remote(fmt.Errorf("the resume index of %s could not be used, so nothing started: %w", task.ShortRun(paused), err))
	}
	e, err := runstore.ReadResumeIndex(ctx, env.bucket.Bucket, slug, paused)
	if err != nil {
		return "", unusable(err)
	}
	if e == nil {
		// Releases up to 0.49.0 indexed no hand resume and no resume that failed,
		// so a run that already names the pause is taken first, once.
		at := func(string, string) (pauseFact, bool) { return pauseFact{resumeAt: resumeAt}, true }
		resumed, run, err := resumersOf(ctx, env.bucket, task.Ref{Slug: slug, RunID: paused}, at, nil)
		if err != nil {
			return "", unusable(err)
		}
		run = cmp.Or(resumed[pauseRowKey(slug, paused)], run)
		if run == "" {
			if run, err = task.NewRunID(now, rand.Reader); err != nil {
				return "", err
			}
		}
		if err := runstore.PutResumeIndex(ctx, env.bucket.Bucket, runstore.ResumeIndexEntry{Slug: slug, PausedRun: paused, Resumer: run, At: now}); err != nil {
			return "", unusable(err)
		}
		if e, err = runstore.ReadResumeIndex(ctx, env.bucket.Bucket, slug, paused); err != nil {
			return "", unusable(err)
		}
	}
	if e == nil {
		return "", userErr("the resume index entry of %s is not readable, so nothing started; `fugaro cancel %s` ends the pause", task.ShortRun(paused), paused)
	}
	return e.Resumer, nil
}

// launchResume is launchRun for a resume prepareResume prepared. A pause another
// run holds is one no launch here can continue: only a release before the index
// named the run first leaves one.
func launchResume(ctx context.Context, env *cloudEnv, slug string, next *task.Spec, now time.Time) (launchResult, error) {
	// The paused run's own mark; a record that cannot be read gives none.
	if l, err := runstore.Open(env.bucket.Bucket, slug, next.Resumes).ReadLaunch(ctx); err == nil && l.PersonInstructed {
		ctx = withPersonInstructed(ctx)
	}
	res, err := launchRun(ctx, env, slug, next, now)
	if errors.Is(err, orchestrator.ErrPauseAlreadyResumed) {
		// A service up to 0.49.0 refuses the second grant of the run that holds the
		// pause; every later one grants it again (D5180).
		if _, db, derr := budgetDBFor(ctx, env.lc); derr == nil {
			if held, herr := pauseHolderOf(ctx, db, slug, next.Resumes); herr == nil && held == next.RunID {
				return res, userErr("%s was not resumed: the credentials service is older than this release; run `fugaro update`, then try again", task.ShortRun(next.Resumes))
			}
		}
		return res, userErr("another run holds the pause of %s; if none is going, `fugaro cancel %s` ends it", task.ShortRun(next.Resumes), safetext.Field(next.Resumes))
	}
	return res, err
}

// launchGoing is a launch another launcher may still be making: the caller
// starts nothing.
type launchGoing struct{ line string }

func (e *launchGoing) Error() string { return e.line }

// resumeInFlight is that answer for a resume whose launch was asked for at.
func resumeInFlight(next *task.Spec, at time.Time) error {
	return userErr("%w", &launchGoing{fmt.Sprintf("%s was already launched to resume %s; if it never starts, run `fugaro resume %s` after %s",
		task.ShortRun(next.RunID), task.ShortRun(next.Resumes), next.Resumes, at.Add(claimTTL).UTC().Format("15:04Z"))})
}

// retryLine is the command that tries a launch again: a resume is retried by its
// pause, since --retry of one is refused while the pause stands.
func retryLine(spec *task.Spec, run string) string {
	if spec.Resumes != "" {
		return "fugaro resume " + safetext.Field(spec.Resumes)
	}
	return "fugaro run --retry " + oneLine(run)
}
