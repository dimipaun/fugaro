package gitops

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestChangedPathsIgnoresCheckoutDiffConfig: the agent writes the checkout's
// .git/config, and diff.ignoreSubmodules=all drops a submodule path out of a
// --name-only read, hiding a change a shard's changed glob names. The read
// pins --ignore-submodules=none against that config (F22): git's own diff
// answers nothing here, and ChangedPaths answers the path all the same.
func TestChangedPathsIgnoresCheckoutDiffConfig(t *testing.T) {
	repo, _ := setup(t)
	// Two commits, so the gitlink can move from one SHA to the other.
	testutil.WriteFiles(t, repo.Dir, map[string]string{"one.txt": "one\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "one")
	sha1 := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"one.txt": "two\n"})
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-am", "two")
	sha2 := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")

	// The base: a gitlink at sha1. HEAD: a gitlink at sha2, so the submodule
	// path changed.
	testutil.Git(t, repo.Dir, "update-index", "--add", "--cacheinfo", "160000,"+sha1+",sub")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the submodule at the base")
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.Git(t, repo.Dir, "update-index", "--add", "--cacheinfo", "160000,"+sha2+",sub")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the submodule moved")

	testutil.Git(t, repo.Dir, "config", "diff.ignoreSubmodules", "all")

	// The checkout's config is what git reads, and it hides the path.
	if got, err := repo.git(ctx, "diff", "--name-only", base, "HEAD"); err != nil || got != "" {
		t.Fatalf("with diff.ignoreSubmodules=all, git's own diff = %q, %v; want nothing", got, err)
	}
	got, err := repo.ChangedPaths(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"sub"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedPaths = %v, want %v", got, want)
	}
}

// TestChangedPathsIgnoresReplacementRefs: a refs/replace/<from> the agent
// plants in the checkout the agent writes would substitute the base commit
// with one whose tree matches HEAD, emptying the change and selecting no shard.
// --no-replace-objects keeps the read on the base it was frozen at, so the
// change stands. Mutation (drop the flag): git reads the replacement and this
// test fails on an empty answer.
func TestChangedPathsIgnoresReplacementRefs(t *testing.T) {
	repo, _ := setup(t)
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the base")
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"b.txt": "b\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the change")

	testutil.Git(t, repo.Dir, "replace", base, "HEAD")

	// The checkout's replacement ref is what git reads: base now resolves to
	// HEAD, so a two-tree diff between them is empty.
	if got, err := repo.git(ctx, "diff", "--name-only", base, "HEAD"); err != nil || got != "" {
		t.Fatalf("with a refs/replace on the base, git's own diff = %q, %v; want nothing", got, err)
	}
	got, err := repo.ChangedPaths(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedPaths = %v, want %v", got, want)
	}
}

// TestChangedPathsIgnoresCommitGraph: git reads a commit's tree from the
// checkout's commit-graph when one is present, and the agent writes that store.
// A forged .git/objects/info/commit-graph recording the base commit with HEAD's
// tree empties the two-tree diff — selecting no shard and passing the run with
// no tests — and --no-replace-objects does not disable the graph. ChangedPaths
// turns core.commitGraph off, so the trees come from the commit objects the
// frozen SHA names. Mutation (drop -c core.commitGraph=false): the forged graph
// is read and this test fails on an empty answer.
func TestChangedPathsIgnoresCommitGraph(t *testing.T) {
	repo, _ := setup(t)
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the base")
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"b.txt": "b\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the change")

	testutil.Git(t, repo.Dir, "commit-graph", "write", "--reachable")
	baseTree := testutil.Git(t, repo.Dir, "rev-parse", base+"^{tree}")
	headTree := testutil.Git(t, repo.Dir, "rev-parse", "HEAD^{tree}")
	forgeCommitGraph(t, filepath.Join(repo.Dir, ".git", "objects", "info", "commit-graph"), baseTree, headTree)

	// git reads the forged graph: the base now reads with HEAD's tree, so a
	// two-tree diff between them is empty.
	if got, err := repo.git(ctx, "diff", "--name-only", base, "HEAD"); err != nil || got != "" {
		t.Fatalf("with the forged commit-graph, git's own diff = %q, %v; want nothing", got, err)
	}
	got, err := repo.ChangedPaths(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedPaths = %v, want %v", got, want)
	}
}

// TestChangedPathsTwoTree: a graft written after the base was taken makes the
// base commit read with HEAD as its parent, so the merge base of the base and
// HEAD is HEAD and a base...HEAD diff between them is empty — the run would
// look change-free and select no shard. ChangedPaths is a two-tree diff of the
// two commits themselves, so the graft is not consulted and the change stands.
func TestChangedPathsTwoTree(t *testing.T) {
	repo, _ := setup(t)
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the base")
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"b.txt": "b\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the change")
	head := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")

	info := filepath.Join(repo.Dir, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(info, "grafts"), []byte(base+" "+head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The graft fools a merge-base read: base...HEAD is empty against it.
	if got, err := repo.git(ctx, "diff", "--name-only", base+"...HEAD"); err != nil || got != "" {
		t.Fatalf("base...HEAD under the graft = %q, %v; want nothing", got, err)
	}
	got, err := repo.ChangedPaths(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"b.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ChangedPaths = %v, want %v", got, want)
	}
}

// TestChangedPathsUnreadable: a change that cannot be read is an error, not an
// empty answer — an empty change would select no shard and let the run pass —
// and anything but a full commit SHA is refused before git sees it.
func TestChangedPathsUnreadable(t *testing.T) {
	repo, _ := setup(t)
	if paths, err := repo.ChangedPaths(ctx, strings.Repeat("0", 40)); err == nil {
		t.Fatalf("from an unreadable SHA gave %v, want an error", paths)
	}
	for _, from := range []string{"", "HEAD", "origin/main", "-x", "HEAD~1", "main..HEAD"} {
		if _, err := repo.ChangedPaths(ctx, from); err == nil {
			t.Errorf("from %q was accepted, want a refusal", from)
		}
	}
}

// TestMergeBaseIsAFullSHA: the merge base bootstrap freezes (F21) comes back
// as a full commit SHA, and an input git could read as an option or a revision
// expression is refused.
func TestMergeBaseIsAFullSHA(t *testing.T) {
	repo, _ := setup(t)
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the head")
	head := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")

	got, err := repo.MergeBase(ctx, base, head)
	if err != nil {
		t.Fatal(err)
	}
	if got != base {
		t.Fatalf("MergeBase = %q, want %q", got, base)
	}
	for _, a := range []string{"", "-x", "HEAD~1", "main..HEAD"} {
		if _, err := repo.MergeBase(ctx, a, head); err == nil {
			t.Errorf("MergeBase(%q, ...) was accepted, want a refusal", a)
		}
	}
}

// forgeCommitGraph rewrites the commit-graph at path so the commit whose tree
// is from reads with the tree of to, then fixes the file's trailing checksum
// so git accepts it — the commit-graph forgery F22 is about.
func forgeCommitGraph(t *testing.T, path, from, to string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fromBytes, err := hex.DecodeString(from)
	if err != nil {
		t.Fatal(err)
	}
	toBytes, err := hex.DecodeString(to)
	if err != nil {
		t.Fatal(err)
	}
	if len(fromBytes) != len(toBytes) {
		t.Fatalf("tree oids differ in length: %d vs %d", len(fromBytes), len(toBytes))
	}
	if n := bytes.Count(data, fromBytes); n != 1 {
		t.Fatalf("the tree oid %s occurs %d times in the commit-graph, want 1", from, n)
	}
	copy(data[bytes.Index(data, fromBytes):], toBytes)
	n := len(fromBytes)
	switch n {
	case sha1.Size:
		sum := sha1.Sum(data[:len(data)-n])
		copy(data[len(data)-n:], sum[:])
	case sha256.Size:
		sum := sha256.Sum256(data[:len(data)-n])
		copy(data[len(data)-n:], sum[:])
	default:
		t.Fatalf("unexpected object id length %d", n)
	}
	// git writes the graph read-only on some versions; replace the file, not its bytes.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// ChangedPathsBetween reads the range up to the commit it is given, not
// HEAD: a checkpoint judges the tip it pushes, wherever HEAD is.
func TestChangedPathsBetweenIgnoresHEAD(t *testing.T) {
	repo, _ := setup(t)
	start := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"tip.txt": "tip\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "tip")
	tip := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.Git(t, repo.Dir, "checkout", "--quiet", "--detach", start)
	got, err := repo.ChangedPathsBetween(t.Context(), start, tip)
	if err != nil || !reflect.DeepEqual(got, []string{"tip.txt"}) {
		t.Fatalf("ChangedPathsBetween = %q, %v", got, err)
	}
	if _, err := repo.ChangedPathsBetween(t.Context(), start, "main"); err == nil {
		t.Fatal("a branch name was accepted as the end of the range")
	}
}

// RestorePaths refuses a gitlink rather than removing it: its entry is in
// the tree although no object backs it, so an existence test on the object
// would read it as absent and delete the submodule.
func TestRestorePathsGitlink(t *testing.T) {
	repo, _ := setup(t)
	const absent = "1111111111111111111111111111111111111111"
	testutil.Git(t, repo.Dir, "update-index", "--add", "--cacheinfo", "160000,"+absent+",sub")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "a submodule")
	start := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.Git(t, repo.Dir, "update-index", "--cacheinfo", "160000,"+strings.Repeat("2", 40)+",sub")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "move it")
	err := repo.RestorePaths(t.Context(), start, "restore", []string{"sub"})
	if err == nil || !strings.Contains(err.Error(), "submodule") {
		t.Fatalf("RestorePaths = %v, want a submodule refusal", err)
	}
}

// A graft the agent writes cannot move the merge base: it would make the
// base's later commit the fork point and so excuse a revert as the base's.
func TestMergeBaseIgnoresGrafts(t *testing.T) {
	repo, _ := setup(t)
	fork := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"base.txt": "base\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "base moves on")
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.Git(t, repo.Dir, "checkout", "--quiet", "--detach", fork)
	testutil.WriteFiles(t, repo.Dir, map[string]string{"pr.txt": "pr\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "the pull request")
	head := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo.Dir, ".git", "info", "grafts"), []byte(head+" "+base+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.MergeBase(t.Context(), head, base); err != nil || got != fork {
		t.Fatalf("MergeBase = %s, %v; want the fork %s", got, err, fork)
	}
}

// ShowFile reads the object the commit holds, not a refs/replace stand-in
// the agent planted: a replaced fugaro.yaml would switch the read-only
// guard off.
func TestShowFileIgnoresReplaceRefs(t *testing.T) {
	repo, _ := setup(t)
	testutil.WriteFiles(t, repo.Dir, map[string]string{"cfg.yaml": "real\n"})
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "cfg")
	real := testutil.Git(t, repo.Dir, "rev-parse", "HEAD:cfg.yaml")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"forged.txt": "forged\n"})
	forged := testutil.Git(t, repo.Dir, "hash-object", "-w", "forged.txt")
	testutil.Git(t, repo.Dir, "replace", real, forged)
	if got, err := repo.ShowFile(t.Context(), "HEAD", "cfg.yaml"); err != nil || string(got) != "real\n" {
		t.Fatalf("ShowFile = %q, %v", got, err)
	}
}
