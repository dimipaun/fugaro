package runner

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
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

// A finding on own.txt, which only a person changed, is set aside; something
// happens; a later round repeats it.
func TestAPersonFindingRepeated(t *testing.T) {
	const own = "one\ntwo\nthree\nfour\nfive\n"
	onBase := func(t *testing.T, g *roRig) {
		testutil.Git(t, g.dir, "checkout", "--quiet", "main")
		g.commit(t, map[string]string{"own.txt": "base\n" + own})
		testutil.Git(t, g.dir, "checkout", "--quiet", roBranch)
	}
	for _, tc := range []struct {
		name  string
		does  func(t *testing.T, g *roRig)
		log   string
		taken int
		want  runstore.TriageSource
	}{
		{"nothing happened", func(*testing.T, *roRig) {}, "", 1, runstore.TriageSourcePerson},
		// Only the search for moved files reads what a file holds.
		{"the search for moved files fails, after an edit", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "run\n"})
			id := testutil.Git(t, g.dir, "rev-parse", "HEAD:new.txt")
			if err := os.Remove(filepath.Join(g.dir, ".git", "objects", id[:2], id[2:])); err != nil {
				t.Fatal(err)
			}
		}, "--find-copies-harder", 0, runstore.TriageSourcePerson},
		{"git is out of time", func(t *testing.T, _ *roRig) {
			was := personFilesTimeout
			personFilesTimeout = time.Nanosecond
			t.Cleanup(func() { personFilesTimeout = was })
		}, "deadline exceeded", 0, runstore.TriageSourcePerson},
		{"the run committed an edit", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "run\n"})
			testutil.Git(t, g.dir, "commit", "--quiet", "--amend", "-m", "Edit\n\nFugaro-Run: this-run")
		}, "", 0, runstore.TriageSourceTable},
		{"a person's late commit was pulled in", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "late\n"})
		}, "", 0, runstore.TriageSourcePerson},
		{"a commit of another run was pulled in", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "late\n"})
			testutil.Git(t, g.dir, "commit", "--quiet", "--amend", "-m", "Edit\n\nFugaro-Run: another-run")
		}, "", 0, runstore.TriageSourcePerson},
		{"the run left an edit", func(t *testing.T, g *roRig) {
			testutil.WriteFiles(t, g.dir, map[string]string{"own.txt": own + "run\n"})
		}, "", 0, runstore.TriageSourceTable},
		{"the base merged in changed the file too", func(t *testing.T, g *roRig) {
			onBase(t, g)
			testutil.Git(t, g.dir, "merge", "--quiet", "--no-edit", "main")
		}, "", 0, runstore.TriageSourcePerson},
		{"the branch was rebased", func(t *testing.T, g *roRig) {
			onBase(t, g)
			testutil.Git(t, g.dir, "rebase", "--quiet", "main")
		}, "", 0, runstore.TriageSourcePerson},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRORig(t)
			testutil.Git(t, g.dir, "checkout", "--quiet", "main")
			base := g.commit(t, map[string]string{"own.txt": own})
			testutil.Git(t, g.dir, "checkout", "--quiet", "-B", roBranch)
			g.commit(t, map[string]string{"run.txt": "a\nb\nc\n"})
			person := g.commit(t, map[string]string{"own.txt": own + "person\n", "new.txt": "new\n"})
			g.r.follow = &followState{startSHA: person, baseSHA: base, personCommits: []string{person}}
			g.r.rec.RunID = "this-run"
			f := Finding{File: "own.txt", Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
			v := Verdict{Verdict: "ship", Findings: []Finding{f}}
			if _, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, v); taken != 1 {
				t.Fatalf("%d findings set aside, want 1", taken)
			}
			tc.does(t, g)
			got, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, v)
			if taken != tc.taken || len(got.Findings) != 1-tc.taken {
				t.Fatalf("%d set aside and %+v left, want %d set aside", taken, got.Findings, tc.taken)
			}
			if !strings.Contains(g.logs.String(), tc.log) {
				t.Errorf("the log does not name %q:\n%s", tc.log, g.logs)
			}
			if d := g.r.rec.Deferred; d == nil || len(d.Findings) != 1 || d.Findings[0].Source != tc.want {
				t.Errorf("deferred = %+v, want source %s", d, tc.want)
			}
			if len(g.r.openPersonFindings()) == 0 {
				t.Error("the finding is no longer open")
			}
		})
	}
}
