package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

// warmRun is procgroup.Run for a cache entry's warm; tests may replace it.
var warmRun = procgroup.Run

// codingRun is whether this run's stages build and test the repository:
// implement, hotfix and follow-up. A review, diagnose, evaluate, rebase,
// commit-reports, digest or artifact run never runs a cache's warm (D3978).
func (r *run) codingRun() bool {
	return !r.review && !r.artifact && !r.evaluate && !r.diagnose && !r.rebase && !r.commitReports && !r.digest
}

// warmCaches runs the warm of each entry whose exact key missed, once, at the
// end of bootstrap, and saves the entry at once when it exits 0, so the run
// leaves a cache whether it then succeeds or fails (R5, D3971). It runs
// repository shell with the workflow's secrets, under the job's network
// (miseFence) and with no git token and no FUGARO_ variable (provisionEnv):
// a hostile build file can send those secrets out, which docs/fence-egress
// F19/D4061 accepts. Nothing here fails the run.
func (r *run) warmCaches(ctx context.Context) {
	if r.d.Bucket == nil || !r.codingRun() || r.repo == nil || r.env == nil {
		return
	}
	var due []cacheSlot
	for _, s := range r.caches {
		if s.entry.Warm != "" && s.startKey != "" && s.missed {
			due = append(due, s)
		}
	}
	if len(due) == 0 {
		return
	}
	bound, cancel := context.WithTimeout(ctx, restoreBound(r.wf.Timeouts.Total.Duration))
	defer cancel()
	for i, s := range due {
		if bound.Err() != nil {
			r.d.Log.Warn("cache warm skipped: the restore time bound was reached", "entries", len(due)-i)
			return
		}
		r.warmEntry(ctx, bound, s)
		if ctx.Err() != nil {
			return
		}
	}
}

// warmEntry runs one entry's warm within bound and, on a 0 exit, saves the
// archive under the start key on ctx, which only the run's own budget bounds
// (D3979).
func (r *run) warmEntry(ctx, bound context.Context, s cacheSlot) {
	before, err := r.untrackedPaths(ctx)
	if err != nil {
		r.d.Log.Warn("cache warm skipped: reading the checkout failed", "err", r.redact(err.Error()))
		return
	}
	cctx, cancel := context.WithTimeout(bound, r.wf.Timeouts.Verify.Duration)
	tail := logtail.New(logtail.DefaultLines, logtail.DefaultLineBytes)
	out := agent.NewRedactor(tail, r.secretList())
	code, runErr := warmRun(cctx, procgroup.Cmd{
		Name: "sh", Args: []string{"-c", s.entry.Warm}, Fence: r.miseFence(), Dir: r.d.WorkDir,
		Env: provisionEnv(r.env, ""), Stdout: out, Stderr: out,
	})
	out.Flush()
	timedOut := errors.Is(cctx.Err(), context.DeadlineExceeded)
	cancel()
	// Whatever the exit, so a failed warm leaves the agent's tree as it found it.
	r.undoWarmChanges(ctx, before)
	switch {
	case timedOut:
		r.d.Log.Warn("cache warm timed out", "entry", s.id, "timeout", r.wf.Timeouts.Verify.Duration)
		return
	case runErr != nil:
		r.d.Log.Warn("cache warm failed to run", "entry", s.id, "err", r.redact(runErr.Error()))
		return
	case code != 0:
		r.d.Log.Warn("cache warm failed", "entry", s.id, "exit_code", code, "tail", strings.Join(tail.Lines(), "\n"))
		return
	}
	if ctx.Err() != nil || r.isCancelled() {
		return
	}
	// Checked again: the warm may have replaced a root with a symlink to
	// ~/.claude, the runner's credentials or .git.
	home := envLookup(r.d.Env, "HOME")
	if err := cache.CheckLinks(s.entry.Paths, r.d.WorkDir, home); err != nil {
		r.d.Log.Warn("cache not written", "err", r.redact(err.Error()))
		return
	}
	r.saveCacheLogged(ctx, r.cacheStore(s), s.startKey, s.roots, "cache written after warm")
}

// undoWarmChanges puts the checkout back as the warm found it: tracked files
// it changed go back to HEAD (D3976) and untracked, un-ignored paths it
// created are removed (D3980). Ignored files stay, so cache paths inside the
// checkout keep working. One warning gives the counts.
func (r *run) undoWarmChanges(ctx context.Context, before []string) {
	after, err := r.untrackedPaths(ctx)
	if err != nil {
		r.d.Log.Warn("cache warm may have changed the checkout: reading it failed", "err", r.redact(err.Error()))
		return
	}
	var added []string
	for _, p := range after {
		if !slices.Contains(before, p) && filepath.IsLocal(p) {
			added = append(added, p)
		}
	}
	for _, p := range added {
		_ = os.RemoveAll(filepath.Join(r.d.WorkDir, p))
	}
	out, err := replayGit(ctx, r.repo, nil, "--no-replace-objects", "diff", "--name-only", "--no-renames", "-z", "HEAD")
	var tracked []string
	if err == nil {
		tracked = slices.DeleteFunc(strings.Split(out, "\x00"), func(p string) bool { return p == "" })
	}
	if err == nil && len(tracked) > 0 {
		_, err = replayGit(ctx, r.repo, bytes.NewReader([]byte(strings.Join(tracked, "\x00")+"\x00")),
			"-c", "core.hooksPath="+os.DevNull, "--no-replace-objects", "--literal-pathspecs",
			"checkout", "--pathspec-from-file=-", "--pathspec-file-nul", "HEAD")
	}
	if err != nil {
		r.d.Log.Warn("cache warm may have left changes in the checkout", "err", r.redact(err.Error()))
	}
	if len(tracked)+len(added) > 0 {
		r.d.Log.Warn("cache warm changed the checkout; the changes were undone", "tracked", len(tracked), "untracked", len(added))
	}
}

// untrackedPaths lists the untracked, un-ignored paths of the checkout.
func (r *run) untrackedPaths(ctx context.Context) ([]string, error) {
	out, err := replayGit(ctx, r.repo, nil, "--no-replace-objects", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(strings.Split(out, "\x00"), func(p string) bool { return p == "" }), nil
}
