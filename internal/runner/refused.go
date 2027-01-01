package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// workSaveTimeout bounds saving the bundle of a run's work. It runs on a
// context of its own: finalize's may be nearly spent, and this is the only
// copy of the work.
const workSaveTimeout = 2 * time.Minute

// workFile is the bundle's name in the run's prefix.
const workFile = "work.bundle"

// workBase is the revision the run's own changes start after: the commit
// the run was cut from, so nothing a person put on the branch earlier is
// the run's. For a follow-up that is the pull request's head when it
// started; for a first run it is the task's ref as bootstrap read it right
// after the checkout — NOT the base branch, which is another branch
// whenever the run was started from one (--ref console with base_branch
// main): measured against main, a run cut from console looks like it
// added every workflow file console already carried, and the push was
// refused for files the run never touched.
//
// A full commit SHA, never a ref name: the agent controls the checkout
// while a stage runs and could repoint origin/<base> at will
// (checkpoint.go's C6a), and the SHA was read before the agent ever ran.
//
// The base branch stays the fallback for the one case that has no start
// commit — a start that could not be resolved at bootstrap (startErr),
// which is also the case checkpoints are off for.
func (r *run) workBase() string {
	if r.follow != nil {
		return r.follow.startSHA
	}
	if r.startSHA != "" {
		return r.startSHA
	}
	return r.baseRef()
}

// baseRef is the base branch as the checkout sees it: the bound a run
// without a start commit falls back to (workBase).
func (r *run) baseRef() string {
	return "origin/" + r.cfg.Git.BaseBranch
}

// runCommits counts the commits the run made itself: those after the commit
// it was cut from and on neither of the bases the run works from, whose own
// commits are theirs even when the agent merged or rebased them in
// (guardBounds). For a first run with no start commit (startErr) the
// configuration's base branch is all there is to measure against, as
// before.
func (r *run) runCommits(ctx context.Context) (int, error) {
	since, except, _ := r.guardBounds(ctx)
	return r.repo.CommitsAhead(ctx, since, except...)
}

// guardBounds are the two revisions the run's own work is read between: the
// commit the run was cut from (workBase), and the bases the run works from,
// whose own commits are theirs even when the agent merged or rebased them
// in.
//
// There are two of those, and each is the only one that leaves out its own
// commits:
//
//   - the base the review stage diffs against (diffbase.go, diffBase) — the
//     ref a first run was cut from, the branch a follow-up's pull request
//     targets now. A run cut from integration that merged integration in
//     while it worked was refused for the workflow file integration's own
//     commit added, a change the review stage (which diffs
//     origin/integration) never sees (diffbase_matrix_test.go, cell (d)).
//   - the configuration's base branch (git.base_branch) — the branch the
//     run's pull request is opened against, and the one a run started from
//     another ref is most often told to keep up with. With only the first
//     subtracted, a run cut from integration that merged main in was refused
//     for the workflow file main's own commit added, the mirror image of the
//     case above (diffbase_matrix_test.go, cell (e)).
//
// Each base is read from the remote, as a commit SHA, at the moment of the
// check — never the checkout's origin/<base>, which the agent's own git can
// repoint (at the run's own tip, say, which would subtract every commit the
// run made and pass any workflow change). They can only ever make the list
// shorter, so a base the remote cannot name is left out here, and a base
// whose commit the checkout lacks is left out by the reader itself
// (gitops.ReadableBounds, one bound at a time): the bounds that do resolve
// still leave out their own commits, so one unreadable base cannot blame the
// run for a workflow file another base merged in — the false refusal that
// dropping every bound together would give. For a start that has no start
// commit (startErr: workBase falls back to the base branch) there is only
// the one bound. unread says origin did not answer for one of them, so what is
// left may hold a base's own commits.
func (r *run) guardBounds(ctx context.Context) (since string, except []string, unread bool) {
	since = r.workBase()
	if since == r.baseRef() {
		return since, nil, false
	}
	ctx = shareOriginTime(ctx)
	for _, base := range r.workBases() {
		var tip string
		err := r.originRead(ctx, func(ctx context.Context, repo *gitops.Repo) (err error) {
			tip, err = repo.RemoteTip(ctx, base)
			return err
		})
		if err != nil || !gitops.IsFullSHA(tip) {
			if err != nil {
				unread = true
				r.d.Log.Warn("reading a base branch on origin failed; that base's own commits are not subtracted, so the run's work is measured against the bases that could be read", "base", base, "err", r.redact(err.Error()))
			}
			continue
		}
		except = append(except, tip)
	}
	// A first run whose review range was narrowed to its own commits
	// (diffbase.go, narrowReviewRange) leaves out what that range leaves
	// out: the commits before the first of its own, which another branch's
	// were. The guard then measures the run's work over the range its
	// reviewer was handed. The commit is checked again here, against
	// origin's own branches as origin names them now: it is subtracted only
	// while one of them holds it, so a commit only the agent's checkout
	// calls "on origin" can never take the run's own commits out of the
	// guard.
	if nb := r.narrowed(); nb != "" {
		held, err := r.onOrigin(ctx, nb)
		if held {
			except = append(except, nb)
		}
		unread = unread || err != nil
	}
	// In a partial clone this fetches a tip the checkout lacks.
	if len(except) > 0 && r.originRead(ctx, func(ctx context.Context, repo *gitops.Repo) error {
		except = repo.ReadableBounds(ctx, except)
		return ctx.Err()
	}) != nil {
		unread = true
	}
	return since, except, unread
}

// originReadTime bounds the reads of origin's branches that share a limit; a
// silent host must leave the push and the saving of the work their time.
const originReadTime = time.Minute

type originTimeKey struct{}

// shareOriginTime gives every originRead under ctx one limit together: at most
// half of what ctx has left.
func shareOriginTime(ctx context.Context) context.Context {
	if ctx.Value(originTimeKey{}) != nil {
		return ctx
	}
	left := originReadTime
	if end, ok := ctx.Deadline(); ok {
		left = min(left, time.Until(end)/2)
	}
	return context.WithValue(ctx, originTimeKey{}, &left)
}

// giveUpOnOrigin makes every later originRead under ctx fail at once.
func giveUpOnOrigin(ctx context.Context) { *ctx.Value(originTimeKey{}).(*time.Duration) = 0 }

// originRead runs read on what the limit of ctx has left. A host that does not
// answer in time is not asked again.
func (r *run) originRead(ctx context.Context, read func(context.Context, *gitops.Repo) error) error {
	ctx = shareOriginTime(ctx)
	left := ctx.Value(originTimeKey{}).(*time.Duration)
	began := time.Now()
	rctx, cancel := r.hurried(ctx, *left, settleTimeout)
	defer cancel()
	repo := *r.repo
	repo.WaitDelay = readWaitDelay
	err := read(rctx, &repo)
	*left -= time.Since(began)
	if rctx.Err() != nil {
		*left = 0
	}
	return err
}

// hurried is ctx for at most d, and for stopped once the container is being
// stopped.
func (r *run) hurried(ctx context.Context, d, stopped time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, d)
	if r.runCtx == nil {
		return ctx, cancel
	}
	unhook := context.AfterFunc(r.runCtx, func() {
		if r.stopped() {
			time.AfterFunc(stopped, cancel)
		}
	})
	return ctx, func() { unhook(); cancel() }
}

// stopped reports whether the container is being stopped, which leaves it about
// 10 seconds. A plain cancel leaves the run its whole finalize reserve.
func (r *run) stopped() bool {
	return r.runCtx != nil && r.runCtx.Err() != nil && !errors.Is(context.Cause(r.runCtx), ErrCancelled)
}

// silentAtStop is an error when the container is being stopped and origin did
// not answer: a push would use up the seconds that can still save the work.
func (r *run) silentAtStop(ctx context.Context) error {
	ctx = shareOriginTime(ctx)
	if left := ctx.Value(originTimeKey{}).(*time.Duration); *left > 0 || !r.stopped() {
		return nil
	}
	return errors.New("not pushed: the container was stopped and origin did not answer")
}

// stoppedPushTime is a push's limit once the container is being stopped: its
// settling and the run's ending have to fit in the 10 seconds too.
const stoppedPushTime = 5 * time.Second

// pushTime is how much of ctx a finalize gives its push, leaving the rest to
// save the work of one that fails.
func pushTime(ctx context.Context) time.Duration {
	end, ok := ctx.Deadline()
	if !ok {
		return pushTimeout
	}
	left := time.Until(end)
	return left - min(30*time.Second, left/4)
}

// pushFinal is finalize's push, of sha by do. ctx has shareOriginTime's limit.
func (r *run) pushFinal(ctx context.Context, sha string, do func(context.Context) error) error {
	hctx := gitops.ShareHistoryLimit(ctx) // the push's alone: saving the work has its own
	if err := r.workflowGuard(hctx, sha); err != nil {
		return err
	}
	if err := r.silentAtStop(ctx); err != nil {
		return err
	}
	pctx, cancel := r.hurried(hctx, pushTime(hctx), stoppedPushTime)
	defer cancel()
	defer func(d time.Duration) { r.repo.WaitDelay = d }(r.repo.WaitDelay)
	r.repo.WaitDelay = readWaitDelay
	return r.push(pctx, sha, func() error { return do(pctx) })
}

// saveUnpushed is err, of a finalize that ended with no ending of its own, with
// where the work it did not push is saved. The ending is on the record first: a
// container being stopped may not live to the end of the save.
func (r *run) saveUnpushed(ctx context.Context, err error) error {
	if r.rec.Status != runstore.StatusRunning || r.repo == nil || r.shadow || r.artifact || r.review || r.evaluate {
		return err
	}
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	head, herr := r.repo.HeadSHA(hctx)
	if herr != nil || head == r.workBase() || head == r.rec.PushedHead {
		return err
	}
	r.recordEnd(runstore.StatusInfraError, runstore.OutcomeNone, endClassOf(err), err.Error())
	r.save(ctx)
	err = r.withSavedWork(ctx, err)
	r.recordEnd(runstore.StatusInfraError, runstore.OutcomeNone, endClassOf(err), err.Error())
	return err
}

// withSavedWork is err with what savedWork answers.
func (r *run) withSavedWork(ctx context.Context, err error) error {
	return fmt.Errorf("%w (%s)", err, r.savedWork(ctx, err))
}

// savedWork saves the work a push that failed with err left behind, and says
// where it is.
func (r *run) savedWork(ctx context.Context, err error) string {
	var kind gitops.RejectKind
	if rej := (*gitops.PushRejected)(nil); errors.As(err, &rej) {
		kind = rej.Kind
	}
	saved := r.saveWork(ctx, kind)
	if errors.Is(err, gitops.ErrLFSUpload) {
		saved += "; its LFS files are lost"
	}
	return saved
}

// workBases are the branches the run's own work is read against, in the order
// it is read: what the run's diff is measured against (diffBase), then the
// branch its configuration came from (git.base_branch). They are the same
// branch for most runs, and each is named once, here, so that a reader of the
// run's own work can neither subtract one twice nor leave one out.
// guardBounds states why there are two and what each leaves out.
func (r *run) workBases() []string {
	var bases []string
	seen := make(map[string]bool, 2)
	for _, base := range []string{r.diffBase(), r.cfg.Git.BaseBranch} {
		if base == "" || seen[base] {
			continue
		}
		seen[base] = true
		bases = append(bases, base)
	}
	return bases
}

// onOrigin reports whether commit is held by a branch on origin other than
// the run's own, read from origin now (gitops.OriginHeads), in one more
// process whatever the branch count (gitops.HeldBy). Anything that cannot
// be read is a "no", logged: the guard then subtracts less, which is today's
// stricter comparison. The error says origin's branches could not be read.
func (r *run) onOrigin(ctx context.Context, commit string) (bool, error) {
	var heads []string
	if err := r.originRead(ctx, func(ctx context.Context, repo *gitops.Repo) (err error) {
		heads, err = repo.OriginHeads(ctx, r.rec.Branch)
		return err
	}); err != nil {
		r.d.Log.Warn("reading origin's branches failed; the run's own range is not subtracted from the guard", "err", r.redact(err.Error()))
		return false, err
	}
	held, err := r.repo.HeldBy(ctx, commit, heads)
	if err != nil {
		r.d.Log.Warn("checking origin's branches for the commit the run's own range starts after failed; it is not subtracted from the guard", "narrowed", commit, "err", r.redact(err.Error()))
		return false, nil
	}
	if !held {
		r.d.Log.Warn("no branch on origin holds the commit the run's own range starts after; it is not subtracted from the guard", "narrowed", commit)
	}
	return held, nil
}

// workflowGuard returns the refusal GitHub is certain to give, without the
// network call: with the github provider, a run whose own commits change
// files under .github/workflows/ can't be pushed, because Fugaro's App
// never has the `workflows` permission (a run able to edit CI could change
// the merge gates or reach secrets). What is the run's own is read between
// both bounds (gitops.WorkflowFilesExcept): the commit it was cut from,
// which is a base branch only when the run started from it, and the bases
// the run works from (the one its diffs are measured against and the one
// its configuration came from), whose own commits a merged or rebased-in
// base brought. sha is the commit about to be pushed, never HEAD, which can
// have moved. nil when the push may go ahead, or when git can't read the run's
// own commits (the push then decides). A change that may be a base's, as origin
// did not answer for it, is a plain error: not pushed, and not called the run's.
func (r *run) workflowGuard(ctx context.Context, sha string) error {
	if r.providerKind != gitprov.KindGitHub {
		return nil
	}
	ctx = gitops.OwnHistoryLimit(ctx) // a host that stalls here leaves the push its own
	since, except, unread := r.guardBounds(ctx)
	files, err := r.repo.WorkflowFilesExcept(ctx, since, sha, except...)
	return r.workflowRefusal(files, unread, err)
}

// workflowGuardAt is workflowGuard for the exact commit a checkpoint is
// about to push, over the exact range it is about to add (since..until,
// since being checkpointSince and until the sha just read): the same
// GitHub-only guard over the same two bounds, so a checkpoint is refused
// exactly when the push it makes would be. It is kept apart from
// workflowGuard because gitops.WorkflowFilesInExcept refuses a since that is
// neither a full commit SHA nor a plain ref name, and workflowGuard's can be
// a base branch of any name.
func (r *run) workflowGuardAt(ctx context.Context, since, until string) error {
	if r.providerKind != gitprov.KindGitHub {
		return nil
	}
	ctx = gitops.OwnHistoryLimit(ctx) // as workflowGuard's
	_, except, unread := r.guardBounds(ctx)
	files, err := r.repo.WorkflowFilesInExcept(ctx, since, until, except...)
	return r.workflowRefusal(files, unread, err)
}

// workflowRefusal is the refusal files is worth. A range that cannot be read is
// logged and left to the push, which is what the guard always did when git could
// not tell.
func (r *run) workflowRefusal(files []string, unread bool, err error) error {
	unread = unread || errors.Is(err, gitops.ErrBaseUnread)
	if len(files) > 0 && unread {
		r.d.Log.Warn("a base branch could not be read, so nobody can tell whose workflow change this is; nothing is pushed", "files", r.redact(strings.Join(files, ", ")), "err", r.redactErr(err))
		return errors.New("a base branch could not be read to tell whose change to " + inlineText(r.redact(files[0])) + " this is")
	}
	if err != nil {
		r.d.Log.Warn("checking the commits for workflow files failed; pushing anyway", "err", r.redact(err.Error()))
		return nil
	}
	if len(files) == 0 {
		return nil
	}
	return &gitops.PushRejected{Kind: gitops.RejectWorkflows, Files: files}
}

// asRefusal returns the permanent refusal err reports, only for the github
// provider: the classification reads GitHub's messages, and another host's
// failure keeps its plain error.
func (r *run) asRefusal(err error) *gitops.PushRejected {
	if r.providerKind != gitprov.KindGitHub {
		return nil
	}
	var rej *gitops.PushRejected
	if errors.As(err, &rej) {
		return rej
	}
	return nil
}

// refusalText is the one-line reason a refusal gets, without the work's
// whereabouts. File names come from the agent's commits, so they are made
// safe for one line of Markdown (no mention, marker or backtick), and redacted
// before that: an escaped secret no longer matches.
func (r *run) refusalText(rej *gitops.PushRejected) string {
	const prefix = "GitHub refused the push: "
	switch rej.Kind {
	case gitops.RejectForeignTip:
		return "the run branch has a commit pushed outside Fugaro, so it was not overwritten"
	case gitops.RejectWorkflows:
		what := "this run changed workflow files"
		if len(rej.Files) > 0 {
			names := make([]string, 0, 3)
			for _, f := range rej.Files[:min(len(rej.Files), 3)] {
				names = append(names, inlineText(r.redact(f)))
			}
			what = "this run changed " + strings.Join(names, ", ")
			if n := len(rej.Files) - 3; n > 0 {
				what += fmt.Sprintf(" and %d more", n)
			}
		}
		return prefix + what + " and Fugaro never has permission to change workflow files; a person must make that change"
	case gitops.RejectLargeFile:
		return prefix + "the run added a file over GitHub's file size limit"
	case gitops.RejectProtectedBranch:
		return prefix + "the branch is protected"
	case gitops.RejectSecretScanning:
		return prefix + "push protection found what looks like a secret in the run's commits"
	case gitops.RejectRepoRules:
		return prefix + "a repository rule rejected the push (see the repository's rulesets, for example signed commits or linear history)"
	}
	return prefix + "the host refused it for a reason retrying won't change"
}

// saveWork stores a git bundle of the run's commits (those after workBase)
// under the run's own prefix, so a push that can never succeed doesn't
// lose them with the container. It returns what to tell the reader.
//
// A bundle holds every object of those commits, so what is checked is every
// commit's message and patch, not the net diff: nothing is saved when a
// value the run redacts everywhere else is in any of them, when GitHub's
// own secret scanning refused the push (it found something the redactor
// doesn't know), or when a binary change can't be scanned. The bundle never
// includes the checkout's config, credentials or untracked files.
func (r *run) saveWork(ctx context.Context, kind gitops.RejectKind) string {
	if kind == gitops.RejectSecretScanning {
		return "the work was not saved because GitHub found what looks like a secret in it; it is lost with the container"
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workSaveTimeout)
	defer cancel()
	since := r.workBase()
	scan, name, err := r.scanForSecrets(wctx, since, "")
	switch {
	case err != nil:
		r.d.Log.Warn("scanning the work failed", "err", r.redact(err.Error()))
		return "the work was not saved because it could not be checked for secrets"
	case scan.Hit:
		return "the work was not saved because its commits hold " + heldValue(name, "a secret value") + "; it is lost with the container"
	case scan.TooLarge:
		return "the work was not saved because its commits are too large to check for secrets; it is lost with the container"
	case scan.Unscannable:
		return "the work was not saved because it changes binary files, which can't be checked for secrets; it is lost with the container"
	}
	bundle, err := r.repo.Bundle(wctx, since)
	switch {
	case errors.Is(err, gitops.ErrBundleTooLarge):
		return "the work is too large to save and is lost with the container"
	case err != nil:
		r.d.Log.Warn("bundling the work failed", "err", r.redact(err.Error()))
		return "the work could not be saved"
	}
	if err := r.d.Store.PutFile(wctx, workFile, bundle, "application/octet-stream"); err != nil {
		r.d.Log.Warn("storing the work bundle failed", "err", r.redact(err.Error()))
		return "the work could not be saved"
	}
	return fmt.Sprintf("the work is saved at %s%s in the runs bucket; download it and run: git fetch %s HEAD (in a clone)", r.d.Store.Prefix(), workFile, workFile)
}

// endRefused records a run whose push the host will never accept, or a first
// run's over a tip Fugaro did not push, and
// returns the error finalize ends with, so the run exits non-zero and the
// job shows failed, as a failed push always did. The status is the one a
// failed push always had, infra_error with outcome none, whatever a halt
// or cancel recorded (the record keeps the halt); only the reason is new,
// and the work is saved. The class is branch_moved and not infra_error: the
// status says which machinery stopped the run, the class says which family
// the cause is in, and a push the host will never accept is the branch or the
// pull request changing under the run — the case §3 of the design names this
// call as. A class beside that status is not a second opinion about it. prNumber, when not 0, is a pull request that
// exists: while it is open it gets a note, and a first run's draft its
// "Stopped" section.
func (r *run) endRefused(ctx context.Context, rej *gitops.PushRejected, prNumber int, records []verify.Record) error {
	reason := r.redact(r.refusalText(rej) + " (" + r.saveWork(ctx, rej.Kind) + ")")
	r.recordEnd(runstore.StatusInfraError, runstore.OutcomeNone, failure.BranchMoved, reason)
	r.d.Log.Warn("the push was refused", "reason", reason)
	r.storeEnded(ctx, records)
	if prNumber != 0 && !r.shadow && r.giveUpNoteAllowed(ctx) {
		pr := gitprov.PR{Number: prNumber}
		if r.rec.PR != nil && r.rec.PR.Number == prNumber {
			pr.URL = r.rec.PR.URL
		}
		note := "**Fugaro:** " + reason + ". Nothing more was pushed.\n" + gitprov.ReportMarker(r.rec.RunID) + "\n"
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveUpCommentTimeout)
		defer cancel()
		if err := r.provider.Comment(cctx, pr, note); err != nil {
			r.d.Log.Warn("posting the note about the refused push failed", "err", r.redact(err.Error()))
		}
		if r.follow == nil {
			// The early draft still says it is running.
			stopped := "**Stopped:** " + inlineText(reason)
			if err := r.settleText(ctx, prNumber, r.sectionLines(stopped, r.updated("stopped"))); err != nil {
				r.d.Log.Warn("updating the pull request status failed", "err", r.redact(err.Error()))
			}
		}
	}
	return errors.New(reason)
}
