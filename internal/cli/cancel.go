package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// Cancel statuses, as cancel --json reports them.
const (
	cancelAlreadyFinished = "already-finished"  // the execution had ended; no marker written
	cancelNotLaunched     = "not-launched"      // never launched; the marker stops a --retry
	cancelLaunching       = "launching"         // a launch is in flight; the marker stops it (launcher or runner)
	cancelFinalized       = "finalized"         // the runner finalized after the marker (a PR, draft or ready, unless the run needed none: cancelResult.NoPR)
	cancelCancelled       = "cancelled"         // the execution was cancelled through the backend
	cancelUnfinalized     = "ended-unfinalized" // the execution ended (or vanished) without a final record
	cancelRequested       = "requested"         // another machine's local run: the marker stops its runner
	cancelPauseCancelled  = "pause-cancelled"   // a paused run's chain was ended: the service marked its pause cancelled
)

// defaultFinalizeReserve is the grace floor when the run's workflow is not
// known here: the default timeouts.finalize_reserve's cap (config defaults).
const defaultFinalizeReserve = 5 * time.Minute

// cancelPauseDo is the one seam the paused run's cancel goes through, and it is
// a package variable for the reason the designation call's is: no test mints an
// identity token or reaches a service.
var cancelPauseDo = func(ctx context.Context, serviceURL string, req credsvc.PauseCancelRequest) error {
	return cancelPauseOver(ctx, serviceURL, req)
}

type cancelOptions struct {
	cloud        cloudOptions
	grace        time.Duration
	finalizeWait time.Duration
	poll         time.Duration
	now, asJSON  bool
	// confirmStop waits for the backend to say a cancelled execution has ended,
	// as --now does, and calls one it did not see end "requested".
	confirmStop bool
	graceSet    bool          // --grace was given explicitly
	floor       time.Duration // --grace-floor, when floorSet (tests only)
	floorSet    bool
}

// cancelResult is what cancel reports.
type cancelResult struct {
	Project string `json:"project"` // the Fugaro project
	Run     string `json:"run"`
	Status  string `json:"status"`
	Marker  bool   `json:"marker"`       // the cancel marker was written
	Hard    bool   `json:"hard"`         // the execution was cancelled through the backend
	PR      string `json:"pr,omitempty"` // the run's PR URL, when result.json names one
	// NoPR is set with Status cancelFinalized when result.json's outcome is
	// "none": the run finalized needing no PR at all (a clean check gate),
	// or reached a terminal state before ever pushing (an infra_error or a
	// cancel during bootstrap) — never that a PR exists but this command
	// just doesn't have its URL.
	NoPR bool `json:"no_pr,omitempty"`
	// LockHeld is set with Status cancelAlreadyFinished, cancelUnfinalized
	// or cancelCancelled: the run's own branch lock is still live, naming
	// it, after cancel's own attempt to clear it (clearStaleLock) — which
	// needs the backend's own confirmation the execution ended, so it can
	// fail (the execution isn't confirmed terminal after all, the lock
	// changed underneath, or, under the 0.7.0 bucket hardening, access to
	// locks/ is refused: a stderr note names the gcloud command then).
	// False means cleared, already gone, or nothing proves one is there.
	LockHeld bool `json:"lock_held,omitempty"`
	// PushedHead is the commit the run pushed, or was pushing when it stopped,
	// after a --now cancel was asked for.
	PushedHead string `json:"pushed_head,omitempty"`
	// PushUnknown is set with --now when the record does not say whether the
	// run pushed: it stopped during a push (of PushedHead) or its finalize, or
	// has not stopped yet.
	PushUnknown bool `json:"push_unknown,omitempty"`

	branch string // the run's branch, for the message
	draft  bool   // the run left PR a draft, for the message
}

// nowStopWait bounds how long cancel --now waits for the execution it stopped
// to end: Cloud Run gives the container seconds after its SIGTERM.
var nowStopWait = 30 * time.Second

// requestCancel writes the cancel marker, saying so when it is a --now one.
func requestCancel(ctx context.Context, s *runstore.Store, now bool) error {
	if now {
		return s.RequestCancelNow(ctx)
	}
	return s.RequestCancel(ctx)
}

// awaitStopped polls until execution has ended, for at most nowStopWait, and
// reports whether it has.
func awaitStopped(ctx context.Context, be backend.Backend, execution string, poll time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, nowStopWait)
	defer cancel()
	for {
		e, err := be.Execution(ctx, execution)
		if errors.Is(err, backend.ErrNotFound) || (err == nil && e.State.Terminal()) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(poll, 2*time.Second)):
		}
	}
}

// notePush says on r whether the run pushed since before was read, from its
// record: a launcher holds no credential to read the branch with. A record
// still in finalize with no push on it may be an older runner's, which records
// a push only once it is done.
func (r *cancelResult) notePush(ctx context.Context, s *runstore.Store, before string, stopped bool) {
	rec, err := absent(s.ReadRecord(ctx))
	if err != nil {
		r.PushUnknown = true
		return
	}
	if rec == nil {
		r.PushUnknown = !stopped
		return
	}
	r.branch = rec.Branch
	if head := cmp.Or(rec.PushingHead, rec.PushedHead); head != before {
		r.PushedHead, r.PushUnknown = head, rec.PushingHead != ""
		return
	}
	r.PushUnknown = rec.Status == runstore.StatusRunning && (!stopped || rec.Stage == "finalize")
}

func newCancelCmd() *cobra.Command {
	var o cancelOptions
	cmd := &cobra.Command{
		Use:   "cancel RUN",
		Short: "Cancel a run, letting the runner open a draft PR first",
		Long: "Cancel RUN (a full run ID, or <repo-slug>/<run-id>).\n\n" +
			"cancel is the one command that acts on a run and takes no ending. Given the\n" +
			"last four or more characters of a run ID it cancels nothing: it looks them up\n" +
			"among the active runs, lists each one it names as <repo-slug>/<run-id> to\n" +
			"paste, and exits with an error.\n\n" +
			"cancel writes the run's cancel marker; the runner sees it, stops the current\n" +
			"stage and finalizes a draft PR. If the execution is still in a stage after\n" +
			"--grace, cancel stops it through Cloud Run. It never stops a run that is\n" +
			"opening its PR (finalize) or writing back its cache: it waits up to 10 more\n" +
			"minutes for finalize, and counts writeback as finalized. --grace is never\n" +
			"shorter than the workflow's timeouts.finalize_reserve (5m when neither the run\n" +
			"nor this checkout tells) plus 40s for the runner to notice the cancel. --now\n" +
			"stops the execution at once (so it takes no --grace), without waiting for the\n" +
			"draft PR, but still not mid-finalize; the run then pushes nothing more, and\n" +
			"cancel says so if a push was already under way.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if o.grace < 0 || o.finalizeWait < 0 || o.floor < 0 || o.poll <= 0 {
				return userErr("--grace and --finalize-wait must not be negative, and --poll must be positive")
			}
			o.graceSet, o.floorSet = cmd.Flags().Changed("grace"), cmd.Flags().Changed("grace-floor")
			env, err := openCloud(cmd.Context(), o.cloud)
			if err != nil {
				return err
			}
			defer env.Close()
			openRep := func() (*report.Reporter, report.Sink) { return reporterFor(cmd, "cancel", nil) }
			return cancelRun(cmd.Context(), env, &o, args[0], cmd.OutOrStdout(), cmd.ErrOrStderr(), openRep)
		},
	}
	f := cmd.Flags()
	f.DurationVar(&o.grace, "grace", 3*time.Minute, "how long to wait for the runner to finalize before cancelling the execution (at least the run's finalize reserve plus 40s)")
	f.BoolVar(&o.now, "now", false, "cancel the execution at once, without waiting for a draft PR")
	f.BoolVar(&o.asJSON, "json", false, "print the result as JSON")
	f.DurationVar(&o.finalizeWait, "finalize-wait", 10*time.Minute, "extra wait while the runner is in finalize")
	f.DurationVar(&o.poll, "poll", 10*time.Second, "how often to check the run")
	_ = f.MarkHidden("finalize-wait")
	f.DurationVar(&o.floor, "grace-floor", 0, "the least --grace, instead of the workflow's finalize reserve (tests)")
	cmd.MarkFlagsMutuallyExclusive("grace", "now") // --now would ignore --grace
	_ = f.MarkHidden("poll")
	_ = f.MarkHidden("grace-floor")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// cancelRun is cancel's flow (design §4.5) against env. newRep is how the
// command's reporter is opened, and nil for the callers that drive this flow
// directly (the tests of the flow itself), which print as they did before it
// had one.
func cancelRun(ctx context.Context, env *cloudEnv, o *cancelOptions, arg string, out, errOut io.Writer, newRep reporterOpener) (err error) {
	var (
		step *report.Step
		rep  *report.Reporter
		sink report.Sink
	)
	// The cancel is one step, and it is not ended here: emit ends it with the
	// result, just before the result's own message, so the verdict is read
	// above the sentence it is about. Every other way out of this flow is a
	// failure, and the deferred call below is what reports it. The log is
	// closed under the summary, so the closing line is in it.
	defer func() {
		if step != nil {
			if err != nil {
				step.Failed(err, nil)
			}
			rep.Summary()
		}
		if sink != nil {
			_ = sink.Close()
		}
	}()
	// Not locateLaunched: a never-launched run is a case cancel handles.
	//
	// The lookup is resolveRun's active-only reading (D1710): a full run ID or
	// <slug>/<run-id> goes straight to locateRun, so the act itself is
	// unchanged, while an ending is read against the active runs alone and is
	// answered with the list of the runs it names — as <slug>/<full run ID>,
	// to paste — and a user error. An ending never yields a run here, which is
	// what keeps the one destructive command off a name that could mean
	// another run.
	slug, id, err := resolveRun(ctx, env, arg, resolveRunOptions{out: out, errOut: errOut, asJSON: o.asJSON, activeOnly: true})
	if err != nil {
		return err
	}
	ref := slug + "/" + id
	// The role check (plan task RS6a, D1587) is before the reporter and before
	// any write of this command's: a cancel this credential may not make keeps
	// no log and marks nothing. D1587 gives cancel to an operator within scope
	// — an ordinary viewer does not cancel at all, and the run's own launcher is
	// not asked: the cloud bundles cancel on every run, so the scope is the
	// check. The scope is the run's own repository, which its stored task names
	// (requireRunAccess reads it there, as `runs show` does).
	if err := requireRunAccess(ctx, env, accesslib.ActionCancel, runstore.Open(env.bucket.Bucket, slug, id), "nothing was cancelled"); err != nil {
		return err
	}
	if newRep != nil {
		// The reporter opens where the cancel's own work does, once the run is
		// located: a ref this command does not resolve is refused before there
		// is anything to cancel, and a refused cancel keeps no log, files no
		// name of its own toward the 50 a command keeps (D1352, D1354).
		rep, sink = newRep()
		// The cancel's own output is kept beside the screen, and the line in
		// flight goes down for the rest of the run: what follows is the
		// progress line a person waits on, and the wait itself is the grace
		// period — minutes, with the runner finalizing behind it (G1).
		out = loggedOut(out, sink)
		step = rep.Step("cancel " + task.ShortRun(ref))
		rep.Pause()
	}
	emit := func(r cancelResult) error {
		r.Project = env.lc.Name
		if step != nil {
			step.Done("")
		}
		return printCancel(out, r, o)
	}
	s := runstore.Open(env.bucket.Bucket, slug, id)
	// A paused run has nothing running to end: it suspended itself on a pull
	// request and the resident orchestrator resumes it, so the act is the
	// pause's own route — the service's mark, which the resume reads and is
	// refused on (PR10, D3197). It is the launcher's own act, and the service
	// holds the caller it verifies to the launcher it recorded for the pause.
	if rec, rerr := absent(s.ReadRecord(ctx)); rerr == nil && rec != nil && rec.Status == runstore.StatusPaused {
		return cancelPausedRun(ctx, o, slug, id, ref, emit)
	}
	l, err := ownerLaunch(ctx, env, s, id)
	if err != nil {
		return err
	}
	if l == nil || l.Execution == "" {
		claim, err := absent(s.ReadClaim(ctx))
		if corruptObject(err) {
			claim, err = nil, nil // no claim a CLI wrote: nobody is launching
		}
		if err != nil {
			return remote(err)
		}
		if err := requestCancel(ctx, s, o.now); err != nil {
			return remote(fmt.Errorf("writing the cancel marker: %w", err))
		}
		if claim == nil || time.Since(claim.At) >= runstore.ClaimTTL {
			return emit(cancelResult{Run: ref, Status: cancelNotLaunched, Marker: true})
		}
		// A launch is in flight. Its launcher re-checks the marker
		// after claiming; if it had already passed that point, wait for its
		// launch.json and cancel the execution like any launched run.
		var released bool
		if l, released, err = awaitLaunch(ctx, env, s, id, o.poll); err != nil {
			return err
		}
		if released {
			// The launcher saw the marker and refused: nothing will launch.
			return emit(cancelResult{Run: ref, Status: cancelNotLaunched, Marker: true})
		}
		if l == nil {
			return emit(cancelResult{Run: ref, Status: cancelLaunching, Marker: true})
		}
	}
	// Another machine's local run is stopped by the marker alone.
	if m, ok := localMachine(env, l.Execution); ok && m != localMachineName() {
		rec, err := absent(s.ReadRecord(ctx))
		if err != nil {
			return remote(err)
		}
		if hasFinalized(rec) {
			return emit(cancelResult{Run: ref, Status: cancelAlreadyFinished})
		}
		if err := requestCancel(ctx, s, o.now); err != nil {
			return remote(fmt.Errorf("writing the cancel marker: %w", err))
		}
		return emit(cancelResult{Run: ref, Status: cancelRequested, Marker: true})
	}
	be := env.backendFor(l.Execution)
	e, err := be.Execution(ctx, l.Execution)
	switch {
	case errors.Is(err, backend.ErrNotFound):
		// Forgotten, or not visible yet. Agree with ls (runview.Join).
		rec, rerr := absent(s.ReadRecord(ctx))
		switch {
		case rerr != nil:
			return remote(rerr)
		case hasFinalized(rec):
			return emit(cancelResult{Run: ref, Status: cancelAlreadyFinished, LockHeld: lockLive(ctx, env, slug, rec.Branch, id, time.Now())})
		case rec == nil && !runview.Lost(l, runTime(id), time.Now()):
			// Launched moments ago: the backend may not list it yet. The
			// marker makes its runner stop at bootstrap.
			if err := requestCancel(ctx, s, o.now); err != nil {
				return remote(fmt.Errorf("writing the cancel marker: %w", err))
			}
			return emit(cancelResult{Run: ref, Status: cancelLaunching, Marker: true})
		}
		held, note := clearStaleLock(ctx, env, s, slug, id, l.Execution)
		if note != "" {
			fmt.Fprint(errOut, note)
		}
		return emit(cancelResult{Run: ref, Status: cancelUnfinalized, LockHeld: held})
	case err != nil:
		return remote(err)
	case e.State.Terminal():
		held, note := clearStaleLock(ctx, env, s, slug, id, l.Execution)
		if note != "" {
			fmt.Fprint(errOut, note)
		}
		return emit(cancelResult{Run: ref, Status: cancelAlreadyFinished, LockHeld: held})
	}

	stopped := true
	if o.now {
		pushedBefore := ""
		if rec, err := absent(s.ReadRecord(ctx)); err == nil && rec != nil {
			pushedBefore = rec.PushedHead
		}
		bare := emit
		emit = func(r cancelResult) error {
			r.notePush(ctx, s, pushedBefore, stopped)
			return bare(r)
		}
	}
	marker := true
	if err := requestCancel(ctx, s, o.now); err != nil {
		if !o.now {
			// Hard-cancelling would skip finalize and its draft PR.
			return remote(fmt.Errorf("writing the cancel marker (the execution is untouched; --now cancels it without a draft PR): %w", err))
		}
		marker = false
	}
	grace := o.grace
	if o.now {
		grace = 0
	} else if floor, what := graceFloor(ctx, s, o); grace < floor {
		if o.graceSet {
			_, _ = fmt.Fprintf(errOut, "note: --grace %s is shorter than %s; waiting %s so the runner can finalize\n", grace, what, floor)
		}
		grace = floor
	}
	if !o.asJSON {
		if o.now {
			_, _ = fmt.Fprintf(out, "cancel requested for %s; cancelling the execution now…\n", task.ShortRun(ref))
		} else {
			_, _ = fmt.Fprintf(out, "cancel requested for %s; waiting up to %s for the runner to finalize a draft PR…\n", task.ShortRun(ref), grace)
		}
	}

	start := time.Now()
	for {
		rec, rerr := s.ReadRecord(ctx)
		if rerr != nil && !errors.Is(rerr, runstore.ErrNotFound) {
			return remote(rerr)
		}
		// writeback runs after finalize: the PR exists.
		if hasFinalized(rec) {
			return emit(finalized(ref, marker, rec))
		}
		e, err := be.Execution(ctx, l.Execution)
		gone := errors.Is(err, backend.ErrNotFound) // a forgotten execution has finished
		if err != nil && !gone {
			return remote(err)
		}
		if gone || e.State.Terminal() {
			res, note := ended(ctx, env, s, slug, id, l.Execution, ref, marker)
			if note != "" {
				fmt.Fprint(errOut, note)
			}
			return emit(res)
		}
		finalizing := rec != nil && rec.Stage == "finalize"
		limit := grace
		if finalizing {
			limit += o.finalizeWait
		}
		if time.Since(start) >= limit {
			if !finalizing {
				break
			}
			// Still finalizing after the extension: leave it to the task timeout.
			return userErr("the run is still finalizing after %s; not cancelling it mid-finalize; check fugaro diagnose %s", limit, task.ShortRun(ref))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(o.poll):
		}
	}
	if err := be.Cancel(ctx, l.Execution); err != nil {
		// Cloud Run refuses to cancel an execution that has just ended
		// (FAILED_PRECONDITION); that is the runner finishing, not a failure.
		if e, eerr := be.Execution(ctx, l.Execution); errors.Is(eerr, backend.ErrNotFound) || (eerr == nil && e.State.Terminal()) {
			res, note := ended(ctx, env, s, slug, id, l.Execution, ref, marker)
			if note != "" {
				fmt.Fprint(errOut, note)
			}
			return emit(res)
		}
		return remote(err)
	}
	if o.now || o.confirmStop {
		stopped = awaitStopped(ctx, be, l.Execution, o.poll)
	}
	// The execution is now terminal (Cancelled): the one case cancel
	// itself puts a run's own execution into, so it clears the branch
	// lock right away rather than leaving a follow-up to wait it out
	// (the hard-cancelled container does not get to write a final record
	// either, so the lock takeover only the backend's word can justify).
	held, note := clearStaleLock(ctx, env, s, slug, id, l.Execution)
	if note != "" {
		fmt.Fprint(errOut, note)
	}
	status := cancelCancelled
	if o.confirmStop && !stopped {
		status = cancelRequested
	}
	return emit(cancelResult{Run: ref, Status: status, Marker: marker, Hard: true, LockHeld: held})
}

// awaitLaunch polls up to claimWait for the launch of a run whose claim is
// held. It returns the launch once launch.json names an execution;
// released when the claim is gone with no launch.json, which means the
// launcher refused (a claim is never deleted after a launch); and neither
// when the wait runs out.
func awaitLaunch(ctx context.Context, env *cloudEnv, s *runstore.Store, id string, poll time.Duration) (l *runstore.Launch, released bool, err error) {
	deadline := time.Now().Add(claimWait)
	for {
		l, err := ownerLaunch(ctx, env, s, id)
		if err != nil || (l != nil && l.Execution != "") {
			return l, false, err
		}
		held, err := env.bucket.Exists(ctx, s.ClaimKey())
		if err != nil {
			return nil, false, remote(err)
		}
		if !held {
			// Read launch.json once more, in case it landed between the reads.
			if l, err := ownerLaunch(ctx, env, s, id); err != nil || (l != nil && l.Execution != "") {
				return l, false, err
			}
			return nil, true, nil
		}
		if !time.Now().Before(deadline) {
			return nil, false, nil
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// runTime is the time in run ID id, or zero.
func runTime(id string) time.Time {
	t, _ := runstore.RunTime(id)
	return t
}

// runnerReaction is how long the runner can take to act on the cancel
// marker before its finalize reserve even starts: one cancel poll (the
// runner's default CancelPoll, 30s) plus the stage's SIGTERM-to-SIGKILL
// grace (procgroup's default, 10s).
const runnerReaction = 30*time.Second + 10*time.Second

// graceFloor is the least grace cancel waits, and what it is: the run's
// finalize reserve (finalizeReserve) plus runnerReaction, so
// finalize gets its whole reserve after the runner notices the marker.
func graceFloor(ctx context.Context, s *runstore.Store, o *cancelOptions) (time.Duration, string) {
	if o.floorSet {
		return o.floor, "--grace-floor"
	}
	reserve, what := finalizeReserve(ctx, s)
	return reserve + runnerReaction, what + " plus " + runnerReaction.String() + " for the runner to notice the cancel"
}

// finalizeReserve is the run's finalize reserve: from its result.json,
// where the runner records it once bootstrap has read the workflow, else
// from this checkout's fugaro.yaml when it is the run's repository, else
// defaultFinalizeReserve.
func finalizeReserve(ctx context.Context, s *runstore.Store) (time.Duration, string) {
	if rec, err := s.ReadRecord(ctx); err == nil {
		if d, ok := rec.FinalizeReserve(); ok {
			return d, "the run's finalize reserve"
		}
	}
	spec, err := s.ReadTask(ctx)
	if err != nil || spec.Workflow == "" {
		return defaultFinalizeReserve, "the default finalize reserve"
	}
	if c := checkoutConfig(ctx, spec.Repo); c != nil {
		if w, ok := c.Workflows[spec.Workflow]; ok && w.Timeouts.FinalizeReserve.Duration > 0 {
			return w.Timeouts.FinalizeReserve.Duration, "workflow " + spec.Workflow + "'s finalize reserve"
		}
	}
	return defaultFinalizeReserve, "the default finalize reserve"
}

// hasFinalized reports whether rec shows the run past the point finalize
// decides its outcome: a final status, or writeback, which runs after
// finalize. This is not the same as "a PR exists": a clean check gate
// (outcome none) finalizes with no PR at all, and a terminal status reached
// before any push (an infra_error or a cancel during bootstrap) never
// opened one either.
func hasFinalized(rec *runstore.Record) bool {
	return rec != nil && (rec.Status != runstore.StatusRunning || rec.Stage == "writeback")
}

// lockLive reports whether run id's branch lock is still live and still
// names it, by the lock's own expiry: cancel does not write locks/ itself
// except through clearStaleLock's proven takeover, so an operator who
// sees this knows the lock frees itself when the next run on the branch
// takes it over (once it expires), or a follow-up clears it the same way
// cancel just tried to.
func lockLive(ctx context.Context, env *cloudEnv, slug, branch, id string, now time.Time) bool {
	if branch == "" {
		return false
	}
	data, _, err := env.bucket.Read(ctx, lock.Key(slug, branch))
	if err != nil {
		return false
	}
	var h lock.Holder
	return json.Unmarshal(data, &h) == nil && h.RunID == id && now.Before(h.ExpiresAt)
}

// clearStaleLock tries to clear run id's branch lock once cancel
// independently confirms, through the backend (executionTerminal, the
// same proof checkBranchLock requires before it ever takes one over),
// that execution has ended: the one way a launcher may act on a lock it
// does not own (lock.Stale, lock.Takeover). held reports whether a live
// lock naming this run is still there afterward (cancelResult.LockHeld);
// note, when non-empty, is the one stderr line cancel prints about it —
// cleared, or, under the 0.7.0 bucket hardening (locks/ is no longer
// launcher-writable), the message naming the gcloud command an operator
// or the sweeper runs instead. When the backend's answer falls short of
// that proof (an ErrNotFound/"forgotten" execution is not positive proof
// it is terminal, only that the backend has lost track of it), held
// reports the lock's own, actual state (lockLive) rather than guessing it
// is clear: cancel is never the one that forges that signal. A
// result.json that can't say the branch (unreadable, corrupt or
// oversized) never fails cancel: held is false, since nothing proves a
// lock is there either, the same fail-closed choice checkBranchLock
// makes; any other read failure does the same.
func clearStaleLock(ctx context.Context, env *cloudEnv, s *runstore.Store, slug, id, execution string) (held bool, note string) {
	rec, err := absent(s.ReadRecord(ctx))
	if err != nil && !corruptObject(err) {
		return false, ""
	}
	branch := ""
	if err == nil && rec != nil {
		branch = rec.Branch
	}
	if branch == "" {
		return false, ""
	}
	holder := lock.Holder{RunID: id, Execution: execution}
	if !lock.Stale(holder, executionTerminal(ctx, env, execution)) {
		// Not confirmed stale (the backend's answer here is weaker than
		// what put cancel on this path in the first place — ErrNotFound,
		// say, which is not positive proof): report the lock truthfully,
		// whatever it is, rather than claiming "not held" on no evidence.
		return lockLive(ctx, env, slug, branch, id, time.Now()), ""
	}
	key := lock.Key(slug, branch)
	gen, err := lock.Takeover(ctx, env.bucket, key, holder)
	switch {
	case err == nil:
		return false, fmt.Sprintf("note: run %s's branch lock has been cleared: its execution ended\n", task.ShortRun(oneLine(id)))
	case isAccessDenied(err):
		return true, lockClearMessage(env, key, gen, id) + "\n"
	default:
		// ErrHolderChanged, or any other failure: best effort, and cancel
		// never fails for it. Report whatever is actually there now.
		return lockLive(ctx, env, slug, branch, id, time.Now()), ""
	}
}

// ended is the result for an execution that has ended or that the backend
// forgot: finalized when result.json (re-read, since the runner writes it
// just before exiting) shows it, else ended-unfinalized, never finalized
// (the PartialError conservative direction). When unfinalized it also
// tries clearStaleLock: the record never reaching a final status is
// exactly the container-killed-mid-stage case (OOM, SIGBUS, cancel --hard,
// a node loss) a follow-up would otherwise wait the lock's own expiry out
// for. note is cancel's one stderr line about the lock, when non-empty.
func ended(ctx context.Context, env *cloudEnv, s *runstore.Store, slug, id, execution, ref string, marker bool) (cancelResult, string) {
	rec, err := absent(s.ReadRecord(ctx))
	if err == nil && hasFinalized(rec) {
		return finalized(ref, marker, rec), ""
	}
	held, note := clearStaleLock(ctx, env, s, slug, id, execution)
	return cancelResult{Run: ref, Status: cancelUnfinalized, Marker: marker, LockHeld: held}, note
}

// finalized is a finalized result, with rec's PR when it names one, and
// NoPR when rec says definitively that none exists: outcome none (a clean
// check gate, or a terminal state reached before any push) or outcome
// artifacts (a mode: artifact run, whose deliverable is in the runs bucket
// and which never opens a pull request).
func finalized(ref string, marker bool, rec *runstore.Record) cancelResult {
	r := cancelResult{Run: ref, Status: cancelFinalized, Marker: marker}
	if rec == nil {
		return r
	}
	if rec.PR != nil {
		r.PR = rec.PR.URL
	}
	r.draft = rec.Outcome == runstore.OutcomeDraft
	r.NoPR = rec.Outcome == runstore.OutcomeNone || rec.Outcome == runstore.OutcomeArtifacts
	return r
}

// printCancel prints r as JSON (--json) or as a line of text.
func printCancel(w io.Writer, r cancelResult, o *cancelOptions) error {
	if o.asJSON {
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", data)
		return err
	}
	var msg string
	// The human lines name the run the way every surface shows it; the JSON
	// above keeps the whole "<slug>/<run-id>" (D1705, F8).
	r.Run, r.PR = task.ShortRun(oneLine(r.Run)), oneLine(r.PR)
	// lockNote, appended where LockHeld may be set, is true whichever of
	// clearStaleLock's outcomes set it: cleared (a separate stderr line
	// already said so) or not (one of them will, in time) are both cases
	// where the lock frees itself, by takeover or by its own expiry.
	lockNote := ""
	if r.LockHeld {
		lockNote = ", but its branch lock is still held; it frees itself (a follow-up's takeover, or its own expiry)"
	}
	switch r.Status {
	case cancelAlreadyFinished:
		msg = fmt.Sprintf("%s has already finished; nothing to cancel%s", r.Run, lockNote)
	case cancelNotLaunched:
		msg = fmt.Sprintf("%s was never launched; marked it cancelled, so fugaro run --retry refuses it", r.Run)
	case cancelLaunching:
		msg = fmt.Sprintf("a launch of %s is in flight; marked it cancelled, so the launch is refused or its runner stops at bootstrap; check fugaro runs ls", r.Run)
	case cancelRequested:
		msg = fmt.Sprintf("marked %s cancelled; it runs on another machine and stops at its next check", r.Run)
	case cancelFinalized:
		switch {
		case r.PR != "" && r.draft:
			msg = fmt.Sprintf("finalized (draft PR %s)", r.PR)
		case r.PR != "":
			msg = fmt.Sprintf("finalized (PR %s)", r.PR)
		case r.NoPR && o.now:
			msg = fmt.Sprintf("%s stopped", r.Run)
		case r.NoPR:
			msg = "finalized; no pull request was needed"
		default:
			msg = fmt.Sprintf("finalized; check fugaro diagnose %s for its PR", r.Run)
		}
	case cancelUnfinalized:
		msg = fmt.Sprintf("the run ended without finalizing; check fugaro diagnose %s%s", r.Run, lockNote)
	case cancelPauseCancelled:
		msg = fmt.Sprintf("cancelled the pause of %s; the run will not be resumed", r.Run)
	default:
		lead := "grace period over; cancelled the execution."
		if o.now {
			lead = "cancelled the execution."
		}
		msg = fmt.Sprintf("%s The run may not have a draft PR; check fugaro diagnose %s%s", lead, r.Run, lockNote)
	}
	branch := cmp.Or(oneLine(r.branch), "its branch")
	switch {
	case r.PushedHead != "" && r.PushUnknown:
		msg += fmt.Sprintf("\nwarning: the run was pushing %s when it stopped; check %s", shortSHA(oneLine(r.PushedHead)), branch)
	case r.PushedHead != "":
		msg += fmt.Sprintf("\nwarning: the run still pushed %s to %s", shortSHA(oneLine(r.PushedHead)), branch)
	case r.PushUnknown:
		msg += fmt.Sprintf("\nwarning: the run may still have pushed; check %s", branch)
	}
	_, err := fmt.Fprintln(w, msg)
	return err
}

// cancelPauseTimeout bounds one call to the pause's route. The route reads one
// record, writes one and patches one node.
const cancelPauseTimeout = 30 * time.Second

// maxPauseCancelAnswerBytes is the most of a refusal this command reads: the
// service's own typed body is small, and an answer larger than this is not one.
const maxPauseCancelAnswerBytes = 8 << 10

// cancelPausedRun ends a paused run's chain: it asks the installation's
// credentials service to mark the pause cancelled, which is the mark the resume
// grant reads and is refused on (contract-pause, PR10). Nothing of the run's is
// running, so this command writes no marker and cancels no execution: what ends
// the pause is the service's own mark, and the node it writes beside it is the
// gate the resident orchestrator's tick reads.
func cancelPausedRun(ctx context.Context, o *cancelOptions, slug, id, ref string, emit func(cancelResult) error) error {
	serviceURL, err := cancelPauseServiceURL(ctx, o.cloud)
	if err != nil {
		return err
	}
	if err := cancelPauseDo(ctx, serviceURL, credsvc.PauseCancelRequest{Slug: slug, Run: id}); err != nil {
		return err
	}
	return emit(cancelResult{Run: ref, Status: cancelPauseCancelled})
}

// pauseRoute is one of the pause contract's two launcher routes (the cancel,
// PR10, and the launcher's own pause request, PR22). The two differ in three
// things a person reads and in nothing else, which is why the call below is
// one function: the path, the name its refusal calls the route by, and the
// gerund phrase the person mint's own refusal sentence reads "…" with.
type pauseRoute struct {
	path  string
	route string
	what  string
}

// pauseCancelRoute is the pause's cancel: the launcher's own act that ends a
// paused run's chain and stops the orchestrator resuming it (D3197).
var pauseCancelRoute = pauseRoute{
	path:  credsvc.PauseCancelPath,
	route: "pause cancel",
	what:  "the pause of your run is cancelled",
}

// cancelPauseOver is the call the route PR10 declares makes.
func cancelPauseOver(ctx context.Context, serviceURL string, req credsvc.PauseCancelRequest) error {
	return pauseRouteOver(ctx, serviceURL, pauseCancelRoute, req)
}

// pauseRouteOver is the call both of the pause contract's launcher routes make:
// the caller's own Google ID token as the bearer, and a body the service reads
// strictly. The answer carries no member on either — the mark and the record are
// the service's own — so a 200 is the whole of what is read back.
//
// Nothing here can put a credential into a sentence: the token is never
// formatted into one, the body is a repository and a run, and a refusal is read
// for its status and its shape alone.
func pauseRouteOver(ctx context.Context, serviceURL string, route pauseRoute, req any) error {
	if err := checkCancelPauseServiceURL(serviceURL); err != nil {
		return err
	}
	identity, err := personIdentity(ctx, serviceURL, route.what)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return errors.New("the " + route.route + "'s request could not be built")
	}
	resp, err := personMintDo(ctx, identity, func(ctx context.Context, token string) (*http.Response, error) {
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(serviceURL, "/")+route.path, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("the " + route.route + "'s request could not be built")
		}
		hreq.Header.Set("Content-Type", "application/json")
		hreq.Header.Set("Accept", "application/json")
		hreq.Header.Set("Authorization", "Bearer "+token)
		// A front end replaces Authorization; the person's own token also travels here.
		hreq.Header.Set(credsvc.HeaderPersonIdentity, token)
		return cancelPauseClient().Do(hreq)
	})
	if err != nil {
		return errors.New("the installation's credentials service could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return pauseRouteRefusal(resp, route)
	}
	return nil
}

// pauseRouteRefusal turns a non-200 answer into this CLI's refusal, the
// designation's shape: the service's own typed body is what the person reads,
// and its sentences name the field and never a value.
func pauseRouteRefusal(resp *http.Response, route pauseRoute) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxPauseCancelAnswerBytes))
	if e, err := credsvc.ReadWireError(resp.StatusCode, data); err == nil {
		msg := fmt.Sprintf("the installation's credentials service refused this call (%s, %d)", pluginwire.Printable(e.Error), resp.StatusCode)
		if e.Message != "" {
			msg += ": " + oneLine(e.Message)
		}
		if resp.StatusCode >= http.StatusInternalServerError {
			return remote(errors.New(msg))
		}
		return userErr("%s", msg)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return userErr("the credentials service lacks the %s route (%d): it ships with `fugaro update`, the whole upgrade; run it and retry", route.route, resp.StatusCode)
	}
	return remote(fmt.Errorf("the installation's credentials service refused this call (%d) and its answer is not one this release reads", resp.StatusCode))
}

// cancelPauseClient is the client the call is made with: it never follows a
// redirect, because the request carries the person's own Google ID token and a
// followed 307 or 308 would carry it to whatever host the Location named, it
// keeps no cookie jar, and it does not wait on an answer forever.
func cancelPauseClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableCompression = true
	return &http.Client{
		Transport:     t,
		Timeout:       cancelPauseTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// checkCancelPauseServiceURL refuses an address this command will not send the
// person's own Google ID token to: the token is a bearer credential, and over
// plain http it would travel in cleartext. The rule is the intake's
// (checkIntakeServiceURL), which is the designation's (checkDesignateServiceURL).
func checkCancelPauseServiceURL(raw string) error {
	if err := checkIntakeServiceURL(raw); err != nil {
		return userErr("credentials_service.url in this installation's local config is not an address this command presents your Google ID token to: it must be the https URL Cloud Run serves the service on, with no path, query or fragment")
	}
	return nil
}

// cancelPauseServiceURL is the address the cancel's route is reached at.
func cancelPauseServiceURL(ctx context.Context, o cloudOptions) (string, error) {
	return pauseRouteServiceURL(ctx, o, "cancelled")
}

// pauseRouteServiceURL answers the installation's credentials service address
// from the selected project's own config file, the read the designation makes
// and for the same reason: the address is where a person's own Google ID token
// goes. A selection that fell back to the published shared config is not
// refused for it — selectProject fences the address instead
// (verifyInstallationServiceAddress, service_fence.go) — and `verb` —
// "cancelled", "paused" — is what did not happen when there is no address to
// reach at all.
func pauseRouteServiceURL(ctx context.Context, o cloudOptions, verb string) (string, error) {
	_, lc, err := selectProject(ctx, o)
	if err != nil {
		return "", err
	}
	raw := configuredCredentialsServiceURL(lc)
	if raw == "" {
		return "", userErr("no credentials service in the local config, so nothing can be %s: it ships with `fugaro update`, the whole upgrade; run it and retry", verb)
	}
	return raw, nil
}
