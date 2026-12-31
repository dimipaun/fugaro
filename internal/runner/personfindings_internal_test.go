package runner

import (
	"maps"
	"os"
	"os/exec"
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

// A finding first raised on a.txt or own.txt, after the run did something.
func TestUnfiledReasons(t *testing.T) {
	const own = "one\ntwo\nthree\nfour\nfive\n"
	stamp := "\n\nFugaro-Run: this-run"
	git := func(t *testing.T, g *roRig, args ...string) string { return testutil.Git(t, g.dir, args...) }
	// ours commits as a run does, its trailer on.
	ours := func(t *testing.T, g *roRig, files map[string]string) {
		g.commit(t, files)
		git(t, g, "commit", "--quiet", "--amend", "-m", "Edit"+stamp)
	}
	onBase := func(t *testing.T, g *roRig, files map[string]string) {
		git(t, g, "checkout", "--quiet", "main")
		g.commit(t, files)
		git(t, g, "checkout", "--quiet", roBranch)
	}
	// rebase puts the run's trailer on what it carries over, as its hook does.
	rebase := func(t *testing.T, g *roRig) {
		onBase(t, g, map[string]string{"base.txt": "b\n"})
		git(t, g, "rebase", "--quiet", "main", "--exec", `git commit --quiet --amend --no-edit --trailer "Fugaro-Run: this-run"`)
	}
	merge := func(t *testing.T, g *roRig, edits map[string]string) {
		onBase(t, g, map[string]string{"base.txt": "b\n"})
		git(t, g, "merge", "--quiet", "--no-commit", "--no-ff", "main")
		testutil.WriteFiles(t, g.dir, edits)
		git(t, g, "add", "-A")
		git(t, g, "commit", "--quiet", "-m", "Merge"+stamp)
	}
	// failing makes every git command that has word among its arguments fail.
	failing := func(word string) func(*testing.T, *roRig) {
		return func(t *testing.T, g *roRig) {
			ours(t, g, map[string]string{"run.txt": "edit\n"})
			real, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			bin := t.TempDir()
			script := "#!/bin/sh\ncase \" $* \" in *\" " + word + " \"*) echo refused >&2; exit 2;; esac\nexec '" + real + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
	nothing := func(*testing.T, *roRig) {}
	for _, tc := range []struct {
		name   string
		does   func(t *testing.T, g *roRig)
		edit   func(f *Finding, fu *followState)
		reason string
	}{
		{"nothing happened", nothing, nil, personUnfiledReason},
		{"a rebase", rebase, nil, personUnfiledReason},
		{"a rebase, then the run's edit", func(t *testing.T, g *roRig) {
			rebase(t, g)
			ours(t, g, map[string]string{"own.txt": own + "run\n"})
		}, nil, ""},
		{"a rebase, then the run's edit of another file", func(t *testing.T, g *roRig) {
			rebase(t, g)
			ours(t, g, map[string]string{"run.txt": "edit\n"})
		}, nil, personUnfiledReason},
		{"a merge", func(t *testing.T, g *roRig) { merge(t, g, nil) }, nil, personUnfiledReason},
		{"a merge with the run's edit in it", func(t *testing.T, g *roRig) { merge(t, g, map[string]string{"own.txt": own + "run\n"}) }, nil, ""},
		{"no person's commit, and git fails", failing("log"), func(_ *Finding, fu *followState) { fu.personCommits = nil }, ""},
		{"git log fails", failing("log"), nil, unreadUnfiledReason},
		{"the ancestry cannot be read", failing("--is-ancestor"), nil, unreadUnfiledReason},
		{"the working tree cannot be read", failing("ls-files"), nil, unreadUnfiledReason},
		{"set aside before, now security", nothing, func(f *Finding, fu *followState) {
			fu.personFindings = []Finding{*f}
			f.Class = string(rigor.Security)
		}, ""},
		{"set aside before, now data loss", nothing, func(f *Finding, fu *followState) {
			fu.personFindings = []Finding{*f}
			f.Class = string(rigor.DataLoss)
		}, ""},
		{"set aside before, now impact 5", nothing, func(f *Finding, fu *followState) {
			fu.personFindings = []Finding{*f}
			f.Impact = 5
		}, ""},
		{"set aside before, now the owner's", nothing, func(f *Finding, fu *followState) {
			fu.personFindings = []Finding{*f}
			f.NeedsOwner = true
		}, ""},
		{"set aside before, now with no scope", nothing, func(f *Finding, fu *followState) {
			fu.personFindings = []Finding{*f}
			f.Scope = ""
		}, personUnfiledReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRORig(t)
			git(t, g, "checkout", "--quiet", "main")
			base := g.commit(t, map[string]string{"own.txt": own})
			git(t, g, "checkout", "--quiet", "-B", roBranch)
			g.commit(t, map[string]string{"run.txt": "a\n"})
			g.commit(t, map[string]string{"own.txt": own + "person\n"})
			git(t, g, "commit", "--quiet", "--amend", "-m", "Person edits own.txt")
			person := git(t, g, "rev-parse", "HEAD")
			g.r.follow = &followState{startSHA: person, baseSHA: base, personCommits: []string{person}}
			g.r.rec.RunID = "this-run"
			f := Finding{File: "own.txt", Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
			if tc.edit != nil {
				tc.edit(&f, g.r.follow)
			}
			tc.does(t, g)
			if got := g.r.unfiledReasons(t.Context())(f); got != tc.reason {
				t.Errorf("reason = %q, want %q\n%s", got, tc.reason, g.logs)
			}
		})
	}
}

// One merge of three heads on the branch must not stop filing for all of it.
func TestUnfiledReasonsWithAnOctopusMerge(t *testing.T) {
	g := newRORig(t)
	base := g.start
	for _, b := range []string{"one", "two"} {
		testutil.Git(t, g.dir, "checkout", "--quiet", "-b", b, base)
		g.commit(t, map[string]string{b + ".txt": b + "\n"})
	}
	testutil.Git(t, g.dir, "checkout", "--quiet", roBranch)
	person := g.commit(t, map[string]string{"own.txt": "own\n"})
	testutil.Git(t, g.dir, "merge", "--quiet", "--no-edit", "one", "two")
	g.r.follow = &followState{startSHA: testutil.Git(t, g.dir, "rev-parse", "HEAD"), baseSHA: base, personCommits: []string{person}}
	f := Finding{File: "one.txt", Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
	if got := g.r.unfiledReasons(t.Context())(f); got != "" {
		t.Errorf("reason = %q, want the finding filed as any other", got)
	}
}

// A finding set aside that a later round scores as more than scope is handled as
// any other: its entry goes.
func TestAPersonFindingScoredWorseIsNoLongerSetAside(t *testing.T) {
	g := newRORig(t)
	person := g.commit(t, map[string]string{"own.txt": "own\n"})
	g.r.follow = &followState{startSHA: person, baseSHA: g.start, personCommits: []string{person}}
	f := Finding{File: "own.txt", Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
	if _, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, Verdict{Verdict: "changes", Findings: []Finding{f}}); taken != 1 {
		t.Fatalf("%d set aside, want 1", taken)
	}
	f.Class = string(rigor.Security)
	if v, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, Verdict{Verdict: "ship", Findings: []Finding{f}}); taken != 0 || len(v.Findings) != 1 || g.r.rec.Deferred != nil {
		t.Fatalf("%d set aside, deferred %+v; want the finding in its round and no entry", taken, g.r.rec.Deferred)
	}
}
