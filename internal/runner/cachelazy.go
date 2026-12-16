package runner

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/config"
)

// addLazy keeps a cache entry with shards for the lazy step: its roots are
// resolved and its key read now, from the checkout the agent has not touched
// (R2). An entry naming none of the run's shards is never restored (R6).
func (r *run) addLazy(ctx context.Context, s cacheSlot) {
	if !slices.ContainsFunc(r.wf.Commands.Shards, func(sh config.Shard) bool { return slices.Contains(s.entry.Shards, sh.Name) }) {
		r.d.Log.Warn("cache entry names no shard of this run; it is not restored", "shards", s.entry.Shards)
		return
	}
	key, ok, err := r.cacheKey(ctx, s)
	switch {
	case err != nil:
		r.d.Log.Warn("cache skipped", "err", r.redact(err.Error()))
		return
	case !ok:
		r.d.Log.Info("cache skipped: no key file", "key_files", s.entry.Key)
		return
	}
	s.startKey = key
	r.lazyMu.Lock()
	r.lazy = append(r.lazy, s)
	r.lazyMu.Unlock()
}

// widenForLazy gives a verify's outer deadline the lazy step's cap, never past
// the finalize reserve. The deadline is moved, not cancelled and reset: a
// cancel reads as Canceled, and the final verify retries only on TimedOut (R4).
func (r *run) widenForLazy(d time.Time) time.Time {
	d = d.Add(restoreBound(r.wf.Timeouts.Total.Duration))
	if f := r.budget.finalizeAt(); f.Before(d) {
		return f
	}
	return d
}

// lazyRestore is the hook a verify calls before the shards named run: it
// restores each lazy entry that names one of them, once per entry, within one
// bound for the whole call that the verify's clocks do not count (R4, R5).
// Nothing here fails the run.
func (r *run) lazyRestore(ctx context.Context, names []string) {
	if r.d.Bucket == nil || r.review {
		return
	}
	r.lazyMu.Lock()
	defer r.lazyMu.Unlock()
	var due []int
	for i, s := range r.lazy {
		if !s.tried && slices.ContainsFunc(s.entry.Shards, func(n string) bool { return slices.Contains(names, n) }) {
			due = append(due, i)
		}
	}
	if len(due) == 0 {
		return
	}
	parent := r.runCtx
	if parent == nil {
		parent = ctx
	}
	bound := restoreBound(r.wf.Timeouts.Total.Duration)
	if left := r.budget.finalizeAt().Sub(r.budget.Now()); left < bound {
		bound = max(left, 0)
	}
	bctx, cancel := context.WithTimeout(parent, bound)
	defer cancel()
	home := envLookup(r.d.Env, "HOME")
	var noListNoted bool
	for n, i := range due {
		if bctx.Err() != nil {
			why := "the restore time bound was reached"
			if parent.Err() != nil {
				why = "the run ended"
			}
			r.d.Log.Warn("cache restore skipped: "+why, "entries", len(due)-n)
			return
		}
		s := &r.lazy[i]
		s.tried = true
		r.caches = append(r.caches, *s)
		idx := len(r.caches) - 1
		if err := cache.CheckLinks(s.entry.Paths, r.d.WorkDir, home); err != nil {
			r.d.Log.Warn("cache skipped", "err", r.redact(err.Error()))
			continue
		}
		r.d.Log.Info("lazy cache restore", "entry", s.id, "shards", names)
		missed, _ := r.restoreEntry(bctx, r.cacheStore(*s), *s, s.startKey, &noListNoted)
		r.caches[idx].missed = missed
		if missed && s.entry.Warm != "" {
			if r.lazyWarm(parent, bctx, r.caches[idx]) {
				continue
			}
			r.caches[idx].lazyWarmSkipped = true
		}
	}
}

// lazyWarm runs the entry's warm when the agent has changed nothing yet: a
// coding run, HEAD at the start commit, a clean tree, the start key (R8). It
// reports whether the warm ran; otherwise it says why in one line.
func (r *run) lazyWarm(ctx, bound context.Context, s cacheSlot) bool {
	skip := func(why string) bool {
		r.d.Log.Warn("cache warm skipped: "+why, "entry", s.id)
		return false
	}
	start := r.startSHA
	if r.follow != nil {
		start = r.follow.startSHA
	}
	if !r.codingRun() || r.repo == nil || r.env == nil {
		return skip("not a coding run")
	}
	head, err := replayGit(ctx, r.repo, nil, "--no-replace-objects", "rev-parse", "HEAD")
	if err != nil || start == "" || strings.TrimSpace(head) != start {
		return skip("HEAD is not the start commit")
	}
	// "Clean" is what git reports with the checkout's own work tree forced and
	// no skip-worktree or assume-unchanged entry hiding an edit; files an ignore
	// rule hides are outside it, the same accepted risk as a planted file in
	// HOME (D4305).
	pin := []string{"--work-tree=" + r.d.WorkDir, "-c", "core.fsmonitor=false", "--no-replace-objects"}
	flags, err := replayGit(ctx, r.repo, nil, append(pin, "ls-files", "-v", "-z")...)
	if err != nil || slices.ContainsFunc(strings.Split(flags, "\x00"), func(e string) bool {
		return e != "" && (e[0] == 'S' || (e[0] >= 'a' && e[0] <= 'z'))
	}) {
		return skip("the tree is not clean")
	}
	if out, err := replayGit(ctx, r.repo, nil, append(pin, "status", "--porcelain", "--untracked-files=normal")...); err != nil || strings.TrimSpace(out) != "" {
		return skip("the tree is not clean")
	}
	if key, ok, err := r.cacheKey(ctx, s); err != nil || !ok || key != s.startKey {
		return skip("the key changed")
	}
	for _, root := range s.roots {
		if err := os.RemoveAll(root.Path); err != nil {
			return skip("a cache root could not be emptied")
		}
	}
	r.warmEntry(ctx, bound, bound, s)
	return true
}
