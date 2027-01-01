package runner

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/triage"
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
		worse func(*Finding)
	}{
		{name: "nothing happened", does: func(*testing.T, *roRig) {}, taken: 1, want: runstore.TriageSourcePerson},
		{name: "it is security now", does: func(*testing.T, *roRig) {}, want: runstore.TriageSourceTable,
			worse: func(f *Finding) { f.Class = string(rigor.Security) }},
		{name: "it is the owner's now, after a merge of the base", does: func(t *testing.T, g *roRig) {
			onBase(t, g)
			testutil.Git(t, g.dir, "merge", "--quiet", "--no-edit", "main")
		}, want: runstore.TriageSourcePerson, worse: func(f *Finding) { f.NeedsOwner = true }},
		// Only the search for moved files reads what a file holds.
		{"the search for moved files fails, after an edit", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "run\n"})
			id := testutil.Git(t, g.dir, "rev-parse", "HEAD:new.txt")
			if err := os.Remove(filepath.Join(g.dir, ".git", "objects", id[:2], id[2:])); err != nil {
				t.Fatal(err)
			}
		}, "--find-copies-harder", 0, runstore.TriageSourcePerson, nil},
		{"git is out of time", func(t *testing.T, _ *roRig) {
			was := personFilesTimeout
			personFilesTimeout = time.Nanosecond
			t.Cleanup(func() { personFilesTimeout = was })
		}, "deadline exceeded", 0, runstore.TriageSourcePerson, nil},
		{"the run committed an edit", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "run\n"})
			testutil.Git(t, g.dir, "commit", "--quiet", "--amend", "-m", "Edit\n\nFugaro-Run: this-run")
		}, "", 0, runstore.TriageSourceTable, nil},
		{"a person's late commit was pulled in", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "late\n"})
		}, "", 0, runstore.TriageSourcePerson, nil},
		{"a commit of another run was pulled in", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "late\n"})
			testutil.Git(t, g.dir, "commit", "--quiet", "--amend", "-m", "Edit\n\nFugaro-Run: another-run")
		}, "", 0, runstore.TriageSourcePerson, nil},
		{"the run left an edit", func(t *testing.T, g *roRig) {
			testutil.WriteFiles(t, g.dir, map[string]string{"own.txt": own + "run\n"})
		}, "", 0, runstore.TriageSourceTable, nil},
		{"the base merged in changed the file too", func(t *testing.T, g *roRig) {
			onBase(t, g)
			testutil.Git(t, g.dir, "merge", "--quiet", "--no-edit", "main")
		}, "", 0, runstore.TriageSourcePerson, nil},
		{"the branch was rebased", func(t *testing.T, g *roRig) {
			onBase(t, g)
			testutil.Git(t, g.dir, "rebase", "--quiet", "main")
		}, "", 0, runstore.TriageSourcePerson, nil},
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
			if tc.worse != nil {
				v.Findings = []Finding{f}
				tc.worse(&v.Findings[0])
			}
			got, taken := g.r.deferPersonFindings(t.Context(), policy.LevelL2, v)
			if taken != tc.taken || len(got.Findings) != 1-tc.taken {
				t.Fatalf("%d set aside and %+v left, want %d set aside", taken, got.Findings, tc.taken)
			}
			if !strings.Contains(g.logs.String(), tc.log) {
				t.Errorf("the log does not name %q:\n%s", tc.log, g.logs)
			}
			if d := g.r.rec.Deferred; d == nil || len(d.Findings) != 1 || d.Findings[0].Source != tc.want || tc.worse != nil && d.Findings[0].Reason == runFindingReason {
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
		{"a commit with no author email", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"late.txt": "late\n"})
			git(t, g, "commit", "--quiet", "--amend", "--no-edit", "--author", "Ann <>")
		}, nil, personUnfiledReason},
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
		{"the run amends the person's commit", func(t *testing.T, g *roRig) {
			testutil.WriteFiles(t, g.dir, map[string]string{"own.txt": own + "person\nrun\n"})
			git(t, g, "commit", "--quiet", "-a", "--amend", "-m", "Person edits own.txt"+stamp)
		}, nil, ""},
		{"the run rewords the person's commit", func(t *testing.T, g *roRig) {
			git(t, g, "commit", "--quiet", "--amend", "-m", "Person edits own.txt"+stamp)
		}, nil, personUnfiledReason},
		{"a merge in which both sides changed the file", func(t *testing.T, g *roRig) {
			onBase(t, g, map[string]string{"own.txt": "base\n" + own})
			git(t, g, "merge", "--quiet", "-m", "Merge"+stamp, "main")
		}, nil, personUnfiledReason},
		{"the same, with the run's edit in it", func(t *testing.T, g *roRig) {
			onBase(t, g, map[string]string{"own.txt": "base\n" + own})
			git(t, g, "merge", "--quiet", "--no-commit", "main")
			testutil.WriteFiles(t, g.dir, map[string]string{"own.txt": "base\n" + own + "person\nrun\n"})
			git(t, g, "commit", "--quiet", "-am", "Merge"+stamp)
		}, nil, ""},
		{"a merge of an unrelated history", func(t *testing.T, g *roRig) {
			other := git(t, g, "commit-tree", "-m", "Root"+stamp, git(t, g, "hash-object", "-t", "tree", "-w", os.DevNull))
			git(t, g, "merge", "--quiet", "--allow-unrelated-histories", "-m", "Merge"+stamp, other)
		}, nil, personUnfiledReason},
		{"the run's edit with its hooks bypassed", func(t *testing.T, g *roRig) {
			t.Setenv("GIT_COMMITTER_EMAIL", gitops.Identity["GIT_COMMITTER_EMAIL"])
			g.commit(t, map[string]string{"own.txt": own + "run\n"})
		}, nil, ""},
		{"a person's late commit, then a rebase", func(t *testing.T, g *roRig) {
			g.commit(t, map[string]string{"own.txt": own + "late\n"})
			git(t, g, "commit", "--quiet", "--amend", "--no-edit", "--author", "Ann <ann@example.invalid>")
			rebase(t, g)
		}, nil, personUnfiledReason},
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
			g.r.stampAuthor = &gitops.Person{Name: "Test", Email: "test@example.invalid"}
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

// The push comes after these reads, so a git that hangs costs them a share of the
// time left and no more.
func TestRecordUnfiledLeavesThePushItsTime(t *testing.T) {
	g := newRORig(t)
	person := g.commit(t, map[string]string{"own.txt": "own\n"})
	g.r.follow = &followState{startSHA: person, baseSHA: g.start, personCommits: []string{person}}
	f := Finding{File: "own.txt", Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
	g.r.lastSenior.Findings = []Finding{f}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	const reserve = 10 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), reserve)
	defer cancel()
	g.r.recordUnfiled(ctx)
	if end, _ := ctx.Deadline(); time.Until(end) < reserve/2 {
		t.Errorf("%s of %s are left for the push", time.Until(end), reserve)
	}
	if d := g.r.rec.Deferred; d == nil || len(d.Findings) != 1 || d.Findings[0].Reason != unreadUnfiledReason {
		t.Errorf("deferred = %+v, want the finding with the reason that git could not say", d)
	}
}

// A judge's deferral made while git could not say whose the change is gets its
// own entry back once git can.
func TestAnUnreadFindingIsSettledWhenTheRunEnds(t *testing.T) {
	for file, want := range map[string]runstore.TriageSource{"own.txt": runstore.TriageSourcePerson, "run.txt": runstore.TriageSourceAgent} {
		t.Run(file, func(t *testing.T) {
			g := newRORig(t)
			g.commit(t, map[string]string{"run.txt": "run\n"})
			person := g.commit(t, map[string]string{"own.txt": "own\n"})
			g.r.follow = &followState{startSHA: person, baseSHA: g.start, personCommits: []string{person}}
			f := Finding{File: file, Summary: "not asked for", Scope: string(rigor.ScopeBeyond), Likelihood: 4, Impact: 4, FixCost: 2, Class: "maintainability"}
			was := personFilesTimeout
			personFilesTimeout = time.Nanosecond
			g.r.noteDeferred(t.Context(), Verdict{Findings: []Finding{f}},
				triage.Outcome{Deferred: []triage.Placed{{Key: findingKey(f), Reason: "later", Source: triage.SourceAgent}}})
			personFilesTimeout = was
			if len(g.r.deferred) != 1 || g.r.deferred[0].Reason != unreadUnfiledReason {
				t.Fatalf("deferred = %+v, want one git could not settle", g.r.deferred)
			}
			g.r.recordUnfiled(t.Context())
			if d := g.r.rec.Deferred; d == nil || len(d.Findings) != 1 || d.Findings[0].Source != want || d.Findings[0].Reason == unreadUnfiledReason {
				t.Errorf("deferred = %+v, want source %s", d, want)
			}
		})
	}
}

// Findings a model wrote must reach the prompt marked as such.
func TestPromptDataSaysTheTextHasFindings(t *testing.T) {
	g := newRORig(t)
	g.r.follow = &followState{}
	for _, has := range []bool{true, false} {
		g.r.spec.FromFindings = has
		if got := g.r.promptData().FromFindings; got != has {
			t.Errorf("FromFindings = %v, want %v", got, has)
		}
	}
}
