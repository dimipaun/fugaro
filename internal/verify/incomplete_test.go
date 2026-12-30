package verify

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// reportLine is a shell line that reports the test IDs given; one starting with
// "-" failed.
func reportLine(ids ...string) string {
	var b strings.Builder
	for _, id := range ids {
		id, failed := strings.CutPrefix(id, "-")
		body := ""
		if failed {
			body = "<failure/>"
		}
		b.WriteString(`<testcase classname="` + packageOf(id) + `" name="` + id[len(packageOf(id))+1:] + `">` + body + `</testcase>`)
	}
	return "mkdir -p build/r; echo '<testsuite>" + b.String() + "</testsuite>' > build/r/TEST.xml"
}

// testLines sets the fixture's test to lines, as one command or as one shard,
// and its rerun to a command that reports and exits as rerun does.
func testLines(t *testing.T, f fixture, shard bool, rerun string, lines ...string) {
	t.Helper()
	s := shardedSettings(f, nil, testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), nil)
	s.RerunFailed = &config.RerunFailed{Command: scriptFile(t, "rerun.sh", rerun), Each: "{id}"}
	s.Test = joinRun(lines)
	if shard {
		s.Shards = []Shard{{Name: "s", Run: lines}, togglingShard(t, "other", ShardWhen{}, never(t))}
	}
	writeShards(t, f, s)
}

func eachForm(t *testing.T, test func(t *testing.T, shard bool)) {
	for name, shard := range map[string]bool{"command": false, "shard": true} {
		t.Run(name, func(t *testing.T) { test(t, shard) })
	}
}

// TestATestThatDidNotFinishIsIncomplete: a failed list, or a failure that names
// a package's whole result, is a test that did not finish.
func TestATestThatDidNotFinishIsIncomplete(t *testing.T) {
	for name, tc := range map[string]struct {
		lines []string
		want  bool
	}{
		"a finished failure":            {lines: []string{reportLine("p.A", "-p.B") + "; exit 1"}},
		"a list that failed":            {lines: []string{reportLine("-p.B") + "; exit 1", "true"}, want: true},
		"a list that failed at its end": {lines: []string{"true", reportLine("-p.B") + "; exit 1"}, want: true},
		"a list that named no test":     {lines: []string{"exit 1", "true"}, want: true},
		"a list that passed":            {lines: []string{"true", reportLine("p.A")}},
		"a list that ran every line":    {lines: []string{"true", reportLine("-p.B")}},
		"a failed build":                {lines: []string{reportLine("p.A", "-q.[build failed]") + "; exit 1"}, want: true},
		"no test results":               {lines: []string{reportLine("p.A", "-q.[no test results]") + "; exit 1"}, want: true},
		"a package cut short":           {lines: []string{reportLine("-p.B", "-p.[incomplete]") + "; exit 1"}, want: true},
		"a killed command":              {lines: []string{reportLine("-p.B") + "; kill -9 $$"}, want: true},
		"a test named in brackets":      {lines: []string{reportLine("p.A", "-p.[0]") + "; exit 1"}},
	} {
		t.Run(name, func(t *testing.T) {
			eachForm(t, func(t *testing.T, shard bool) {
				f := setup(t)
				testLines(t, f, shard, "true", tc.lines...)
				rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
				if (rec.Incomplete != "") != tc.want {
					t.Fatalf("incomplete = %q, want one: %v (%+v)", rec.Incomplete, tc.want, rec)
				}
			})
		})
	}
}

// TestARerunIsAsCompleteAsTheTestItFollows, however many reruns are chained; the
// pass says so in one line.
func TestARerunIsAsCompleteAsTheTestItFollows(t *testing.T) {
	const notice = "a test did not finish, so this rerun does not count for the commit"
	if len(notice) >= 140 {
		t.Fatalf("the notice is %d characters", len(notice))
	}
	eachForm(t, func(t *testing.T, shard bool) {
		for name, tc := range map[string]struct {
			lines []string
			prev  func(*Record)
			want  bool
		}{
			"a list":             {lines: []string{reportLine("-p.B") + "; exit 1", "true"}, want: true},
			"a finished failure": {lines: []string{reportLine("-p.B") + "; exit 1"}},
			"an older record":    {lines: []string{reportLine("-p.B") + "; exit 1", "true"}, prev: func(r *Record) { r.Incomplete = "" }},
		} {
			t.Run(name, func(t *testing.T) {
				f := setup(t)
				fail := failFile(t)
				testLines(t, f, shard, "if [ -f "+shellQuote(fail)+" ]; then "+reportLine("-p.B")+"; exit 1; fi; "+reportLine("p.B"), tc.lines...)
				prev := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
				if tc.prev != nil {
					tc.prev(&prev)
				}
				rerun := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: &prev})
				if rerun.Passed || (rerun.Incomplete != "") != tc.want || strings.Contains(rerun.Summary(), notice) {
					t.Fatalf("first rerun = %+v (%s)", rerun, rerun.Summary())
				}
				if err := os.Remove(fail); err != nil {
					t.Fatal(err)
				}
				rerun = runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: &rerun})
				if !rerun.Passed || (rerun.Incomplete != "") != tc.want || strings.Contains(rerun.Summary(), notice) != tc.want {
					t.Fatalf("second rerun = %+v (%s)", rerun, rerun.Summary())
				}
			})
		}
	})
}

// TestLastPassingHeadSkipsAnIncompleteRerun as it skips a picked record.
func TestLastPassingHeadSkipsAnIncompleteRerun(t *testing.T) {
	f := setup(t)
	repo, err := gitops.Open(f.repoDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	head := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	rec := Record{Kind: KindTest, HeadSHA: head, CleanTree: true, Passed: true}
	for reason, want := range map[string]string{"": head, "x": ""} {
		rec.Incomplete = reason
		got, err := lastPassingHead(context.Background(), repo, Options{Runner: true, Held: []Record{rec}}, head)
		if err != nil || got != want {
			t.Errorf("incomplete %q: lastPassingHead = %q, %v, want %q", reason, got, err, want)
		}
	}
}

// TestTheWholeSelectionAgainClearsWhatPassed: a whole verify compares with the
// failure before it, on its own commit or an earlier one. A package's whole result
// needs no case of its own to clear, since a package with no test writes none;
// a named test does.
func TestTheWholeSelectionAgainClearsWhatPassed(t *testing.T) {
	for name, tc := range map[string]struct {
		again         string
		passed        bool
		flaky, failed []string
	}{
		"all pass": {again: reportLine("p.B", "q.A"), passed: true, flaky: []string{"p.B", "q.[build failed]"}},
		"the package has no test": {again: reportLine("p.B"), passed: true,
			flaky: []string{"p.B", "q.[build failed]"}},
		"the named test is missing": {again: reportLine("p.A"),
			flaky: []string{"q.[build failed]"}, failed: []string{"p.B"}},
		"no report at all":     {again: "true", failed: []string{"p.B", "q.[build failed]"}},
		"it fails again":       {again: reportLine("p.B", "-q.[build failed]") + "; exit 1", flaky: []string{"p.B"}, failed: []string{"q.[build failed]"}},
		"it fails unexplained": {again: reportLine("p.B") + "; exit 1", flaky: []string{"p.B"}, failed: []string{"q.[build failed]"}},
	} {
		t.Run(name, func(t *testing.T) {
			eachForm(t, func(t *testing.T, shard bool) {
				f := setup(t)
				seen := filepath.Join(t.TempDir(), "seen")
				testLines(t, f, shard, "exit 9", "if [ ! -f "+shellQuote(seen)+" ]; then : > "+shellQuote(seen)+"; "+
					reportLine("-p.B", "-q.[build failed]")+"; exit 1; fi; "+tc.again)
				first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
				check := func(when string) {
					t.Helper()
					rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Prev: &first})
					if rec.Scope != ScopeRun || rec.Passed != tc.passed || !slices.Equal(rec.Flaky, tc.flaky) || !slices.Equal(rec.Failed, tc.failed) {
						t.Fatalf("%s: record = %+v, want passed %v, flaky %v, failed %v", when, rec, tc.passed, tc.flaky, tc.failed)
					}
				}
				check("on the same commit")
				commitFile(t, f, "fix.txt")
				check("on a later commit")
			})
		})
	}
}

// TestAnUnfinishedFailureIsNotExcused: whatever a rerun leaves, the excuse is
// for a test that finished, and the whole selection again can still earn it.
func TestAnUnfinishedFailureIsNotExcused(t *testing.T) {
	for name, tc := range map[string]struct {
		first   string
		excused bool // the rerun after it
	}{
		"finished":   {first: reportLine("-p.Known", "-p.B") + "; exit 1", excused: true},
		"unfinished": {first: reportLine("-p.Known", "-q.[build failed]") + "; exit 1"},
		"killed":     {first: reportLine("-p.Known", "-p.B") + "; kill -9 $$"},
	} {
		t.Run(name, func(t *testing.T) {
			eachForm(t, func(t *testing.T, shard bool) {
				f := setup(t)
				seen := filepath.Join(t.TempDir(), "seen")
				testLines(t, f, shard, reportLine("p.B", "q.A"), "if [ ! -f "+shellQuote(seen)+" ]; then : > "+shellQuote(seen)+"; "+
					tc.first+"; fi; "+reportLine("-p.Known", "p.B")+"; exit 1")
				s := known(t, f, "p.Known")
				o := Options{StateDir: f.stateDir, Kind: KindTest, Settings: &s, Final: true}
				first := runOpts(t, o)
				if first.Good() {
					t.Fatalf("first = %+v, want it failed", first)
				}
				o.Prev, o.Final, o.Rerun = &first, false, true
				rerun := runOpts(t, o)
				if rerun.Good() != tc.excused || (rerun.Incomplete == "") != tc.excused || rerun.Passed {
					t.Fatalf("rerun = %+v, want excused %v", rerun, tc.excused)
				}
				if got := strings.Contains(rerun.Summary(), "this rerun does not count for the commit"); got == tc.excused {
					t.Fatalf("the notice is printed: %v (%s)", got, rerun.Summary())
				}
				o.Final, o.Rerun = true, false
				if whole := runOpts(t, o); !whole.Excused || whole.Incomplete != "" || !slices.Equal(whole.Failed, []string{"p.Known"}) {
					t.Fatalf("whole = %+v, want it excused", whole)
				}
				// A later commit has nothing to re-run by name, so its selection runs.
				o.Prev, o.Final = &rerun, false
				commitFile(t, f, "more.txt")
				if tc.excused {
					return
				}
				if next := runOpts(t, o); next.Scope != ScopeSince || next.Tests == 0 {
					t.Fatalf("next = %+v, want the selection run", next)
				}
			})
		})
	}
}

// TestASelectionForAnotherCommitClearsNoPackage: it may leave the package out.
// What stands for the whole command is cleared by any that finished.
func TestASelectionForAnotherCommitClearsNoPackage(t *testing.T) {
	f := setup(t)
	testLines(t, f, false, "true", reportLine("p.A"))
	old := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "fix.txt")
	prev := Record{Kind: KindTest, HeadSHA: old, CleanTree: true, Failed: []string{"q.[build failed]", "command.[incomplete]"}}
	o := Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Prev: &prev, Tests: &TestSelection{Files: []string{"p_test.go"}, Total: 2, End: true}}
	if rec := runOpts(t, o); rec.Passed || !slices.Equal(rec.Failed, prev.Failed[:1]) || !slices.Equal(rec.Flaky, prev.Failed[1:]) {
		t.Fatalf("record = %+v, want q's failure alone kept", rec)
	}
}

// TestATimeoutIsNotComparedWith: what it named may be the clock's doing.
func TestATimeoutIsNotComparedWith(t *testing.T) {
	eachForm(t, func(t *testing.T, shard bool) {
		f := setup(t)
		testLines(t, f, shard, "true", reportLine("p.A"))
		prev := Record{Kind: KindTest, HeadSHA: testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), CleanTree: true, TimedOut: true,
			Failed: []string{"p.B"}, Shards: []ShardResult{{Name: "s", Ran: true, Failed: []string{"p.B"}}}}
		if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Prev: &prev}); !rec.Passed || len(rec.Flaky) != 0 {
			t.Fatalf("record = %+v, want a pass that names nothing", rec)
		}
	})
}

// TestUnfinishedSuite: a command is judged by its own reports, never by a
// carried failure or another shard's results.
func TestUnfinishedSuite(t *testing.T) {
	for name, tc := range map[string]struct {
		line            string
		unfinished, own bool
	}{
		"results, none failed":      {line: reportLine("p.A") + "; exit 1", unfinished: true},
		"killed without results":    {line: "kill -9 $$", unfinished: true},
		"exit 1 without results":    {line: "exit 1"},
		"passed":                    {line: reportLine("p.A")},
		"a failed test":             {line: reportLine("p.A", "-p.B") + "; exit 1", own: true},
		"a failed build":            {line: reportLine("p.A", "-q.[build failed]") + "; exit 1"},
		"cut off beside incomplete": {line: reportLine("-p.B", "-p.[incomplete]") + "; exit 1"},
		"another package cut short": {line: reportLine("-p.B", "-q.[incomplete]") + "; exit 1", own: true},
	} {
		t.Run(name, func(t *testing.T) {
			eachForm(t, func(t *testing.T, shard bool) {
				f := setup(t)
				testLines(t, f, shard, "true", tc.line)
				rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
				if rec.Unfinished != tc.unfinished || rec.OwnFailure != tc.own || tc.unfinished && rec.Incomplete == "" {
					t.Fatalf("unfinished, own = %v, %v, want %v, %v (%+v)", rec.Unfinished, rec.OwnFailure, tc.unfinished, tc.own, rec)
				}
			})
		})
	}
	t.Run("a carried failure", func(t *testing.T) {
		eachForm(t, func(t *testing.T, shard bool) {
			f := setup(t)
			testLines(t, f, shard, "true", reportLine("p.A")+"; exit 1")
			prev := Record{Kind: KindTest, HeadSHA: testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), CleanTree: true,
				Failed: []string{"p.B"}, Shards: []ShardResult{{Name: "s", Ran: true, Failed: []string{"p.B"}}}}
			rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Prev: &prev})
			if !rec.Unfinished || rec.OwnFailure || !slices.Equal(rec.Failed, []string{"p.B"}) {
				t.Fatalf("record = %+v, want it unfinished and p.B carried", rec)
			}
			if len(rec.Named) != 0 {
				t.Fatalf("named = %v, want none: the attempt before only carried p.B", rec.Named)
			}
		})
	})
	t.Run("a rerun that names none", func(t *testing.T) {
		eachForm(t, func(t *testing.T, shard bool) {
			f := setup(t)
			ran := filepath.Join(t.TempDir(), "ran")
			line := "if [ -f '" + ran + "' ]; then " + reportLine("p.B") + "; else : > '" + ran + "'; " + reportLine("p.A", "-p.B") + "; fi; exit 1"
			testLines(t, f, shard, line, line)
			first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
			rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: &first})
			if !rec.Unfinished || !slices.Equal(rec.Named, []string{"p.B"}) {
				t.Fatalf("record = %+v, want it unfinished and the first attempt's p.B named", rec)
			}
		})
	})
	t.Run("a second attempt on a moved HEAD", func(t *testing.T) {
		eachForm(t, func(t *testing.T, shard bool) {
			f := setup(t)
			ran := filepath.Join(t.TempDir(), "ran")
			testLines(t, f, shard, "true", "if [ -f '"+ran+"' ]; then "+reportLine("p.A")+"; else : > '"+ran+"'; "+reportLine("-p.B")+"; fi; exit 1")
			first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
			if !slices.Equal(first.Named, []string{"p.B"}) {
				t.Fatalf("first = %+v, want p.B named", first)
			}
			commitFile(t, f, "moved.txt")
			rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Prev: &first})
			if !rec.Unfinished || rec.HeadSHA == first.HeadSHA || len(rec.Named) != 0 {
				t.Fatalf("record = %+v, want it unfinished on a new commit and no test named", rec)
			}
		})
	})
	t.Run("a shard with no report beside one that passed", func(t *testing.T) {
		f := setup(t)
		s := shardedSettings(f, nil, testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), nil)
		s.Shards = []Shard{{Name: "a", Run: []string{reportLine("p.A")}}, {Name: "b", Run: []string{"exit 1"}}}
		writeShards(t, f, s)
		if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest}); rec.Unfinished {
			t.Fatalf("record = %+v, want it not unfinished", rec)
		}
	})
	t.Run("an unfinished shard beside one with a failed test", func(t *testing.T) {
		f := setup(t)
		s := shardedSettings(f, nil, testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), nil)
		s.Shards = []Shard{{Name: "a", Run: []string{reportLine("p.A") + "; exit 1"}}, {Name: "b", Run: []string{reportLine("-p.B") + "; exit 1"}}}
		writeShards(t, f, s)
		if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest}); rec.Unfinished || !rec.OwnFailure || rec.Incomplete == "" {
			t.Fatalf("record = %+v, want the failed test to decide and the shard still incomplete", rec)
		}
	})
}
