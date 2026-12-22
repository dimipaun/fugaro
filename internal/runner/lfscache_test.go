package runner

//fugaro:labels core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

var lfsGraphs = []string{"graph one\n", "graph two, larger\n"}

func lfsOid(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// lfsFixture is a blobless clone of a remote whose tree holds two LFS
// pointers (g0.bin, g1.bin), and a run whose bucket is the cache.
func lfsFixture(t *testing.T) (*run, *gitops.Repo, *bytes.Buffer) {
	return lfsFixtureWith(t, nil)
}

func lfsPointerText(oid string, size int) string {
	return fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", oid, size)
}

// lfsFixtureWith is lfsFixture with extra files in the remote's tree.
func lfsFixtureWith(t *testing.T, extra map[string]string) (*run, *gitops.Repo, *bytes.Buffer) {
	t.Helper()
	testutil.IsolateGit(t)
	files := map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n", "README.md": "hi\n"}
	for i, g := range lfsGraphs {
		files[fmt.Sprintf("g%d.bin", i)] = lfsPointerText(lfsOid(g), len(g))
	}
	for k, v := range extra {
		files[k] = v
	}
	remote := testutil.NewRemote(t, files)
	testutil.Git(t, remote, "config", "uploadpack.allowFilter", "true")
	repo, err := gitops.CloneBlobless(context.Background(), filepath.Join(t.TempDir(), "repo"), "file://"+remote, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	bucket := blobx.Wrap(memblob.OpenBucket(nil))
	var log bytes.Buffer
	r := &run{d: Deps{Bucket: bucket, CacheRoot: "cache2/", Store: runstore.Open(bucket.Bucket, "acme/app", "run1"), Log: NewLogger(&log)}}
	return r, repo, &log
}

func lfsKey(oid string) string { return "cache2/acme/app/_lfs/" + oid }

func lfsLocal(repo *gitops.Repo, oid string) string {
	return filepath.Join(repo.Dir, ".git", "lfs", "objects", oid[:2], oid[2:4], oid)
}

func putLFS(t *testing.T, r *run, oid, body string) {
	t.Helper()
	if err := r.d.Bucket.WriteAll(context.Background(), lfsKey(oid), []byte(body), nil); err != nil {
		t.Fatal(err)
	}
}

func writeLocalLFS(t *testing.T, repo *gitops.Repo, oid, body string) {
	t.Helper()
	p := lfsLocal(repo, oid)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func oidsOf(ps []lfsPointer) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.oid)
	}
	return out
}

// TestLFSCacheRestoresVerified: a cached object whose bytes match its oid is
// placed in .git/lfs/objects before checkout, and git-lfs's smudge then uses it
// with no LFS server to reach. Only the object it did not restore is left to
// save.
//
// Mutation (run, restore): make restoreLFS return before reading the bucket and
// the object is absent.
func TestLFSCacheRestoresVerified(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	oid0, oid1 := lfsOid(lfsGraphs[0]), lfsOid(lfsGraphs[1])
	putLFS(t, r, oid0, lfsGraphs[0])
	pending := r.restoreLFS(context.Background(), repo, "main")
	got, err := os.ReadFile(lfsLocal(repo, oid0))
	if err != nil || string(got) != lfsGraphs[0] {
		t.Fatalf("restored object = %q, %v; want %q", got, err, lfsGraphs[0])
	}
	if ids := oidsOf(pending); len(ids) != 1 || ids[0] != oid1 {
		t.Errorf("pending = %v, want [%s]", ids, oid1)
	}
	if _, err := exec.LookPath("git-lfs"); err != nil {
		return
	}
	// g1's object is local too, so the smudge needs no transfer at all.
	writeLocalLFS(t, repo, oid1, lfsGraphs[1])
	testutil.Git(t, repo.Dir, "-c", "filter.lfs.process=git-lfs filter-process", "-c", "filter.lfs.required=true", "checkout", "-q", "-f", "-B", "work", "origin/main")
	if b, err := os.ReadFile(filepath.Join(repo.Dir, "g0.bin")); err != nil || string(b) != lfsGraphs[0] {
		t.Errorf("checked-out g0.bin = %q, %v; want the restored object", b, err)
	}
}

// TestLFSCacheSkipsPoisoned: bytes that do not hash to the oid are never
// restored from the cache and never saved to it.
//
// Mutation (run, restore): drop the oid passed to GetFileExactly and the
// poisoned object is restored; drop the hash check in saveLFS and the poisoned
// local object is saved.
func TestLFSCacheSkipsPoisoned(t *testing.T) {
	r, repo, log := lfsFixture(t)
	oid0, oid1 := lfsOid(lfsGraphs[0]), lfsOid(lfsGraphs[1])
	putLFS(t, r, oid0, "graph ONE\n") // same size: only the hash tells it apart
	pending := r.restoreLFS(context.Background(), repo, "main")
	if _, err := os.Stat(lfsLocal(repo, oid0)); err == nil {
		t.Fatal("a poisoned cached object was restored")
	}
	if !strings.Contains(log.String(), "does not match its oid") {
		t.Errorf("no mismatch line in the log:\n%s", log)
	}
	writeLocalLFS(t, repo, oid0, lfsGraphs[0])
	writeLocalLFS(t, repo, oid1, "graph TWO, larger\n")
	r.saveLFS(context.Background(), repo, pending)
	if ok, _ := r.d.Bucket.Exists(context.Background(), lfsKey(oid1)); ok {
		t.Error("a local object that does not match its oid was saved")
	}
}

// TestLFSCacheSavesNew: after checkout, each object the run did not restore is
// saved under its oid; a restored one is not written again.
//
// Mutation (run, restore): make saveLFS return at once and the new object is
// missing from the bucket.
func TestLFSCacheSavesNew(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	oid0, oid1 := lfsOid(lfsGraphs[0]), lfsOid(lfsGraphs[1])
	putLFS(t, r, oid0, lfsGraphs[0])
	pending := r.restoreLFS(context.Background(), repo, "main")
	writeLocalLFS(t, repo, oid1, lfsGraphs[1])
	r.saveLFS(context.Background(), repo, pending)
	got, err := r.d.Bucket.ReadAll(context.Background(), lfsKey(oid1))
	if err != nil || string(got) != lfsGraphs[1] {
		t.Fatalf("saved object = %q, %v; want %q", got, err, lfsGraphs[1])
	}
	for _, oid := range oidsOf(pending) {
		if oid == oid0 {
			t.Error("the restored object is pending a save")
		}
	}
}

// TestLFSCacheReadFailureCarriesOn: a bucket that cannot be read ends the
// cache, not the run, and the checkout that follows still works; an empty
// cache root skips the cache with one log line.
//
// Mutation (run, restore): make a read failure fatal (panic) or drop the
// empty-root skip, and the assertions fail.
func TestLFSCacheReadFailureCarriesOn(t *testing.T) {
	r, repo, log := lfsFixture(t)
	if err := r.d.Bucket.Close(); err != nil {
		t.Fatal(err)
	}
	if pending := r.restoreLFS(context.Background(), repo, "main"); len(pending) != 0 {
		t.Errorf("pending = %v after a failed read, want none", oidsOf(pending))
	}
	if !strings.Contains(log.String(), "lfs cache read failed") {
		t.Errorf("no read-failure line in the log:\n%s", log)
	}
	if err := repo.CheckoutNewBranch(context.Background(), "main", "fugaro/run1"); err != nil {
		t.Fatalf("checkout after a failed cache read: %v", err)
	}

	r2, repo2, log2 := lfsFixture(t)
	r2.d.CacheRoot = ""
	putLFS(t, r2, lfsOid(lfsGraphs[0]), lfsGraphs[0])
	if pending := r2.restoreLFS(context.Background(), repo2, "main"); len(pending) != 0 {
		t.Errorf("pending = %v with no cache root, want none", oidsOf(pending))
	}
	if n := strings.Count(log2.String(), "lfs cache skipped"); n != 1 {
		t.Errorf("%d skip lines, want 1:\n%s", n, log2)
	}
	if _, err := os.Stat(lfsLocal(repo2, lfsOid(lfsGraphs[0]))); err == nil {
		t.Error("restored with no cache root")
	}
}

// TestLFSCacheReadsOnlyPointerSizedBlobs: a blob under a filter=lfs path that
// is too large to be a pointer is never handed to cat-file --batch, and the
// pointers beside it are still found.
//
// Mutation (run, restore): feed every listed oid to --batch instead of the
// small ones and the large blob's bytes appear in --batch's input.
func TestLFSCacheReadsOnlyPointerSizedBlobs(t *testing.T) {
	big := strings.Repeat("real content, committed before the lfs rule\n", 4096)
	_, repo, _ := lfsFixtureWith(t, map[string]string{"big.bin": big})
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, seen := t.TempDir(), filepath.Join(t.TempDir(), "batch-input")
	script := "#!/bin/sh\nfor a in \"$@\"; do if [ \"$a\" = --batch ]; then tee -a '" + seen + "' | '" + real + "' \"$@\"; exit $?; fi; done\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ptrs, err := lfsPointers(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	if ids := oidsOf(ptrs); len(ids) != 2 {
		t.Errorf("pointers = %v, want g0 and g1", ids)
	}
	input, _ := os.ReadFile(seen)
	bigOid := strings.TrimSpace(testutil.Git(t, repo.Dir, "rev-parse", "FETCH_HEAD:big.bin"))
	if len(input) == 0 || strings.Contains(string(input), bigOid) {
		t.Errorf("cat-file --batch input = %q; want the pointer blobs and never %s", input, bigOid)
	}
}

// TestLFSPointerParse pins what an oid may be: it names a bucket object and a
// local path, so anything but 64 lowercase hex characters, or a pointer at or
// over 1024 bytes, is not a pointer.
//
// Mutation (run, restore): drop the hex check, the length check or the size cap
// in parseLFSPointer and a case fails.
func TestLFSPointerParse(t *testing.T) {
	good := lfsOid("x")
	if p, ok := parseLFSPointer([]byte(lfsPointerText(good, 1))); !ok || p.oid != good || p.size != 1 {
		t.Fatalf("a valid pointer was refused: %+v %v", p, ok)
	}
	for name, oid := range map[string]string{
		"traversal": "../../../../" + good[12:],
		"uppercase": strings.ToUpper(good),
		"short":     good[:63],
		"long":      good + "0",
	} {
		if _, ok := parseLFSPointer([]byte(lfsPointerText(oid, 1))); ok {
			t.Errorf("%s oid %q was accepted", name, oid)
		}
	}
	padded := lfsPointerText(good, 1) + "ext-0-x " + strings.Repeat("a", lfsPointerMax) + "\n"
	if _, ok := parseLFSPointer([]byte(padded)); ok {
		t.Error("a pointer over the 1024-byte cap was accepted")
	}
}

// TestLFSCacheBadOidTouchesNothing: a pointer whose oid would climb out of
// .git/lfs/objects is dropped before any path is built from it.
//
// Mutation (run, restore): accept any oid in parseLFSPointer and a directory
// appears outside .git/lfs/objects.
func TestLFSCacheBadOidTouchesNothing(t *testing.T) {
	bad := "../../../../escape/" + strings.Repeat("a", 45)
	r, repo, _ := lfsFixtureWith(t, map[string]string{"bad.bin": lfsPointerText(bad, 4)})
	if pending := r.restoreLFS(context.Background(), repo, "main"); len(pending) != 2 {
		t.Errorf("pending = %v, want g0 and g1 only", oidsOf(pending))
	}
	if _, err := os.Stat(filepath.Join(repo.Dir, ".git", "lfs", "objects", "..", "..", "..", "..", "escape")); err == nil {
		t.Error("a directory was made from a bad oid")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(repo.Dir), "escape")); err == nil {
		t.Error("a directory was made from a bad oid")
	}
}

// TestLFSCacheSaveIsCreateOnly: a save never overwrites an object already
// cached under that oid.
//
// Mutation (run, restore): pass ifNotExist=false to PutFile and the cached
// object is replaced.
func TestLFSCacheSaveIsCreateOnly(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	oid1 := lfsOid(lfsGraphs[1])
	pending := r.restoreLFS(context.Background(), repo, "main")
	putLFS(t, r, oid1, "graph TWO, larger\n") // another run's save, landed after the restore
	writeLocalLFS(t, repo, oid1, lfsGraphs[1])
	r.saveLFS(context.Background(), repo, pending)
	if got, _ := r.d.Bucket.ReadAll(context.Background(), lfsKey(oid1)); string(got) != "graph TWO, larger\n" {
		t.Errorf("cached object = %q; a save overwrote it", got)
	}
}

// TestLFSCacheRunsNoHooks: the cache's own git calls run with hooks off, so a
// hook in the checkout (here reference-transaction, which a fetch fires) is
// never run by the runner.
//
// Mutation (run, restore): drop the core.hooksPath override in lfsGitEnv and
// the hook's marker appears.
func TestLFSCacheRunsNoHooks(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(repo.Dir, ".git", "hooks", "reference-transaction")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	remote := strings.TrimPrefix(testutil.Git(t, repo.Dir, "remote", "get-url", "origin"), "file://")
	seed := filepath.Join(t.TempDir(), "seed")
	testutil.Git(t, filepath.Dir(seed), "clone", "-q", remote, seed)
	testutil.Git(t, seed, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "move")
	testutil.Git(t, seed, "push", "-q", "origin", "HEAD:refs/heads/main")
	r.restoreLFS(context.Background(), repo, "main")
	if _, err := os.Stat(marker); err == nil {
		t.Error("a checkout hook ran during the cache's fetch")
	}
}

// TestLFSCacheNotInReviewOrEvaluate: review and evaluate checkouts never touch
// the LFS cache; a coding run's does (the control).
//
// Mutation (run, restore): call restoreLFS before the switch in checkoutTree
// and the review and evaluate cases log it.
func TestLFSCacheNotInReviewOrEvaluate(t *testing.T) {
	for _, mode := range []string{"review", "evaluate", "coding"} {
		r, repo, log := lfsFixture(t)
		r.d.CacheRoot = ""
		r.spec = &task.Spec{Ref: "main", RunID: "run1"}
		r.review, r.evaluate = mode == "review", mode == "evaluate"
		if err := r.checkoutTree(context.Background(), repo); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if called := strings.Contains(log.String(), "lfs cache"); called != (mode == "coding") {
			t.Errorf("%s: lfs cache called = %v\n%s", mode, called, log)
		}
	}
}

// A cached object that does not match its oid is deleted, so the save that
// follows the checkout can put the good one back: saves are create-only and
// would otherwise leave it for every later run.
//
// Mutation (run, restore): drop the Delete in restoreLFS and the bucket keeps
// the poisoned bytes.
func TestLFSCacheReplacesMismatchedEntry(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	ctx := context.Background()
	oid0 := lfsOid(lfsGraphs[0])
	putLFS(t, r, oid0, "graph ONE\n")
	pending := r.restoreLFS(ctx, repo, "main")
	if ok, _ := r.d.Bucket.Exists(ctx, lfsKey(oid0)); ok {
		t.Fatal("the mismatched entry was left in the cache")
	}
	writeLocalLFS(t, repo, oid0, lfsGraphs[0])
	writeLocalLFS(t, repo, lfsOid(lfsGraphs[1]), lfsGraphs[1])
	r.saveLFS(ctx, repo, pending)
	if got, _, err := r.d.Bucket.Read(ctx, lfsKey(oid0)); err != nil || string(got) != lfsGraphs[0] {
		t.Fatalf("cached object = %q, %v; want the good bytes", got, err)
	}
}

// The pointer-size cut is exact: a pointer of 1023 bytes is read, one of
// 1024 is not.
//
// Mutation (run, restore): change n < lfsPointerMax to <= and edge1024 is read.
func TestLFSCachePointerSizeBoundary(t *testing.T) {
	pad := func(oid string, n int) string {
		p := lfsPointerText(oid, 5)
		return p + strings.Repeat("x", n-len(p)-1) + "\n"
	}
	o1023, o1024 := lfsOid("edge 1023"), lfsOid("edge 1024")
	_, repo, _ := lfsFixtureWith(t, map[string]string{"edge1023.bin": pad(o1023, 1023), "edge1024.bin": pad(o1024, 1024)})
	ptrs, err := lfsPointers(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	ids := oidsOf(ptrs)
	if !slices.Contains(ids, o1023) || slices.Contains(ids, o1024) {
		t.Errorf("pointers = %v, want the 1023-byte pointer and never the 1024-byte one", ids)
	}
}

// A git whose leftover child keeps the pipes open does not hang the cache:
// WaitDelay ends the wait.
//
// Mutation (run, restore): drop cmd.WaitDelay and the call waits for the child.
func TestLFSGitWaitDelay(t *testing.T) {
	_, repo, _ := lfsFixture(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 20 &\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := lfsWaitDelay
	lfsWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() { lfsWaitDelay = old })
	start := time.Now()
	_, _ = lfsGit(context.Background(), repo, nil, "status")
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("lfsGit waited %v for a leftover child", d)
	}
}

// The cache is bounded by the caller's context: one already over reads and
// restores nothing, and the checkout goes on.
func TestLFSCacheStopsWithItsContext(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	putLFS(t, r, lfsOid(lfsGraphs[0]), lfsGraphs[0])
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if pending := r.restoreLFS(ctx, repo, "main"); pending != nil {
		t.Fatalf("pending = %v, want nothing from an expired context", pending)
	}
	if _, err := os.Stat(lfsLocal(repo, lfsOid(lfsGraphs[0]))); err == nil {
		t.Fatal("an object was restored after the context ended")
	}
}

// A forged pointer's size must not wipe a good shared entry: only a hash
// mismatch deletes, never the size limit (ErrTooLarge).
//
// Mutation (run, restore): delete on ErrTooLarge too and the entry is gone.
func TestLFSCacheForgedPointerSizeDeletesNothing(t *testing.T) {
	forged := lfsPointerText(lfsOid(lfsGraphs[1]), 3)
	r, repo, _ := lfsFixtureWith(t, map[string]string{"a-forged.bin": forged})
	ctx := context.Background()
	oid1 := lfsOid(lfsGraphs[1])
	putLFS(t, r, oid1, lfsGraphs[1])
	r.restoreLFS(ctx, repo, "main")
	if ok, _ := r.d.Bucket.Exists(ctx, lfsKey(oid1)); !ok {
		t.Fatal("a forged pointer size deleted a good cache entry")
	}
}

func lfsGCSRun(t *testing.T, r *run) {
	t.Helper()
	b := gcpfake.NewGCS(t).Bucket(t, "runs")
	r.d.Bucket = b
	r.d.Store = runstore.Open(b.Bucket, "acme/app", "run1")
}

// On a driver with generations the entry is deleted at the generation the
// read found wrong.
//
// Mutation (run, restore): skip dropPoisoned and the entry stays.
func TestLFSCacheDeletesAMismatchedEntryAtItsGeneration(t *testing.T) {
	r, repo, _ := lfsFixture(t)
	lfsGCSRun(t, r)
	ctx := context.Background()
	oid0 := lfsOid(lfsGraphs[0])
	if _, err := r.d.Bucket.Create(ctx, lfsKey(oid0), []byte("graph ONE\n"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	r.restoreLFS(ctx, repo, "main")
	if ok, _ := r.d.Bucket.Exists(ctx, lfsKey(oid0)); ok {
		t.Fatal("the mismatched entry was left in the cache")
	}
}

// A generation that moved since the read is a good copy written meanwhile.
//
// Mutation (run, restore): delete without the generation and the good copy goes.
func TestLFSCacheLeavesAMovedGeneration(t *testing.T) {
	r, _, _ := lfsFixture(t)
	lfsGCSRun(t, r)
	ctx := context.Background()
	oid0 := lfsOid(lfsGraphs[0])
	old, err := r.d.Bucket.Create(ctx, lfsKey(oid0), []byte("graph ONE\n"), "application/octet-stream")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.Bucket.ReplaceIf(ctx, lfsKey(oid0), []byte(lfsGraphs[0]), old, []byte("graph ONE\n")); err != nil {
		t.Fatal(err)
	}
	r.dropPoisoned(ctx, oid0, old)
	if ok, _ := r.d.Bucket.Exists(ctx, lfsKey(oid0)); !ok {
		t.Fatal("a moved generation was deleted")
	}
}

// A hung git ends with the cache's own bound, and the checkout goes on.
func TestLFSCacheTimesOut(t *testing.T) {
	r, repo, log := lfsFixture(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	oldB, oldW := lfsCacheBound, lfsWaitDelay
	lfsCacheBound, lfsWaitDelay = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { lfsCacheBound, lfsWaitDelay = oldB, oldW })
	start := time.Now()
	if pending := r.restoreLFS(context.Background(), repo, "main"); pending != nil {
		t.Fatalf("pending = %v", pending)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("restoreLFS ran %v past its bound", d)
	}
	if !strings.Contains(log.String(), "lfs cache skipped") {
		t.Errorf("no skip line:\n%s", log)
	}
}
