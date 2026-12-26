package runner

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// warmRun is procgroup.Run for a cache entry's warm; tests may replace it.
var warmRun = procgroup.Run

// codingRun is whether this run's stages build and test the repository:
// implement, hotfix and follow-up. A run with no coder stage (review,
// artifact, evaluate, rebase, digest, commit-reports, a review arm's replay)
// or that diagnoses never runs a cache's warm (D3978).
func (r *run) codingRun() bool { return r.coderStages() && !r.diagnose }

// warmCaches runs the warm of each entry whose exact key missed, once, at the
// end of bootstrap, and saves the entry at once when it exits 0, so the run
// leaves a cache whether it then succeeds or fails (R5, D3971). It runs
// repository shell with the workflow's secrets, under the job's network
// (miseFence: a local run's goes through the provisioning proxy) and with no git token and no FUGARO_ variable (provisionEnv):
// a hostile build file can send those secrets out, which docs/fence-egress
// F19/D4061 accepts. Nothing here fails the run.
func (r *run) warmCaches(ctx context.Context) {
	if r.d.Bucket == nil || !r.codingRun() || r.repo == nil || r.env == nil || ctx.Err() != nil || r.isCancelled() {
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
		r.warmEntry(ctx, bound, ctx, s)
		if ctx.Err() != nil {
			return
		}
	}
}

// warmEntry runs one entry's warm within bound and, on a 0 exit, saves the
// archive under the start key on save: ctx for bootstrap, which only the run's
// own budget bounds (D3979), the bound for the lazy step (R8).
func (r *run) warmEntry(ctx, bound, save context.Context, s cacheSlot) {
	before, err := r.checkoutState(ctx)
	if err != nil {
		r.d.Log.Warn("cache warm skipped: reading the checkout failed", "err", r.redact(err.Error()))
		return
	}
	cctx, cancel := context.WithTimeout(bound, r.wf.Timeouts.Verify.Duration)
	tail := logtail.New(logtail.DefaultLines, logtail.DefaultLineBytes)
	out := agent.NewRedactor(tail, r.secretList())
	closeNet := r.openProvisionNet()
	code, runErr := warmRun(cctx, procgroup.Cmd{
		Name: "sh", Args: []string{"-c", string(s.entry.Warm)}, Fence: r.miseFence(), Dir: r.d.WorkDir,
		Env: provisionEnv(r.env, ""), Stdout: out, Stderr: out,
	})
	closeNet()
	out.Flush()
	timedOut := errors.Is(cctx.Err(), context.DeadlineExceeded)
	cancel()
	// Whatever the exit, so a failed warm leaves the agent's tree as it found it.
	_ = r.undoChanges(ctx, "cache warm", before) // logged there, and nothing here fails the run
	switch {
	case timedOut && bound.Err() != nil:
		r.d.Log.Warn("cache warm timed out: the shared restore time bound was reached", "entry", s.id)
		return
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
	if save.Err() != nil || r.isCancelled() {
		return
	}
	// Checked again: the warm may have replaced a root with a symlink to
	// ~/.claude, the runner's credentials or .git.
	home := envLookup(r.d.Env, "HOME")
	if err := cache.CheckLinks(s.entry.Paths, r.d.WorkDir, home); err != nil {
		r.d.Log.Warn("cache not written", "err", r.redact(err.Error()))
		return
	}
	r.saveCacheLogged(save, r.cacheStore(s), s.startKey, cache.Paths(s.roots), "cache written after warm")
}

// checkoutState is what undoChanges puts back: HEAD's commit, its branch (""
// when HEAD is detached: there is none to put back) and the untracked paths.
// submodules is what it can only compare with (changedSubmodules).
type checkoutState struct {
	head, ref  string
	untracked  []string
	submodules map[string]string
}

func (r *run) checkoutState(ctx context.Context) (s checkoutState, err error) {
	if s.head, err = replayGit(ctx, r.repo, nil, "--no-replace-objects", "rev-parse", "HEAD"); err != nil {
		return s, err
	}
	s.ref, _ = replayGit(ctx, r.repo, nil, "--no-replace-objects", "symbolic-ref", "-q", "HEAD")
	s.head, s.ref = strings.TrimSpace(s.head), strings.TrimSpace(s.ref)
	if s.untracked, err = r.untrackedPaths(ctx); err != nil {
		return s, err
	}
	s.submodules, err = r.changedSubmodules(ctx)
	return s, err
}

// changedSubmodules is each submodule that differs from HEAD, with its diff.
// A checkout of HEAD leaves one as it is, so it is the one tracked difference
// the undo cannot take back: any other path that still differs after it is
// git's own (a line ending or a filter that does not round-trip).
func (r *run) changedSubmodules(ctx context.Context) (map[string]string, error) {
	diff := func(args ...string) (string, error) {
		return replayGit(ctx, r.repo, nil, append([]string{"--no-replace-objects", "--literal-pathspecs", "diff",
			"--no-ext-diff", "--no-renames", "--submodule=short", "--ignore-submodules=untracked"}, args...)...)
	}
	out, err := diff("--raw", "-z", "HEAD")
	if err != nil {
		return nil, err
	}
	changed := map[string]string{}
	f := strings.Split(out, "\x00")
	for i := 0; i+1 < len(f); i += 2 {
		if strings.HasPrefix(f[i], ":160000 ") {
			if changed[f[i+1]], err = diff("HEAD", "--", f[i+1]); err != nil {
				return nil, err
			}
		}
	}
	return changed, nil
}

// undoChanges puts the checkout back as what (a cache warm, the preflight)
// found it: the branch, HEAD and the index back where they were (nothing is
// staged at bootstrap), tracked files it changed back to HEAD (D3976), then
// untracked, un-ignored paths it created removed (D3980). The untracked listing
// comes last, so a .gitignore it edited no longer hides what it made. Ignored
// files stay, so cache paths inside the checkout keep working. A submodule it
// moved cannot be put back and is an error. One warning gives the counts, or
// the error it also returns.
func (r *run) undoChanges(ctx context.Context, what string, before checkoutState) error {
	nul := func(out string) []string {
		return slices.DeleteFunc(strings.Split(out, "\x00"), func(p string) bool { return p == "" })
	}
	noHooks := []string{"-c", "core.hooksPath=" + os.DevNull, "--no-replace-objects"}
	var tracked, added []string
	var err error
	if before.ref != "" {
		// A command that switched branch would leave HEAD, and the run's pushes,
		// on another one.
		_, err = replayGit(ctx, r.repo, nil, append(noHooks, "symbolic-ref", "HEAD", before.ref)...)
	}
	if err == nil {
		err = r.dropIndex(ctx)
	}
	if err == nil {
		// The "--" keeps a file named after head from making the reset ambiguous.
		_, err = replayGit(ctx, r.repo, nil, append(noHooks, "reset", "-q", before.head, "--")...)
	}
	if err == nil {
		var out string
		if out, err = replayGit(ctx, r.repo, nil, "--no-replace-objects", "diff", "--name-only", "--no-renames", "-z", "HEAD"); err == nil {
			tracked = nul(out)
		}
	}
	if err == nil && len(tracked) > 0 {
		_, err = replayGit(ctx, r.repo, bytes.NewReader([]byte(strings.Join(tracked, "\x00")+"\x00")),
			append(noHooks, "--literal-pathspecs", "checkout", "--pathspec-from-file=-", "--pathspec-file-nul", "HEAD")...)
	}
	if err == nil {
		var after []string
		if after, err = r.untrackedPaths(ctx); err == nil {
			for _, p := range after {
				if !slices.Contains(before.untracked, p) && filepath.IsLocal(p) {
					added = append(added, p)
				}
			}
		}
	}
	for _, p := range added {
		// The first failure alone: it ends up in a one-line reason.
		err = cmp.Or(err, os.RemoveAll(filepath.Join(r.d.WorkDir, p)))
	}
	if err == nil {
		var left map[string]string
		left, err = r.changedSubmodules(ctx)
		for _, p := range slices.Sorted(maps.Keys(left)) {
			if err == nil && left[p] != before.submodules[p] {
				err = fmt.Errorf("submodule %s is still changed", safetext.OneLine(p))
			}
		}
		// What differed before is not this command's change.
		tracked = slices.DeleteFunc(tracked, func(p string) bool { return left[p] != "" })
	}
	switch {
	case err != nil:
		r.d.Log.Warn(what+" may have left changes in the checkout", "err", r.redact(err.Error()))
	case len(tracked)+len(added) > 0:
		r.d.Log.Warn(what+" changed the checkout; the changes were undone", "tracked", len(tracked), "untracked", len(added))
	}
	return err
}

// dropIndex removes the index, so the reset rebuilds it from the tree and the
// skip-worktree and assume-unchanged flags a command set, which would hide a
// tracked file's changes from the revert, are gone with it.
func (r *run) dropIndex(ctx context.Context) error {
	dir, err := r.repo.GitDir(ctx)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "index")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// untrackedPaths lists the untracked, un-ignored paths of the checkout.
func (r *run) untrackedPaths(ctx context.Context) ([]string, error) {
	out, err := replayGit(ctx, r.repo, nil, "--no-replace-objects", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(strings.Split(out, "\x00"), func(p string) bool { return p == "" }), nil
}
