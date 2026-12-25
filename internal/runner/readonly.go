package runner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
)

var errReadonlyConfig = errors.New("fix fugaro.yaml")

// readStart records the run branch's first commit. A failed read leaves it
// empty and is returned.
func (r *run) readStart(ctx context.Context, repo *gitops.Repo, branch string) error {
	read := r.commitOf
	if read == nil {
		read = func(ctx context.Context, repo *gitops.Repo, ref string) (string, error) {
			return repo.CommitOf(ctx, ref)
		}
	}
	sha, err := read(ctx, repo, "refs/heads/"+branch)
	r.startSHA, r.rec.StartSHA = sha, sha
	if err != nil {
		return fmt.Errorf("the start commit could not be read, so the read-only guard cannot run; nothing was started: %w", err)
	}
	return nil
}

// guardCoversStart is readonlyChanged's own condition for judging a push.
func (r *run) guardCoversStart() bool {
	return !(r.review || r.evaluate || r.spec.WriteReadonly || r.repo == nil)
}

// readonlyStartSHA is the commit the read-only guard restores to: the pull
// request's head for a follow-up, else the run branch's first commit.
func (r *run) readonlyStartSHA() string {
	if r.follow != nil {
		return r.follow.startSHA
	}
	return r.startSHA
}

// readonlyGlobs reads readonly_paths from the start commit's fugaro.yaml, so
// an edit the agent makes to the file does not turn the guard off (R6). A
// start commit with no fugaro.yaml names none. A failed read, a file that is
// no regular file and one that cannot be decoded are errors, so no push goes
// out unguarded. A failed read is read again at the next push; the other two
// are kept, as the file at a commit never changes.
func (r *run) readonlyGlobs(ctx context.Context, start string) ([]string, error) {
	if r.readonlyRead {
		return r.readonly, r.readonlyErr
	}
	globs, err := r.readonlyGlobsAt(ctx, start, "the start commit's")
	if errors.Is(err, errReadonlyConfig) {
		r.readonlyRead, r.readonlyErr = true, err
	}
	if err != nil {
		return nil, err
	}
	r.readonlyRead, r.readonly = true, globs
	return globs, nil
}

// readonlyGlobsAt is readonlyGlobs for one commit, read now and never kept.
func (r *run) readonlyGlobsAt(ctx context.Context, rev, whose string) ([]string, error) {
	entry, err := r.repo.TreeEntry(ctx, rev, "fugaro.yaml")
	if err != nil {
		return nil, fmt.Errorf("reading %s fugaro.yaml: %w", whose, err)
	}
	if entry == "" {
		return nil, nil
	}
	// A start commit is a pull request's head, which a person controls: a
	// fugaro.yaml that is no regular file must not switch the guard off.
	if mode, _, _ := strings.Cut(entry, " "); mode != "100644" && mode != "100755" {
		return nil, fmt.Errorf("%s fugaro.yaml is not a regular file, so its read-only paths cannot be read; nothing was pushed: %w", whose, errReadonlyConfig)
	}
	data, err := r.repo.ShowFugaroYAML(ctx, rev)
	if err != nil {
		return nil, fmt.Errorf("reading %s fugaro.yaml: %w", whose, err)
	}
	c, ok := config.RepoOf(data)
	if !ok {
		return nil, fmt.Errorf("%s fugaro.yaml cannot be decoded, so its read-only paths cannot be read; nothing was pushed: %w", whose, errReadonlyConfig)
	}
	return c.ReadonlyPaths, nil
}

// readonlyChanged lists the paths the run's own commits changed from start to
// to (HEAD, or the commit a checkpoint pushes) that a readonly_paths glob
// matches. A path whose content at to is a base branch tip's came from
// merging that base, not from the run, and is left alone. Each tip is read
// from the remote now, never the checkout's origin/<base>, which the agent's
// own git can repoint at a commit carrying its change (guardBounds).
func (r *run) readonlyChanged(ctx context.Context, start, to string) ([]string, error) {
	if r.review || r.evaluate || r.spec.WriteReadonly || r.repo == nil {
		return nil, nil
	}
	if start == "" {
		// A coding run with no start commit has nothing to restore to, and a
		// push that skipped the guard would carry any read-only change.
		return nil, fmt.Errorf("the read-only guard has no start commit to judge against")
	}
	globs, err := r.readonlyGlobs(ctx, start)
	if err != nil || len(globs) == 0 {
		return nil, err
	}
	changed, err := r.repo.ChangedPathsBetween(ctx, start, to)
	if err != nil {
		return nil, err
	}
	var tips []string
	for _, b := range r.workBases() {
		if tip, err := r.repo.RemoteTip(ctx, b); err == nil && gitops.IsFullSHA(tip) {
			tips = append(tips, tip)
		}
	}
	var hit []string
	for _, p := range changed {
		if !slices.ContainsFunc(globs, func(g string) bool { ok, _ := doublestar.Match(g, p); return ok }) {
			continue
		}
		fromBase, err := r.sameAsABase(ctx, p, start, to, tips)
		if err != nil {
			return nil, err
		}
		if !fromBase {
			hit = append(hit, p)
		}
	}
	return hit, nil
}

// sameAsABase reports whether to holds path's entry at one of tips and that
// tip changed path since its fork point with start. The fork point, not
// start: a follow-up's start is the pull request's head, which differs from
// the base on every path the pull request changed, and setting one back to
// the base's old content is the run's own revert. A tip the checkout lacks,
// or any read that fails, excuses nothing.
func (r *run) sameAsABase(ctx context.Context, path, start, to string, tips []string) (bool, error) {
	if len(tips) == 0 {
		return false, nil
	}
	at, err := r.repo.TreeEntry(ctx, to, path)
	if err != nil {
		return false, err
	}
	for _, tip := range tips {
		base, err := r.repo.TreeEntry(ctx, tip, path)
		if err != nil || base != at {
			continue
		}
		mb, err := r.repo.MergeBase(ctx, start, tip)
		if err != nil {
			continue
		}
		if fork, err := r.repo.TreeEntry(ctx, mb, path); err == nil && fork != base {
			return true, nil
		}
	}
	return false, nil
}

// restoreReadonly is called in front of every push of a coding run without
// write_readonly: it puts each readonly_paths match the run changed back to
// the start commit, in one commit, and names the paths in the log and the
// pull-request body. A conflict guard, not a fence: the agent may pass the
// flag.
// It reports whether it made a commit.
func (r *run) restoreReadonly(ctx context.Context) (bool, error) {
	start := r.readonlyStartSHA()
	paths, err := r.readonlyChanged(ctx, start, "HEAD")
	if err != nil || len(paths) == 0 {
		return false, err
	}
	if err := r.repo.RestorePaths(ctx, start, "Restore read-only paths", paths); err != nil {
		return false, fmt.Errorf("restoring read-only paths: %w", err)
	}
	r.noteRestored(paths)
	return true, nil
}

func (r *run) noteRestored(paths []string) {
	r.d.Log.Info("restored read-only paths", "paths", r.redact(strings.Join(paths, ", ")))
	for _, p := range paths {
		if !slices.Contains(r.rec.ReadonlyRestored, p) {
			r.rec.ReadonlyRestored = runstore.NewConflictPaths(append(r.rec.ReadonlyRestored, p))
		}
	}
}

// guardRebase judges the rebased head against both sides, so a rebase of the
// run's own branch is not read as an edit while a rewrite of a read-only path
// is undone before the verify. Per matching path, with fork the merge base of
// the old head and the base: a path the pull request never changed goes to the
// base's content; one only the pull request changed goes to the old head's;
// one both changed differently refuses. The globs of both sides count, each
// read from its own commit. It returns the head to verify and push.
func (r *run) guardRebase(ctx context.Context, baseSHA, head string) (string, error) {
	if r.review || r.evaluate || r.spec.WriteReadonly {
		return head, nil
	}
	old := r.follow.startSHA
	oldGlobs, err := r.readonlyGlobsAt(ctx, old, "the pull request head's")
	if err != nil {
		return "", err
	}
	baseGlobs, err := r.readonlyGlobsAt(ctx, baseSHA, "the base's")
	if err != nil {
		return "", err
	}
	globs := append(oldGlobs, baseGlobs...)
	if len(globs) == 0 {
		return head, nil
	}
	fork, err := r.repo.MergeBase(ctx, old, baseSHA)
	if err != nil {
		return "", fmt.Errorf("reading the fork point for the read-only guard: %w", err)
	}
	var cand []string
	for _, rng := range [][2]string{{baseSHA, head}, {fork, old}} {
		ps, err := r.repo.ChangedPathsBetween(ctx, rng[0], rng[1])
		if err != nil {
			return "", err
		}
		cand = append(cand, ps...)
	}
	slices.Sort(cand)
	cand = slices.Compact(cand)
	var restore []gitops.PathRev
	var names []string
	for _, p := range cand {
		if !slices.ContainsFunc(globs, func(g string) bool { ok, _ := doublestar.Match(g, p); return ok }) {
			continue
		}
		var at [4]string
		for i, rev := range []string{fork, old, baseSHA, head} {
			if at[i], err = r.repo.TreeEntry(ctx, rev, p); err != nil {
				return "", err
			}
		}
		fk, ol, bs, hd := at[0], at[1], at[2], at[3]
		want, wantRev := bs, baseSHA
		if ol != fk {
			if bs != fk && bs != ol {
				return "", fmt.Errorf("%s is read-only and both the pull request and the base changed it; nothing was pushed", inlineText(r.redact(p)))
			}
			want, wantRev = ol, old
		}
		if hd != want {
			restore = append(restore, gitops.PathRev{Path: p, Rev: wantRev})
			names = append(names, p)
		}
	}
	if len(restore) == 0 {
		return head, nil
	}
	if err := r.repo.RestorePathsFrom(ctx, "Restore read-only paths", restore); err != nil {
		return "", fmt.Errorf("restoring read-only paths: %w", err)
	}
	r.noteRestored(names)
	return r.repo.HeadSHA(ctx)
}

// readonlyFooter is the pull-request body's line naming what was restored.
func (r *run) readonlyFooter() string {
	if r.rec == nil || len(r.rec.ReadonlyRestored) == 0 {
		return ""
	}
	names := make([]string, len(r.rec.ReadonlyRestored))
	for i, p := range r.rec.ReadonlyRestored {
		names[i] = inlineText(r.redact(p))
	}
	return "Restored to their start content (readonly_paths): " + strings.Join(names, ", ") + ". Launch with --write-readonly to change them."
}
