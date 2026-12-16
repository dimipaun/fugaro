package runner

//fugaro:labels core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

type lazyFix struct {
	r        *run
	work     string
	logs     *bytes.Buffer
	restored []string // keys restore was asked for
	saved    []string // keys saved
	warms    int
	hit      bool
	rootSeen []string // what the root held when warm started
}

// newLazyFix is a coding run in a real checkout whose one cache entry names
// the shard app-a (and app-b is another shard of the run). Restore, save and
// warm are recorded, not run.
func newLazyFix(t *testing.T, e config.CacheEntry) *lazyFix {
	t.Helper()
	work := t.TempDir()
	testutil.Git(t, work, "init", "-q")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("lock v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, work, "add", "README.md")
	testutil.Git(t, work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "init")
	head := strings.TrimSpace(testutil.Git(t, work, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(work, ".gitignore"), []byte("deps/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, work, "add", ".gitignore")
	testutil.Git(t, work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "ignore")
	head = strings.TrimSpace(testutil.Git(t, work, "rev-parse", "HEAD"))
	if e.Key == nil {
		e.Key = []string{"README.md"}
	}
	e.Paths = []string{"deps"}
	if e.Shards == nil {
		e.Shards = []string{"app-a"}
	}
	wf := config.Workflow{}
	wf.Commands.Shards = []config.Shard{{Name: "app-a"}, {Name: "app-b"}}
	wf.Cache = []config.CacheEntry{e}
	wf.Timeouts.Verify.Duration = time.Second
	wf.Timeouts.Total.Duration = 10 * time.Minute
	wf.Timeouts.FinalizeReserve.Duration = time.Minute
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { b.Close() })
	logs := &bytes.Buffer{}
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	f := &lazyFix{work: work, logs: logs}
	f.r = &run{
		d: Deps{WorkDir: work, Log: NewLogger(logs), Bucket: blobx.Wrap(b), Store: runstore.Open(b, "acme-app", "rid"),
			Env: []string{"HOME=" + work}, BaseImage: "base@sha256:abc", Now: func() time.Time { return now }},
		wf: wf, repo: &gitops.Repo{Dir: work}, startSHA: head,
		env:    []string{"PATH=/usr/bin:/bin", "HOME=" + work},
		budget: Budget{Start: now, Total: 10 * time.Minute, Reserve: time.Minute, Now: func() time.Time { return now }},
	}
	f.r.rec = &runstore.Record{Workflow: "w"}
	prevR, prevS, prevW := restoreCache, saveCache, warmRun
	restoreCache = func(_ context.Context, _ *cache.Store, key string, _ []cache.Root) (bool, error) {
		f.restored = append(f.restored, key)
		return f.hit, nil
	}
	saveCache = func(_ context.Context, _ *cache.Store, key string, _ []string) (bool, error) {
		f.saved = append(f.saved, key)
		return true, nil
	}
	warmRun = func(_ context.Context, c procgroup.Cmd) (int, error) {
		f.warms++
		ents, _ := os.ReadDir(filepath.Join(work, "deps"))
		for _, en := range ents {
			f.rootSeen = append(f.rootSeen, en.Name())
		}
		return 0, nil
	}
	t.Cleanup(func() { restoreCache, saveCache, warmRun = prevR, prevS, prevW })
	return f
}

func (f *lazyFix) bootstrap() { f.r.restoreCaches(context.Background()) }

func (f *lazyFix) writeFile(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.work, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEntriesWithoutShardsRestoreAtBootstrap(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.r.wf.Cache[0].Shards = nil
	f.bootstrap()
	if len(f.restored) != 1 || len(f.r.caches) != 1 {
		t.Fatalf("restored %v, caches %d; want one of each", f.restored, len(f.r.caches))
	}
}

func TestLazyEntryNotRestoredWhenNoShardRuns(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	f.r.lazyRestore(context.Background(), []string{"app-b"})
	if len(f.restored) != 0 || len(f.r.caches) != 0 {
		t.Fatalf("restored %v, caches %d; want none", f.restored, len(f.r.caches))
	}
}

func TestLazyEntryRestoredOnce(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	f.r.lazyRestore(context.Background(), []string{"app-a", "app-b"})
	if len(f.restored) != 1 || len(f.r.caches) != 1 {
		t.Fatalf("restored %v, caches %d; want one of each", f.restored, len(f.r.caches))
	}
}

func TestUnrunLazyEntryNotWritten(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	f.r.writeback(context.Background())
	if len(f.saved) != 0 {
		t.Fatalf("saved %v for an entry no shard ran", f.saved)
	}
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	f.r.writeback(context.Background())
	if len(f.saved) != 1 {
		t.Fatalf("saved %v for an entry a shard ran, want one", f.saved)
	}
}

func TestLazyKeyIsTheStartKey(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	f.writeFile(t, "README.md", "lock v2, edited by the agent\n")
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if len(f.restored) != 1 {
		t.Fatalf("restored %v", f.restored)
	}
	if got := f.r.lazyStartKey(0); got == "" || f.restored[0] != got {
		t.Fatalf("restored %q, start key %q", f.restored[0], got)
	}
	f2 := newLazyFix(t, config.CacheEntry{})
	f2.bootstrap()
	f2.r.lazyRestore(context.Background(), []string{"app-a"})
	if f2.restored[0] != f.restored[0] {
		t.Fatalf("the agent's edit moved the key: %q vs %q", f.restored[0], f2.restored[0])
	}
}

func TestLazyRestoreRefusesAgentLink(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	if err := os.Symlink(t.TempDir(), filepath.Join(f.work, "deps")); err != nil {
		t.Fatal(err)
	}
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if len(f.restored) != 0 || !strings.Contains(f.logs.String(), "cache skipped") {
		t.Fatalf("restored %v after a planted link; logs:\n%s", f.restored, f.logs)
	}
}

func TestLazyRestoreHasItsOwnBound(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	prevB := restoreBound
	restoreBound = func(time.Duration) time.Duration { return 50 * time.Millisecond }
	defer func() { restoreBound = prevB }()
	restoreCache = func(ctx context.Context, _ *cache.Store, _ string, _ []cache.Root) (bool, error) {
		<-ctx.Done()
		return false, ctx.Err()
	}
	// The verify's own context is already nearly spent: the restore must not be bound by it.
	vctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	f.r.runCtx = context.Background()
	start := time.Now()
	f.r.lazyRestore(vctx, []string{"app-a"})
	if d := time.Since(start); d < 40*time.Millisecond || d > 5*time.Second {
		t.Fatalf("restore ran %v, want about its own bound of 50ms", d)
	}
	if !strings.Contains(f.logs.String(), "cache restore timed out") {
		t.Fatalf("no timeout line:\n%s", f.logs)
	}
}

func TestOneBoundPerHookCall(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	second := f.r.wf.Cache[0]
	second.Paths = []string{"deps2"}
	f.r.wf.Cache = append(f.r.wf.Cache, second)
	f.bootstrap()
	prevB := restoreBound
	restoreBound = func(time.Duration) time.Duration { return 50 * time.Millisecond }
	defer func() { restoreBound = prevB }()
	n := 0
	restoreCache = func(ctx context.Context, _ *cache.Store, _ string, _ []cache.Root) (bool, error) {
		n++
		<-ctx.Done()
		return false, ctx.Err()
	}
	start := time.Now()
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if n != 1 || time.Since(start) > 5*time.Second {
		t.Fatalf("%d restores took %v: the second entry got a bound of its own", n, time.Since(start))
	}
	if !strings.Contains(f.logs.String(), "the restore time bound was reached") {
		t.Fatalf("no skip line:\n%s", f.logs)
	}
}

func TestLazyFailureRunsCold(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	restoreCache = func(context.Context, *cache.Store, string, []cache.Root) (bool, error) {
		return false, os.ErrInvalid
	}
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if !strings.Contains(f.logs.String(), "cache restore failed") || len(f.r.caches) != 1 {
		t.Fatalf("logs:\n%s", f.logs)
	}
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if len(f.r.caches) != 1 {
		t.Fatal("a failed attempt was retried")
	}
}

func TestUnmatchedShardsEntryWarnsAndSkips(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{Shards: []string{"app-z"}})
	f.bootstrap()
	f.r.lazyRestore(context.Background(), []string{"app-a", "app-b", "app-z"})
	if len(f.restored) != 0 || !strings.Contains(f.logs.String(), "names no shard of this run") {
		t.Fatalf("restored %v; logs:\n%s", f.restored, f.logs)
	}
}

func TestReviewRunNeverRestoresLazily(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	f.r.review = true
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if len(f.restored) != 0 || len(f.r.caches) != 0 {
		t.Fatalf("a review run restored %v", f.restored)
	}
	g := newLazyFix(t, config.CacheEntry{})
	g.r.review = true
	g.bootstrap()
	g.r.lazyRestore(context.Background(), []string{"app-a"})
	if len(g.restored) != 0 {
		t.Fatal("a review run restored")
	}
}

func warmEntry1() config.CacheEntry { return config.CacheEntry{Warm: "make deps"} }

func TestLazyWarmOnAMissOnly(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 1 || len(f.saved) != 1 {
		t.Fatalf("warms %d saved %v on a miss", f.warms, f.saved)
	}
	h := newLazyFix(t, warmEntry1())
	h.hit = true
	h.bootstrap()
	h.r.lazyRestore(context.Background(), []string{"app-a"})
	if h.warms != 0 {
		t.Fatal("warm ran on a hit")
	}
}

func TestLazyWarmNeverAtBootstrap(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.r.warmCaches(context.Background())
	if f.warms != 0 {
		t.Fatal("bootstrap ran a lazy entry's warm")
	}
}

func TestLazyWarmSkippedOnADirtyTree(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.writeFile(t, "stray.txt", "x")
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 0 || !strings.Contains(f.logs.String(), "cache warm skipped") {
		t.Fatalf("warms %d; logs:\n%s", f.warms, f.logs)
	}
}

func TestLazyWarmSkippedWhenTheKeyChanged(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.writeFile(t, "README.md", "lock v2\n")
	testutil.Git(t, f.work, "checkout", "-q", "--", "README.md")
	f.writeFile(t, "README.md", "lock v2\n")
	// A dirty tree would also skip it; keep the tree clean by committing and
	// moving the start commit with it, so the key alone is what differs.
	testutil.Git(t, f.work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qam", "bump")
	f.r.startSHA = strings.TrimSpace(testutil.Git(t, f.work, "rev-parse", "HEAD"))
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 0 || !strings.Contains(f.logs.String(), "the key changed") {
		t.Fatalf("warms %d; logs:\n%s", f.warms, f.logs)
	}
}

func TestLazyWarmSkippedAfterAnAgentCommit(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.writeFile(t, "Makefile", "deps:\n")
	testutil.Git(t, f.work, "add", "Makefile")
	testutil.Git(t, f.work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "agent")
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 0 || !strings.Contains(f.logs.String(), "HEAD is not the start commit") {
		t.Fatalf("warms %d; logs:\n%s", f.warms, f.logs)
	}
}

func TestLazyWarmEmptiesPrefilledRoots(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	if err := os.MkdirAll(filepath.Join(f.work, "deps"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeFile(t, "deps/planted", "x")
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 1 || len(f.rootSeen) != 0 {
		t.Fatalf("warms %d, root held %v when warm started", f.warms, f.rootSeen)
	}
}

func TestLazyWarmNeverDeletesCommittedAgentWork(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	if err := os.MkdirAll(filepath.Join(f.work, "deps"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.writeFile(t, "deps/mine.txt", "agent work")
	testutil.Git(t, f.work, "add", "-f", "deps/mine.txt")
	testutil.Git(t, f.work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "agent")
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if b, err := os.ReadFile(filepath.Join(f.work, "deps/mine.txt")); err != nil || string(b) != "agent work" {
		t.Fatalf("the agent's committed file is %q, %v", b, err)
	}
}

func TestLazyWarmEntryNotWrittenAtEnd(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	f.saved = nil
	f.r.writeback(context.Background())
	if len(f.saved) != 0 {
		t.Fatalf("an entry whose warm ran was written at the end: %v", f.saved)
	}
}

func TestLazyWarmSkippedEntryWrittenAtEnd(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.writeFile(t, "stray.txt", "x")
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	f.r.writeback(context.Background())
	if f.warms != 0 || len(f.saved) != 1 {
		t.Fatalf("warms %d saved %v; want the skipped entry written at the end", f.warms, f.saved)
	}
}

func TestLazyWarmNeverInARebaseRun(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.r.rebase = true
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 0 || len(f.restored) != 1 {
		t.Fatalf("warms %d restored %v", f.warms, f.restored)
	}
}

func (r *run) lazyStartKey(i int) string { return r.lazy[i].startKey }

func TestLazyEntryWithNoKeyFileIsSkippedAtBootstrap(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{Key: []string{"missing.lock"}})
	f.bootstrap()
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if len(f.restored) != 0 || len(f.r.lazy) != 0 || !strings.Contains(f.logs.String(), "no key file") {
		t.Fatalf("restored %v, lazy %d; logs:\n%s", f.restored, len(f.r.lazy), f.logs)
	}
}

func TestLazyWarmSkippedOnAHiddenEdit(t *testing.T) {
	for name, hide := range map[string]func(t *testing.T, f *lazyFix){
		"skip-worktree": func(t *testing.T, f *lazyFix) {
			testutil.Git(t, f.work, "update-index", "--skip-worktree", "build.sh")
			f.writeFile(t, "build.sh", "edited\n")
		},
		"assume-unchanged": func(t *testing.T, f *lazyFix) {
			testutil.Git(t, f.work, "update-index", "--assume-unchanged", "build.sh")
			f.writeFile(t, "build.sh", "edited\n")
		},
		"core.worktree": func(t *testing.T, f *lazyFix) {
			pristine := t.TempDir()
			testutil.Git(t, f.work, "--work-tree="+pristine, "checkout", "-q", "-f", "HEAD", "--", ".")
			testutil.Git(t, f.work, "config", "core.worktree", pristine)
			f.writeFile(t, "build.sh", "edited\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLazyFix(t, warmEntry1())
			f.bootstrap()
			f.writeFile(t, "build.sh", "make\n")
			testutil.Git(t, f.work, "add", "build.sh")
			testutil.Git(t, f.work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "script")
			f.r.startSHA = strings.TrimSpace(testutil.Git(t, f.work, "rev-parse", "HEAD"))
			hide(t, f)
			f.r.lazyRestore(context.Background(), []string{"app-a"})
			if f.warms != 0 {
				t.Fatalf("warm ran over a hidden edit; logs:\n%s", f.logs)
			}
		})
	}
}

func TestLazyBoundIsCappedByTheFinalizeDeadline(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	f.bootstrap()
	f.r.budget.Total = f.r.budget.Reserve + 50*time.Millisecond
	prevB := restoreBound
	restoreBound = func(time.Duration) time.Duration { return time.Minute }
	defer func() { restoreBound = prevB }()
	restoreCache = func(ctx context.Context, _ *cache.Store, _ string, _ []cache.Root) (bool, error) {
		<-ctx.Done()
		return false, ctx.Err()
	}
	start := time.Now()
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("restore ran %v past the finalize deadline", d)
	}
}

func TestLazyWarmSurvivesAShortVerifyContext(t *testing.T) {
	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.r.runCtx = context.Background()
	vctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.r.lazyRestore(vctx, []string{"app-a"})
	if f.warms != 1 {
		t.Fatalf("warms %d; logs:\n%s", f.warms, f.logs)
	}
}

func TestLazyCancelledRunLogsItsCause(t *testing.T) {
	f := newLazyFix(t, config.CacheEntry{})
	second := f.r.wf.Cache[0]
	second.Paths = []string{"deps2"}
	f.r.wf.Cache = append(f.r.wf.Cache, second)
	f.bootstrap()
	rctx, cancel := context.WithCancel(context.Background())
	f.r.runCtx = rctx
	restoreCache = func(context.Context, *cache.Store, string, []cache.Root) (bool, error) {
		cancel()
		return false, nil
	}
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if !strings.Contains(f.logs.String(), "the run ended") || strings.Contains(f.logs.String(), "time bound was reached") {
		t.Fatalf("logs:\n%s", f.logs)
	}
}
