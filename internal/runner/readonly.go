package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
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
// file the start commit cannot give names none, with one warning.
func (r *run) readonlyGlobs(ctx context.Context, start string) []string {
	if r.readonlyRead {
		return r.readonly
	}
	r.readonlyRead = true
	data, err := r.repo.ShowFile(ctx, start, "fugaro.yaml")
	if err != nil {
		r.d.Log.Warn("read-only guard off: the start commit's fugaro.yaml cannot be read", "err", r.redact(err.Error()))
		return nil
	}
	c, ok := config.RepoOf(data)
	if !ok {
		r.d.Log.Warn("read-only guard off: the start commit's fugaro.yaml cannot be decoded")
		return nil
	}
	r.readonly = c.ReadonlyPaths
	return r.readonly
}

// readonlyChanged lists the paths the run's own commits changed from start to
// to (HEAD, or the commit a checkpoint pushes) that a readonly_paths glob
// matches. A path whose content at to is a base branch tip's came from
// merging that base, not from the run, and is left alone. Each tip is read
// from the remote now, never the checkout's origin/<base>, which the agent's
// own git can repoint at a commit carrying its change (guardBounds).
func (r *run) readonlyChanged(ctx context.Context, start, to string) ([]string, error) {
	if r.review || r.evaluate || r.spec.WriteReadonly || r.repo == nil || start == "" {
		return nil, nil
	}
	globs := r.readonlyGlobs(ctx, start)
	if len(globs) == 0 {
		return nil, nil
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

// sameAsABase reports whether one of tips changed path since start and to
// holds that tip's entry. A tip the checkout lacks proves nothing and is
// passed over; one that never changed path (a ref without it, for a run cut
// from another) does not excuse the run's edit.
func (r *run) sameAsABase(ctx context.Context, path, start, to string, tips []string) (bool, error) {
	if len(tips) == 0 {
		return false, nil
	}
	at, err := r.repo.TreeEntry(ctx, to, path)
	if err != nil {
		return false, err
	}
	was, err := r.repo.TreeEntry(ctx, start, path)
	if err != nil {
		return false, err
	}
	for _, tip := range tips {
		if base, err := r.repo.TreeEntry(ctx, tip, path); err == nil && base == at && base != was {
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
		if !slices.Contains(r.readonlyRestored, p) {
			r.readonlyRestored = append(r.readonlyRestored, p)
		}
	}
	return true, nil
}

// readonlyFooter is the pull-request body's line naming what was restored.
func (r *run) readonlyFooter() string {
	if len(r.readonlyRestored) == 0 {
		return ""
	}
	names := make([]string, len(r.readonlyRestored))
	for i, p := range r.readonlyRestored {
		names[i] = inlineText(p)
	}
	return "Restored to their start content (readonly_paths): " + strings.Join(names, ", ") + ". Launch with --write-readonly to change them."
}
