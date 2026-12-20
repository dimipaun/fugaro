package runner

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/dimipaun/fugaro/internal/config"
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
// file the start commit lacks or cannot be read names none.
func (r *run) readonlyGlobs(ctx context.Context, start string) []string {
	if r.readonlyRead {
		return r.readonly
	}
	r.readonlyRead = true
	data, err := r.repo.ShowFile(ctx, start, "fugaro.yaml")
	if err != nil {
		return nil
	}
	if c, ok := config.RepoOf(data); ok {
		r.readonly = c.ReadonlyPaths
	}
	return r.readonly
}

// readonlyChanged lists the paths the run's commits changed since start that
// a readonly_paths glob matches.
func (r *run) readonlyChanged(ctx context.Context, start string) ([]string, error) {
	if r.review || r.evaluate || r.spec.WriteReadonly || r.repo == nil || start == "" {
		return nil, nil
	}
	globs := r.readonlyGlobs(ctx, start)
	if len(globs) == 0 {
		return nil, nil
	}
	changed, err := r.repo.ChangedPaths(ctx, start)
	if err != nil {
		return nil, err
	}
	var hit []string
	for _, p := range changed {
		for _, g := range globs {
			if ok, _ := doublestar.Match(g, p); ok {
				hit = append(hit, p)
				break
			}
		}
	}
	return hit, nil
}

// restoreReadonly is called in front of every push of a coding run without
// write_readonly: it puts each readonly_paths match the run changed back to
// the start commit, in one commit, and names the paths in the log and the
// pull-request body. A conflict guard, not a fence: the agent may pass the
// flag.
// It reports whether it made a commit.
func (r *run) restoreReadonly(ctx context.Context) (bool, error) {
	start := r.readonlyStartSHA()
	paths, err := r.readonlyChanged(ctx, start)
	if err != nil || len(paths) == 0 {
		return false, err
	}
	if err := r.repo.RestorePaths(ctx, start, "Restore read-only paths", paths); err != nil {
		return false, fmt.Errorf("restoring read-only paths: %w", err)
	}
	r.d.Log.Info("restored read-only paths", "paths", paths)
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
