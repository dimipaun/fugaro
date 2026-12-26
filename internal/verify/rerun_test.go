package verify

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func failFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fail")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestARerunOfAPickedVerifyStaysPicked: a rerun covers no more shards than the
// verify it follows, however many reruns are chained.
func TestARerunOfAPickedVerifyStaysPicked(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "work.txt")
	fail := failFile(t)
	writeShards(t, f, shardedSettings(f, []Shard{
		togglingShard(t, "a", ShardWhen{}, fail),
		togglingShard(t, "b", ShardWhen{}, never(t)),
	}, base, nil))
	if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Pick: []string{"a"}}); rec.Passed || !rec.Picked {
		t.Fatalf("picked verify = %+v, want it picked and failing", rec)
	}
	if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true}); rec.Passed || !rec.Picked {
		t.Fatalf("first rerun = %+v, want it picked and failing", rec)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true})
	if !rec.Passed || !rec.Picked || shardOf(t, rec, "b").Ran {
		t.Fatalf("second rerun = %+v, want shard a alone, passed and still picked", rec)
	}
}

// TestARerunRunsAShardThatNamedNoTest: a shard that failed without naming a
// test runs whole again, measuring what the failed verify measured; one that
// named its failures re-runs them, and one that passed is skipped.
func TestARerunRunsAShardThatNamedNoTest(t *testing.T) {
	f := setup(t)
	base := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commitFile(t, f, "work.txt")
	fail, seen := failFile(t), filepath.Join(t.TempDir(), "seen")
	unnamed := Shard{Name: "b", Reports: []string{"build/b/*.xml"}, Run: []string{
		"echo $FUGARO_VERIFY_SCOPE $FUGARO_VERIFY_BASE > " + shellQuote(seen) + "; [ ! -f " + shellQuote(fail) + " ]",
	}}
	writeShards(t, f, shardedSettings(f, []Shard{
		rerunShard(t, "a", ShardWhen{}, fail), unnamed, togglingShard(t, "c", ShardWhen{}, never(t)),
	}, base, nil))
	if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true}); rec.Passed || !slices.Equal(rec.Failed, []string{"a.t"}) {
		t.Fatalf("first verify = %+v, want a.t alone named", rec)
	}
	if err := os.Remove(seen); err != nil {
		t.Fatal(err)
	}

	// Shard b still fails, so the rerun does not pass although a.t does.
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true})
	if b := shardOf(t, rec, "b"); rec.Passed || !b.Ran || b.Passed {
		t.Fatalf("rerun = %+v, want shard b run again and failing", rec)
	}
	if a, c := shardOf(t, rec, "a"), shardOf(t, rec, "c"); !a.Passed || c.Ran {
		t.Fatalf("rerun = %+v, want a.t cleared and c skipped", rec)
	}
	got, err := os.ReadFile(seen)
	if want := "run " + base; err != nil || strings.TrimSpace(string(got)) != want {
		t.Fatalf("shard b was handed %q (err %v), want %q", got, err, want)
	}
}

// TestARerunRefusesAVerifyThatTimedOut: the tests a timeout cut off are named
// nowhere, so a rerun of the named ones cannot complete that verify.
func TestARerunRefusesAVerifyThatTimedOut(t *testing.T) {
	report := `<testsuite name="s"><testcase classname="s" name="t"><failure message="boom"/></testcase></testsuite>`
	pass := "mkdir -p build/s\nprintf '%s\\n' '<testsuite><testcase classname=\"s\" name=\"t\"/></testsuite>' > build/s/TEST.xml\n"
	hang := "mkdir -p build/s\nprintf '%s\\n' " + shellQuote(report) + " > build/s/TEST.xml\nsleep 30\n"
	for name, shards := range map[string]bool{"command": false, "shards": true} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			s, err := LoadSettings(f.stateDir)
			if err != nil {
				t.Fatal(err)
			}
			s.Test, s.Reports, s.TimeoutS = scriptFile(t, "hang.sh", hang), []string{"build/s/*.xml"}, 1
			s.RerunFailed = &config.RerunFailed{Command: scriptFile(t, "rerun.sh", pass), Each: "{id}"}
			if shards {
				s.Shards = []Shard{{Name: "s", Run: []string{s.Test}}, togglingShard(t, "after", ShardWhen{}, never(t))}
			}
			writeShards(t, f, s)
			rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest})
			if !rec.TimedOut || !slices.Equal(rec.Failed, []string{"s.t"}) {
				t.Fatalf("first verify = %+v, want a timeout that named s.t", rec)
			}
			rec, err = Run(context.Background(), Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Stdout: io.Discard, Stderr: io.Discard})
			if err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("rerun = %+v, err = %v, want it refused for the timeout", rec, err)
			}
		})
	}
}

// sharedReports is two shards that take the workflow's reports and its
// rerun_failed: a names its failure, b dies at once with no report. ran holds a
// line for each time b's own command ran.
func sharedReports(t *testing.T, f fixture) (s Settings, ran string) {
	t.Helper()
	report := func(body string) string {
		return "mkdir -p build/r; echo '<testsuite><testcase classname=\"a\" name=\"t\">" + body + "</testcase></testsuite>' > build/r/TEST.xml"
	}
	ran = filepath.Join(t.TempDir(), "ran")
	s = shardedSettings(f, []Shard{
		{Name: "a", Run: []string{report("<failure/>") + "; exit 1"}},
		{Name: "b", Run: []string{"echo b >> " + shellQuote(ran) + "; exit 1"}},
	}, testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), nil)
	s.RerunFailed = &config.RerunFailed{Command: scriptFile(t, "rerun.sh", report("")+"\n"), Each: "{id}"}
	return s, ran
}

// TestAShardNeverReadsAnotherShardsReport: with shared report paths, a shard
// that named no test is recorded so, and the rerun runs it whole.
func TestAShardNeverReadsAnotherShardsReport(t *testing.T) {
	f := setup(t)
	s, ran := sharedReports(t, f)
	writeShards(t, f, s)
	first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	if a, b := shardOf(t, first, "a"), shardOf(t, first, "b"); !slices.Equal(a.Failed, []string{"a.t"}) || b.Passed || len(b.Failed) != 0 {
		t.Fatalf("shards = %+v, want a.t named by shard a alone", first.Shards)
	}
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true})
	if a, b := shardOf(t, rec, "a"), shardOf(t, rec, "b"); rec.Passed || !a.Passed || b.Passed {
		t.Fatalf("rerun = %+v, want a.t cleared and shard b still failing", rec)
	}
	if got, err := os.ReadFile(ran); err != nil || strings.Count(string(got), "b") != 2 {
		t.Fatalf("shard b's own command ran %q (err %v), want twice", got, err)
	}
}

// TestARerunRunsAShardThePreviousRecordLacks: nothing says such a shard passed.
func TestARerunRunsAShardThePreviousRecordLacks(t *testing.T) {
	f := setup(t)
	s, _ := sharedReports(t, f)
	writeShards(t, f, s)
	first := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true})
	first.Shards = first.Shards[:1]
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: &first})
	if b := shardOf(t, rec, "b"); rec.Passed || !b.Ran {
		t.Fatalf("rerun = %+v, want shard b run", rec)
	}
}

// TestAVerifyNeverReadsAnEarlierVerifysReport: a report written just before the
// command starts is not that command's.
func TestAVerifyNeverReadsAnEarlierVerifysReport(t *testing.T) {
	f := setup(t)
	s, _ := sharedReports(t, f)
	s.Test, s.Shards = "exit 1", nil
	writeShards(t, f, s)
	stale := `<testsuite><testcase classname="a" name="t"><failure/></testcase></testsuite>`
	testutil.WriteFiles(t, f.repoDir, map[string]string{"build/r/TEST.xml": stale})
	if rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest}); rec.Passed || len(rec.Failed) != 0 {
		t.Fatalf("record = %+v, want a failure naming no test", rec)
	}
}

// TestRunSelectionLeftOutForAnotherCommit: files left out for one commit come
// back on another, and a rerun keeps the count of its first attempt.
func TestRunSelectionLeftOutForAnotherCommit(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	head := strings.TrimSpace(testutil.Git(t, f.repoDir, "rev-parse", "HEAD"))
	for on, want := range map[string]RecordSelection{
		head:        {Selected: 1, Total: 3, End: true, Files: []string{"b"}, PassedBefore: 1},
		"elsewhere": {Selected: 2, Total: 3, End: true, Files: []string{"a", "b"}},
	} {
		rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Final: true, Tests: &TestSelection{
			Files: []string{"b"}, Total: 3, End: true, PassedBefore: 1, PassedOn: on, Whole: []string{"a", "b"}}})
		if !reflect.DeepEqual(rec.TestSelection, &want) {
			t.Errorf("passed on %s: selection = %+v, want %+v", on, rec.TestSelection, want)
		}
		again := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: &rec})
		if again.TestSelection == nil || again.TestSelection.PassedBefore != want.PassedBefore {
			t.Errorf("passed on %s: the rerun's selection = %+v", on, again.TestSelection)
		}
	}
}
