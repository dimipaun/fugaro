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
	"strings"
	"testing"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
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
	t.Helper()
	testutil.IsolateGit(t)
	files := map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n", "README.md": "hi\n"}
	for i, g := range lfsGraphs {
		files[fmt.Sprintf("g%d.bin", i)] = fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", lfsOid(g), len(g))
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
