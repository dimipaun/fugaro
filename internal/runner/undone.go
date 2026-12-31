package runner

// The check before the push (docs/persons-commits, R5, R6, R8 and R10): no run
// takes back what a person committed unless a person's own words asked for it.
// Every doubt refuses the push.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// errUndone is a push refused because it would undo a person's commit, or
// because nobody could tell whether it does. Its text is the run's reason.
var errUndone = errors.New("a person's commit would be undone")

// Tests replace the two reads.
var (
	undone       = (*gitops.Repo).UndoneSince
	worktreeTree = (*gitops.Repo).WorktreeTree
)

// maxUndoneReason is the longest line a person reads, less the note's prefix
// and full stop.
const maxUndoneReason = 140 - len(notePrefix) - 1

const notePrefix = "**Fugaro:** "

// implementedTree is what the implement stage left: the working tree, and the
// people's commits it took off the branch, wholly or in part.
type implementedTree struct {
	tree   string
	lost   []string
	partly []gitops.UndoneChange
}

// noteImplemented reads what the implement stage left, which is what a person's
// own words may have asked for; what a later stage undoes is not. The mark that
// says so is read at the push. A read that fails allows nothing.
func (r *run) noteImplemented(ctx context.Context) {
	if r.follow == nil || r.rebase || len(r.follow.personCommits) == 0 {
		return
	}
	// The stage may have ended because its context did.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pushTimeout)
	defer cancel()
	r.follow.implemented = nil
	left := &implementedTree{}
	var head string
	var err error
	if left.tree, err = worktreeTree(r.repo, ctx); err == nil {
		if head, err = r.repo.HeadSHA(ctx); err == nil {
			_, left.lost, left.partly, err = r.rewritten(ctx, head)
		}
	}
	if err != nil {
		r.d.Log.Warn("what the implement stage left could not be read; it may undo no commit a person made", "err", r.redact(err.Error()))
		return
	}
	r.follow.implemented = left
}

// rewritten is carriedPersonCommits for a sha that does not descend from the
// commit the run started on, and nothing for one that does. partly are the
// changes a kept commit lost.
func (r *run) rewritten(ctx context.Context, sha string) (kept, lost []string, partly []gitops.UndoneChange, err error) {
	if on, err := r.repo.IsAncestor(ctx, r.follow.startSHA, sha); err != nil || on {
		return nil, nil, nil, err
	}
	kept, lost, names, err := r.carriedPersonCommits(ctx, sha)
	if err != nil {
		return nil, nil, nil, err
	}
	partly, err = r.repo.PartlyLost(ctx, names, r.follow.startSHA, sha)
	return kept, lost, partly, err
}

// checkPersonCommits refuses a push of sha that undoes a person's commit, with
// errUndone. When it does not, kept are the names a rewrite gave their commits,
// and dropped says the implement stage took one off the branch, as asked.
func (r *run) checkPersonCommits(ctx context.Context, sha string) (kept []string, dropped bool, err error) {
	if r.follow == nil || len(r.follow.personCommits) == 0 {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	refuse := func(err error) ([]string, bool, error) {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, false, err // the run is being stopped, which has its own ending
		}
		r.d.Log.Warn("the check for people's commits could not run; nothing is pushed", "err", r.redact(err.Error()))
		cause := err.Error()
		if ctx.Err() != nil {
			cause = "it ran out of time"
		}
		return nil, false, redactedErr{err: errUndone, text: clippedInlineText(
			r.redact("people's commits could not be checked, so nothing was pushed: "+cause), maxUndoneReason)}
	}
	allowed, asked := r.follow.startSHA, r.personAsked(ctx)
	if asked {
		allowed = r.follow.implemented.tree
	}
	changes, err := undone(r.repo, ctx, r.follow.personCommits, r.follow.startSHA, allowed, sha)
	if err != nil {
		return refuse(err)
	}
	// What a merge of the base took away, no run did.
	for _, base := range r.workBases() {
		if !slices.ContainsFunc(changes, func(c gitops.UndoneChange) bool { return c.Gone }) {
			break
		}
		tip, err := r.freshBase(ctx, base)
		if err != nil {
			return refuse(err)
		}
		removed, err := r.repo.RemovedOn(ctx, tip, r.follow.startSHA, sha)
		if err != nil {
			return refuse(err)
		}
		changes = slices.DeleteFunc(changes, func(c gitops.UndoneChange) bool { return c.Gone && removed[c.Path] })
	}
	if len(changes) > 0 {
		r.d.Log.Warn("the run undid a person's commits; nothing is pushed", "changes", r.redact(fmt.Sprint(changes)))
		return nil, false, r.undoneRefusal("undid", changes[0].Commit, changes[0].Path, asked)
	}
	kept, lost, partly, err := r.rewritten(ctx, sha)
	if err != nil {
		return refuse(err)
	}
	for _, base := range r.workBases() {
		if len(lost) == 0 {
			break
		}
		tip, err := r.freshBase(ctx, base)
		if err != nil {
			return refuse(err)
		}
		if lost, err = r.repo.NotOn(ctx, lost, tip, r.follow.startSHA); err != nil {
			return refuse(err)
		}
	}
	for _, sha := range lost {
		if !asked || !slices.Contains(r.follow.implemented.lost, sha) {
			return nil, false, r.undoneRefusal("dropped", sha, "", asked)
		}
	}
	for _, c := range partly {
		if !asked || !slices.Contains(r.follow.implemented.partly, c) {
			return nil, false, r.undoneRefusal("dropped part of", c.Commit, c.Path, asked)
		}
	}
	return kept, len(lost) > 0, nil
}

// freshBase fetches base and returns its tip: the checkout's own name for it is
// the agent's to move.
func (r *run) freshBase(ctx context.Context, base string) (string, error) {
	if err := r.repo.FetchBase(ctx, base); err != nil {
		return "", err
	}
	return r.repo.CommitOf(ctx, "refs/remotes/origin/"+base)
}

// personAsked reports whether a person's own words started this run, so what
// its implement stage undid stands. launch.json is written after the execution
// starts, which is why it is read this late.
func (r *run) personAsked(ctx context.Context) bool {
	if r.follow.implemented == nil {
		return false
	}
	l, err := r.d.Store.ReadLaunch(ctx)
	if err != nil {
		r.d.Log.Warn("launch.json is unreadable; the run may undo no commit a person made", "err", r.redact(err.Error()))
		return false
	}
	return l.PersonInstructed
}

// undoneRefusal is errUndone in one line that fits maxUndoneReason: the way to
// allow it goes first, then the end of the path. A run that had the allowance
// is not told of it.
func (r *run) undoneRefusal(did, commit, path string, asked bool) error {
	text := func(path, hint string) string {
		if path != "" {
			path = " (" + path + ")"
		}
		return fmt.Sprintf("the run %s a person's commit %s%s, so nothing was pushed%s", did, shortSHA(commit), path, hint)
	}
	// The path is redacted and made safe for Markdown before it is measured.
	path = clippedInlineText(r.redact(path), maxUndoneReason)
	reason := text(path, "; to allow it, launch with your own text")
	if asked || utf8.RuneCountInString(reason) > maxUndoneReason {
		reason = text(path, "")
	}
	if over := utf8.RuneCountInString(reason) - maxUndoneReason; over > 0 {
		reason = text(clipRunes(path, utf8.RuneCountInString(path)-over), "")
	}
	return redactedErr{err: errUndone, text: reason}
}

// endUndone ends a run whose push checkPersonCommits refused: the work is
// saved, and the pull request keeps its state and gets one note. A halt or a
// cancel stays what ended the run.
func (r *run) endUndone(ctx context.Context, err error, records []verify.Record) {
	// The check may have spent the time there was.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workSaveTimeout)
	defer cancel()
	reason := err.Error()
	saved := r.saveWork(ctx, "")
	r.d.Log.Warn("the push was refused", "reason", reason, "work", saved)
	if !strings.Contains(saved, workFile) {
		base, _, _ := strings.Cut(reason, ";")
		reason = clipRunes(base, maxUndoneReason-len("; its work was not saved")) + "; its work was not saved"
	}
	r.recordEnd(runstore.StatusFailed, runstore.OutcomeDraft, failure.Unclassified, reason)
	if r.isCancelled() {
		r.recordEnd(runstore.StatusCancelled, runstore.OutcomeDraft, failure.Cancelled, "cancelled; "+reason)
	}
	if h := r.haltValue(); h != nil {
		r.rec.Halt = h
		r.recordEnd(runstore.StatusHalted, runstore.OutcomeDraft, haltClass(h.Reason), (&HaltError{*h}).Error()+"; "+reason)
	}
	r.skipPR = true
	r.storeEnded(ctx, records)
	n := r.spec.PR
	if n == 0 || !r.giveUpNoteAllowed(ctx) {
		return
	}
	pr := gitprov.PR{Number: n, URL: r.follow.pr.URL}
	if err := r.provider.Comment(ctx, pr, notePrefix+reason+".\n"+gitprov.ReportMarker(r.rec.RunID)+"\n"); err != nil {
		r.d.Log.Warn("posting the note about the refused push failed", "err", r.redact(err.Error()))
	}
}
