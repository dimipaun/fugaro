package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitops"
)

// Checkpoint pushes (design checkpoint-pushes.md). While a first run's
// stage runs, the runner reads the run branch's tip every checkpointPoll,
// locally, and pushes a new tip once it has been still for checkpointQuiet,
// at most once per checkpointMinGap; each stage boundary pushes what is
// left at once. Pushes are fast-forward only, by sha, with the runner's
// credentials and the same guards as finalize's push, plus a scan for the
// values the run redacts. A checkpoint never fails the run, never forces,
// never commits and never touches the working tree or the index. The draft
// pull request opens at the first checkpoint push, marked not verified.

// checkpointTicks makes the poll's ticker; tests replace it with a channel
// they drive (DriveCheckpoints).
var checkpointTicks = func(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

// checkpointTicked, when set, is called at the end of every poll (tests).
var checkpointTicked func()

// checkpointPushedSeam, when set by a test, runs in pushCheckpoint between
// a successful push and saving pushed_head.
var checkpointPushedSeam func()

// fetchedBaseSeam, when set by a test, runs in bootstrap right after the
// base branch is fetched.
var fetchedBaseSeam func()

// checkpointersRunning counts the checkpoint goroutines alive, so a test
// can see that a stage's end stopped its own.
var checkpointersRunning atomic.Int32

// checkpointState is the run's checkpoint bookkeeping, touched only by the
// running stage's checkpoint goroutine (and, for sched, lazily created by
// it the first time); the run goroutine reads it only after startCheckpoints'
// stop has returned.
type checkpointState struct {
	// sched persists across stage boundaries, not just within one stage: a
	// boundary push (Task 6) still counts as the last push for the next
	// stage's minute, and the schedule is what remembers that.
	sched     *checkpointSchedule
	stopped   bool            // a permanent reason: no more checkpoints this run
	warned    map[string]bool // warnings already logged, by kind
	openTries int             // checkpoint pushes that tried to open the draft
	pushes    int             // checkpoint pushes made
	landed    bool            // the stage ended before a landed push's afterCheckpoint was done: the boundary owes it
}

// checkpointsOn reports whether this run checkpoints: a first run, with a
// resolved base and start commits (bootstrap may have failed to read them),
// whose fugaro.yaml leaves git.pr.checkpoints on. An artifact run never
// does, whatever its fugaro.yaml says: it pushes no branch at all (design
// artifact-runs.md §3), and this is the gate that makes that true — the
// stage-boundary pushes and the mid-stage poll both start from here, so a
// run that never checkpoints never has a tip pushed for it. A report run
// never does either, for the same reason and the same gate: its branch must
// hold the commit its own first step made and nothing else (the digest step's
// generated reports, digest.go T3.3; the commit-reports step's stored ones,
// reports_commit.go R9), and what a stage commits is discarded at finalize —
// so a tip pushed while a stage runs would publish a state of the branch no
// run of the recipe ever meant to, whatever finalize pushes after it. Finalize
// pushes the step's own commit, once deterministicFinalize has put the branch
// back to it. A challenger arm never checkpoints either, for the same reason
// and the same gate (A2.1): it pushes nothing at all, at a stage boundary or
// mid-stage, so no tip of it may exist for a developer to fetch.
func (r *run) checkpointsOn() bool {
	return r.follow == nil && !r.artifact && !r.digest && !r.commitReports && !r.shadow && r.baseSHA != "" && r.startSHA != "" && r.cfg != nil && r.cfg.Git.PR.CheckpointsOn()
}

// startCheckpoints starts the stage's checkpoint goroutine on stageCtx and
// returns its stop, which cancels it and waits for it: nothing of it runs
// once stop returns. stop is safe to call more than once.
func (r *run) startCheckpoints(stageCtx context.Context, stage string) (stop func()) {
	// With no more pushes the poll still records an early build's result.
	if !r.checkpointsOn() || (r.ckpt.stopped && r.early.build == nil) {
		return func() {}
	}
	if r.ckpt.sched == nil {
		// The start commit, not the base's: a run started from another ref
		// than its base branch starts ahead of the base with nothing of
		// the agent's on it.
		r.ckpt.sched = newCheckpointSchedule(r.startSHA)
	}
	ctx, cancel := context.WithCancel(stageCtx)
	ticks, stopTicks := checkpointTicks(checkpointPoll)
	done := make(chan struct{})
	checkpointersRunning.Add(1)
	go func() {
		defer close(done)
		defer checkpointersRunning.Add(-1)
		defer stopTicks()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				r.checkpointTick(ctx, stage)
			}
		}
	}()
	return sync.OnceFunc(func() { cancel(); <-done })
}

// setStageCkptStop registers the running stage's checkpointer stop, or clears
// it with nil once the stage is over. A stage with no poll is not registered as
// nil: startCheckpoints returns a no-op func(){} for one, so the field always
// holds something callable.
func (r *run) setStageCkptStop(stop func()) {
	r.mu.Lock()
	r.stageCkptStop = stop
	r.mu.Unlock()
}

// stopStageCheckpointer stops the running stage's checkpointer, if one is
// live, and waits for it: after it returns, nothing of that poll can write the
// run's record or the pull request, and its caller is the only writer left.
//
// It is a no-op between stages and for a run that never checkpoints
// (startCheckpoints registers a no-op for one): a run with no poll goroutine
// has nothing to stop, so any goroutine but the poll's own may call it. A
// governance halt stops the poll with it before writing the checkpoint's
// report to the pull request (governanceHalt), because the poll writes the same
// pull-request state and the same record (prflow.go) and is still alive
// mid-stage — the halt's own cancel reaches it only after the watcher's grace
// period.
//
// It must not be called from the stage's checkpoint poll goroutine: that is
// the goroutine it waits for. No tripwire runs there — the poll calls only
// runner code (checkpointTick and the push path below, prflow.go, and the
// status render) — so no caller of governanceHalt is on it.
func (r *run) stopStageCheckpointer() {
	r.mu.Lock()
	stop := r.stageCkptStop
	r.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// warnCheckpoint logs msg once per run for key.
func (r *run) warnCheckpoint(key, msg string, args ...any) {
	if r.ckpt.warned == nil {
		r.ckpt.warned = map[string]bool{}
	}
	if r.ckpt.warned[key] {
		return
	}
	r.ckpt.warned[key] = true
	r.d.Log.Warn(msg, args...)
}

// stopCheckpoints ends checkpoints for the run, for a reason no later poll
// can change; finalize then pushes, or refuses, as it always did. Called at
// most once: every later poll sees ckpt.stopped in checkpointBlocked and
// returns before anything could call this again.
func (r *run) stopCheckpoints(reason string, args ...any) {
	r.ckpt.stopped = true
	r.d.Log.Warn("no more checkpoint pushes this run: "+reason+"; finalize pushes as usual", args...)
}

// checkpointBlocked reports whether no checkpoint may run now.
func (r *run) checkpointBlocked(ctx context.Context) bool {
	return ctx.Err() != nil || r.ckpt.stopped || r.pr.gone || r.haltValue() != nil || r.isCancelled() || r.budget.Exhausted()
}

// checkpointTip reads the run branch's tip, locally; false when the
// checkout is busy (the next poll looks again) or the read failed.
func (r *run) checkpointTip(ctx context.Context) (string, bool) {
	sha, err := r.repo.CheckpointTip(ctx, r.rec.Branch)
	switch {
	case errors.Is(err, gitops.ErrGitBusy):
		return "", false
	case err != nil:
		r.warnCheckpoint("tip", "reading the run branch for a checkpoint failed", "err", r.redact(err.Error()))
		return "", false
	}
	return sha, true
}

// checkpointTick is one poll: read the tip locally and push it when the
// schedule says so. A poll whose tip is unchanged makes no network call.
// Every failure is a warning; a panic is recovered here, as a goroutine's
// panic would end the process.
func (r *run) checkpointTick(ctx context.Context, stage string) {
	if checkpointTicked != nil {
		defer checkpointTicked()
	}
	defer func() {
		if p := recover(); p != nil {
			r.d.Log.Error("a checkpoint panicked; carrying on", "stage", stage, "panic", r.redact(fmt.Sprint(p)))
		}
	}()
	if r.recordEarlyPublish() {
		r.save(ctx)
	}
	if r.checkpointBlocked(ctx) {
		return
	}
	r.takePublishRequest(ctx, stage, true)
	if r.ckpt.stopped {
		return
	}
	sha, ok := r.checkpointTip(ctx)
	if !ok || !r.ckpt.sched.due(r.d.Now(), sha, r.rec.PushedHead) {
		return
	}
	r.checkpointPush(ctx, stage, sha, true)
}

// checkpointSince is where a checkpoint's secret scan and workflow guard
// start: the last pushed commit, or, before the first push, the commit the
// run was cut from — the base of every commit the push adds, exactly as
// finalize's guards measure them (workBase). Not a base branch, which is
// another branch when the run was started from one: measured against it, a
// run cut from console looks like it changed every workflow file console
// already carried, which stops the run's checkpoints for good. And never a
// ref name such as origin/<base> that the agent's own git could repoint
// once it controls the checkout (C6a).
func (r *run) checkpointSince() string {
	if r.rec.PushedHead != "" {
		return r.rec.PushedHead
	}
	return r.workBase()
}

// checkpointPush pushes sha, the tip just read: every check is on sha,
// never on HEAD, which the agent may have moved since. during says it is a
// poll's push, mid-stage, rather than a boundary's.
func (r *run) checkpointPush(ctx context.Context, stage, sha string, during bool) {
	now := r.d.Now()
	if !r.checkpointAhead(ctx, sha) {
		return // no commit of the run's own on it
	}
	if !r.checkpointClean(ctx, sha) {
		if !r.ckpt.stopped {
			r.ckpt.sched.failed(now)
		}
		return
	}
	// A checkpoint makes no commit of its own (the agent may be mid-stage),
	// so a change under readonly_paths waits for a push that restores it.
	if paths, err := r.readonlyChanged(ctx, r.readonlyStartSHA(), sha); err != nil {
		r.d.Log.Warn("checkpoint skipped: reading the read-only paths failed", "err", r.redact(err.Error()))
		return
	} else if len(paths) > 0 {
		r.d.Log.Info("checkpoint skipped: the run changed read-only paths", "paths", r.redact(strings.Join(paths, ", ")))
		return
	}
	err := r.pushCheckpoint(ctx, sha)
	if r.rec.PushedHead == sha { // landed, whatever the push itself said
		err = nil
	}
	switch {
	case err == nil:
	case errors.Is(err, gitops.ErrNotFastForward):
		r.ckpt.sched.failed(now)
		r.warnCheckpoint("rewritten", "the run branch's pushed commits were rewritten; checkpoints wait until a push fast-forwards again (finalize pushes the branch as it is)", "sha", shortSHA(sha))
		return
	case r.asRefusal(err) != nil:
		// The text names files the agent chose: redacted like every
		// other text this file logs.
		r.stopCheckpoints("the host would refuse the push", "reason", r.redact(r.refusalText(r.asRefusal(err))))
		return
	case ctx.Err() != nil:
		return // the stage ended mid-push; the boundary or finalize pushes
	default:
		r.ckpt.sched.failed(now)
		r.warnCheckpoint("push", "a checkpoint push failed; it is retried in a few minutes", "err", r.redact(err.Error()))
		return
	}
	r.ckpt.sched.pushed(now)
	r.ckpt.pushes++
	r.d.Log.Info("checkpoint pushed", "stage", stage, "sha", shortSHA(sha), "n", r.ckpt.pushes, "boundary", !during)
	if ctx.Err() != nil {
		r.ckpt.landed = true
		return
	}
	r.afterCheckpoint(ctx, stage, during)
}

// boundaryCheckpoint pushes what a stage left committed and unpushed, at
// once, on the run goroutine after the stage's checkpointer stopped: the
// agent is idle, so there is nothing to wait for, and a boundary is exempt
// from the per-minute limit (a run has a handful of them).
func (r *run) boundaryCheckpoint(ctx context.Context, stage string) {
	// On the run goroutine, not its own: a panic here must not reach
	// afterStage's recover, which logs its panic unredacted.
	defer func() {
		if p := recover(); p != nil {
			r.d.Log.Error("a checkpoint panicked; carrying on", "stage", stage, "panic", r.redact(fmt.Sprint(p)))
		}
	}()
	// checkpointBlocked is defence in depth for a halt, an exhausted budget
	// and the stage's context: a halted stage or a spent run cap returns
	// before afterStage, so today only a cancel mark (a run that goes on) or
	// a stopped checkpointer reaches it. It is cheap and it keeps the
	// boundary on the same rules as a poll.
	if !r.checkpointsOn() || r.checkpointBlocked(ctx) {
		return
	}
	landed := r.ckpt.landed
	r.ckpt.landed = false
	sha, ok := r.checkpointTip(ctx)
	if !ok || sha == r.rec.PushedHead {
		if landed { // a busy checkout does not hold back the draft
			r.afterCheckpoint(ctx, stage, false)
		}
		return
	}
	r.checkpointPush(ctx, stage, sha, false)
}

// afterCheckpoint opens the draft at the first checkpoint push, or brings an
// open draft's status section up to date. With early_draft false the branch
// is all a checkpoint pushes: the PR opens at finalize. Opening the draft is
// tried at most checkpointOpenTries times, once per checkpoint push; after
// that the verified boundary or finalize opens it.
func (r *run) afterCheckpoint(ctx context.Context, stage string, during bool) {
	if !r.cfg.Git.PR.EarlyDraftOn() || r.pr.gone {
		return
	}
	if r.rec.PR == nil {
		if r.ckpt.openTries >= checkpointOpenTries {
			return // left to the verified boundary or finalize
		}
		r.ckpt.openTries++
		r.openDraftPR(ctx, stage, during)
		if ctx.Err() != nil && r.rec.PR == nil {
			// The stage's end cut this try short: the boundary makes it again.
			r.ckpt.openTries--
			r.ckpt.landed = true
		}
		return
	}
	r.statusUpdate(ctx, stage, during)
}

// checkpointAhead reports whether sha, the tip read, holds a commit of the
// run's own: it is not the start commit, the base commit or the last pushed
// one, nor behind any of them (the agent reset the branch back, say with
// git reset --hard HEAD~1, which would otherwise create the remote branch
// at an old base commit). It judges on the tip read and the frozen SHAs
// only (C6a), never on a ref name such as origin/<base>: the agent's own
// git could repoint that local ref to make every tip look behind, silently
// stopping checkpoints for the rest of the run. A failed check warns once
// and pushes nothing; the next poll checks again.
func (r *run) checkpointAhead(ctx context.Context, sha string) bool {
	if sha == r.startSHA || sha == r.baseSHA || sha == r.rec.PushedHead {
		return false
	}
	for _, c := range []string{r.startSHA, r.baseSHA, r.rec.PushedHead} {
		if c == "" {
			continue
		}
		behind, err := r.repo.IsAncestor(ctx, sha, c)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				r.warnCheckpoint("ahead", "checking a checkpoint against the base failed; not pushing it", "err", r.redact(err.Error()))
			}
			return false
		case behind:
			return false
		}
	}
	return true
}

// checkpointClean scans the commits a checkpoint would add (checkpointSince
// to sha) for a value the run redacts. A hit stops checkpoints for the run:
// every later push would carry that commit. A binary or very large range is
// pushed, as finalize would push it.
func (r *run) checkpointClean(ctx context.Context, sha string) bool {
	redact := agent.RedactFunc(r.secretList())
	scan, err := r.repo.ScanRange(ctx, r.checkpointSince(), sha, func(text string) bool { return redact(text) != text })
	switch {
	case err != nil:
		r.warnCheckpoint("scan", "checking a checkpoint's commits for secrets failed; not pushing it", "err", r.redact(err.Error()))
		return false
	case scan.Hit:
		r.stopCheckpoints("the new commits hold a value the run redacts (a secret)")
		return false
	}
	return true
}

// pushCheckpoint pushes sha fast-forward only, after finalize's workflow
// guard on that exact commit, and saves pushed_head at once, as every push
// does, so a run killed later still says what reached the remote.
func (r *run) pushCheckpoint(ctx context.Context, sha string) error {
	r.refreshForPush(ctx)
	// finalize's guard over the range this push adds: the same two bounds
	// (checkpointSince and the bases the run works from), so a checkpoint is
	// refused exactly when the push it makes would be.
	if rej := r.workflowGuardAt(ctx, r.checkpointSince(), sha); rej != nil {
		return rej // no network call for a push GitHub is sure to refuse
	}
	pctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	return r.push(pctx, sha, func() error {
		if err := r.repo.PushFastForward(pctx, r.rec.Branch, sha); err != nil {
			return err
		}
		if checkpointPushedSeam != nil {
			checkpointPushedSeam()
		}
		return nil
	})
}
