package runner

import (
	"maps"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestPersonFilesAndMixedFileIsHandled reads the files only a person's commits
// changed through merges, renames and an uncommitted edit. Files
// that must not count as copies of each other hold their own text.
func TestPersonFilesAndMixedFileIsHandled(t *testing.T) {
	g := newRORig(t)
	git := func(args ...string) string { return testutil.Git(t, g.dir, args...) }
	var list []string
	person := func(files map[string]string) { list = append(list, g.commit(t, files)) }

	g.commit(t, map[string]string{"run.txt": "one\ntwo\nthree\n", "both.txt": "run\n"})
	person(map[string]string{"own.txt": "own\n", "clash.txt": "p\n", "ours.txt": "p\n", "both.txt": "p\n", "dirty.txt": "p\n"})
	git("mv", "run.txt", "moved.txt")
	person(nil)
	git("mv", "own.txt", "own2.txt")
	person(nil)

	// The base moves on: a file of its own, and two the person changed too.
	git("checkout", "--quiet", "main")
	base := g.commit(t, map[string]string{"base.txt": "b\n", "clash.txt": "b\n", "ours.txt": "b\n"})
	git("checkout", "--quiet", roBranch)
	git("merge", "--quiet", "--no-commit", "-X", "ours", "main")
	testutil.WriteFiles(t, g.dir, map[string]string{"clash.txt": "resolved\n"})
	g.commit(t, nil)
	// After the merge the person changes a file that only the base had.
	person(map[string]string{"base.txt": "changed\n"})

	// The person's own topic branch, merged with a merge commit.
	git("checkout", "--quiet", "-b", "topic")
	person(map[string]string{"topic.txt": "topic\n"})
	git("checkout", "--quiet", roBranch)
	git("merge", "--quiet", "--no-ff", "--no-edit", "topic")
	testutil.WriteFiles(t, g.dir, map[string]string{"dirty.txt": "run\n"})

	g.r.follow = &followState{startSHA: git("rev-parse", "HEAD"), baseSHA: base, personCommits: list}
	got, err := g.r.personFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, []string{"base.txt", "own.txt", "own2.txt", "topic.txt"}) {
		t.Fatalf("files only a person changed = %q", names)
	}
}
