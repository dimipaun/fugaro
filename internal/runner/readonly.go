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
// out unguarded, and none is kept: the next push reads again.
func (r *run) readonlyGlobs(ctx context.Context, start string) ([]string, error) {
	if r.readonlyRead {
		return r.readonly, nil
	}
	entry, err := r.repo.TreeEntry(ctx, start, "fugaro.yaml")
	if err != nil {
		return nil, fmt.Errorf("reading the start commit's fugaro.yaml: %w", err)
	}
	if entry == "" {
		r.readonlyRead = true
		return nil, nil
	}
	// A start commit is a pull request's head, which a person controls: a
	// fugaro.yaml that is no regular file must not switch the guard off.
	if mode, _, _ := strings.Cut(entry, " "); mode != "100644" && mode != "100755" {
		return nil, errors.New("the start commit's fugaro.yaml is not a regular file, so its read-only paths cannot be read; nothing was pushed")
	}
	data, err := r.repo.ShowFile(ctx, start, "fugaro.yaml")
	if err != nil {
		return nil, fmt.Errorf("reading the start commit's fugaro.yaml: %w", err)
	}
	c, ok := config.RepoOf(data)
	if !ok {
		return nil, errors.New("the start commit's fugaro.yaml cannot be decoded, so its read-only paths cannot be read; nothing was pushed")
	}
	r.readonlyRead, r.readonly = true, c.ReadonlyPaths
	return r.readonly, nil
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
	r.d.Log.Info("restored read-only paths", "paths", r.redact(strings.Join(paths, ", ")))
	for _, p := range paths {
		if !slices.Contains(r.rec.ReadonlyRestored, p) {
			r.rec.ReadonlyRestored = runstore.NewConflictPaths(append(r.rec.ReadonlyRestored, p))
		}
	}
	return true, nil
}

// readonlyFooter is the pull-request body's line naming what was restored.
func (r *run) readonlyFooter() string {
	if r.rec == nil || len(r.rec.ReadonlyRestored) == 0 {
		return ""
	}
	names := make([]string, len(r.rec.ReadonlyRestored))
	for i, p := range r.rec.ReadonlyRestored {
		names[i] = inlineText(p)
	}
	return "Restored to their start content (readonly_paths): " + strings.Join(names, ", ") + ". Launch with --write-readonly to change them."
}
