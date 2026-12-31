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

// A read of git that fails, or runs out of time, keeps the finding in the round
// and takes back what an earlier round set aside.
func TestAPersonFindingWhenGitFails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails func(t *testing.T, g *roRig)
		log   string
		taken int
	}{
		{"nothing fails", func(*testing.T, *roRig) {}, "", 1},
		// Only the search for moved files reads what a file holds.
		{"the search for moved files", func(t *testing.T, g *roRig) {
			id := testutil.Git(t, g.dir, "rev-parse", "HEAD:own.txt")
			if err := os.Remove(filepath.Join(g.dir, ".git", "objects", id[:2], id[2:])); err != nil {
				t.Fatal(err)
			}
		}, "--find-copies-harder", 0},
		{"out of time", func(t *testing.T, _ *roRig) {
			was := personFilesTimeout
			personFilesTimeout = time.Nanosecond
			t.Cleanup(func() { personFilesTimeout = was })
		}, "deadline exceeded", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRORig(t)
			g.commit(t, map[string]string{"run.txt": "one\ntwo\nthree\n"})
			person := g.commit(t, map[string]string{"own.txt": "own\n"})
			g.r.follow = &followState{startSHA: person, baseSHA: g.start, personCommits: []string{person}}
			f := Finding{File: "own.txt", Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
			v := Verdict{Verdict: "ship", Findings: []Finding{f}}
			if _, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, v); taken != 1 {
				t.Fatalf("%d findings set aside, want 1", taken)
			}
			tc.fails(t, g)
			got, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, v)
			if taken != tc.taken || len(got.Findings) != 1-tc.taken {
				t.Fatalf("%d set aside and %+v left, want %d set aside", taken, got.Findings, tc.taken)
			}
			want := runstore.TriageSourcePerson
			if tc.taken == 0 {
				want = runstore.TriageSourceTable
				if logs := g.logs.String(); !strings.Contains(logs, "the round keeps every finding") || !strings.Contains(logs, tc.log) {
					t.Errorf("the log does not say why:\n%s", g.logs)
				}
			}
			if d := g.r.rec.Deferred; d == nil || len(d.Findings) != 1 || d.Findings[0].Source != want {
				t.Errorf("deferred = %+v, want source %s", d, want)
			}
			if open := g.r.openPersonFindings(); len(open) == 0 {
				t.Error("the finding is no longer open")
			}
		})
	}
}
