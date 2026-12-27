package verify

import (
	"io"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// known is setup's settings with the excused list, as the runner holds it.
func known(t *testing.T, f fixture, names ...string) Settings {
	t.Helper()
	s, err := LoadSettings(f.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Known = names
	return s
}

func TestKnownFailuresExcused(t *testing.T) {
	const beta, gamma = "pkg.Suite.beta", "pkg.Suite.gamma"
	report := func(name, body string) string {
		return `mkdir -p build/test-results; echo '<testsuite><testcase classname="pkg" name="` + name + `"><failure message="boom"/></testcase></testsuite>' > build/test-results/a.xml` + body
	}
	for _, c := range []struct {
		name    string
		fails   string
		command string // replaces the test command
		timeout int
		known   []string
		excused bool
	}{
		{name: "listed", fails: "beta", known: []string{beta}, excused: true},
		{name: "one new", fails: "beta gamma", known: []string{beta}},
		{name: "build failed", command: report("[build failed]", "; exit 1"), known: []string{"pkg.[build failed]"}},
		{name: "no results", command: report("[no test results]", "; exit 1"), known: []string{"pkg.[no test results]"}},
		{name: "timeout", command: report("x", "; sleep 30"), timeout: 1, known: []string{"pkg.x"}},
		{name: "no report", command: "exit 1", known: []string{beta}},
		{name: "none listed", fails: "beta"},
		{name: "items joined to stop at the first failure", command: joinRun([]string{"sh test.sh", "true"}), fails: "beta", known: []string{beta}},
		{name: "killed", command: report("x", "; kill -9 $$"), known: []string{"pkg.x"}},
		{name: "killed, as a shell reports it", command: report("x", "; exit 137"), known: []string{"pkg.x"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			f.fails(t, c.fails)
			s := known(t, f, c.known...)
			if c.command != "" {
				s.Test = c.command
			}
			if c.timeout > 0 {
				s.TimeoutS = c.timeout
			}
			r, err := Run(t.Context(), Options{StateDir: f.stateDir, Kind: KindTest, Settings: &s})
			if err != nil {
				t.Fatal(err)
			}
			if r.Passed || r.Excused != c.excused || r.Good() != c.excused {
				t.Fatalf("passed %v, excused %v, want excused %v: %+v", r.Passed, r.Excused, c.excused, r)
			}
		})
	}
}

// TestKnownFailuresNotInFile: the agent can write the settings file, so the
// list never comes from it.
func TestKnownFailuresNotInFile(t *testing.T) {
	f := setup(t)
	s := known(t, f, "pkg.Suite.beta")
	if err := WriteSettings(f.stateDir, s); err != nil {
		t.Fatal(err)
	}
	if got := known(t, f); got.Known != nil {
		t.Fatalf("Known = %v", got.Known)
	}
	if got, err := LoadSettings(f.stateDir); err != nil || got.Known != nil {
		t.Fatalf("file carries Known %v, err %v", got.Known, err)
	}
}

func TestKnownFailuresNotRerun(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta gamma")
	s := known(t, f, "pkg.Suite.beta")
	o := Options{StateDir: f.stateDir, Kind: KindTest, Settings: &s}
	if _, err := Run(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	f.fails(t, "beta")
	o.Rerun = true
	r, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Retried, []string{"pkg.Suite.gamma"}) || r.Passed || !r.Excused {
		t.Fatalf("rerun = %+v", r)
	}
	if _, err := Run(t.Context(), o); err == nil {
		t.Fatal("a rerun of only known failures was not refused")
	}
}

// TestKnownFailuresExcusedIsNoBaseForSince: an excused record is no more a
// base than a failed one. A since verify that measured from it would skip the
// tests it excused and record passed: true, dropping the excuse for a later
// reader; it walks past it to the commit that really passed.
func TestKnownFailuresExcusedIsNoBaseForSince(t *testing.T) {
	f := setup(t)
	run(t, f, KindTest, false)
	passing := testutil.Git(t, f.repoDir, "rev-parse", "HEAD")
	commit(t, f, "change.txt")
	f.fails(t, "beta")
	s := known(t, f, "pkg.Suite.beta")
	first, err := Run(t.Context(), Options{StateDir: f.stateDir, Kind: KindTest, Settings: &s, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if first.Passed || !first.Excused {
		t.Fatalf("first = %+v, want an excused record", first)
	}
	commit(t, f, "later.txt")
	out := selection(t, f)
	run(t, f, KindTest, false)
	if base, scope := readSelection(t, out); scope != string(ScopeSince) || base != passing {
		t.Fatalf("the command saw base=%q scope=%q, want the passing record's head %q and scope %q: an excused record is no base", base, scope, passing, ScopeSince)
	}
}

// TestKnownFailuresShards: a crashed shard is not excused by a listed failure
// beside it, and an excused shard is not run again nor claimed as passed.
func TestKnownFailuresShards(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	s := known(t, f, "pkg.Suite.beta")
	listed := Shard{Name: "listed", Run: []string{"sh test.sh"}}
	s.Shards = []Shard{listed, {Name: "crash", Run: []string{"rm -rf build; exit 1"}}}
	o := Options{StateDir: f.stateDir, Kind: KindTest, Settings: &s}
	r, err := Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Passed || r.Excused || !r.Shards[0].Excused || r.Shards[1].Excused {
		t.Fatalf("first = %+v", r)
	}
	s.Shards[1].Run = []string{"true"}
	testutil.Git(t, f.repoDir, "commit", "-q", "--allow-empty", "-m", "fix")
	// The fix round: only the crashed shard runs again.
	s.RerunFailed = nil
	r, err = Run(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Shards[0].Ran || !r.Shards[0].Excused || !r.Shards[1].Ran || r.Passed || !r.Excused {
		t.Fatalf("fix round = %+v", r)
	}
}

func TestKnownFailuresJoinedShard(t *testing.T) {
	f := setup(t)
	f.fails(t, "beta")
	s := known(t, f, "pkg.Suite.beta")
	s.Shards = []Shard{{Name: "two", Run: []string{"sh test.sh", "true"}}}
	r, err := Run(t.Context(), Options{StateDir: f.stateDir, Kind: KindTest, Settings: &s})
	if err != nil {
		t.Fatal(err)
	}
	if r.Passed || r.Excused || r.Shards[0].Excused {
		t.Fatalf("record = %+v", r)
	}
}

// TestKnownFailuresFreshReport: a non-zero exit is excused only when this
// command's own report names a failure, never one carried from before.
func TestKnownFailuresFreshReport(t *testing.T) {
	k := []string{"pkg.x"}
	if excused(k, k, 1, false, nil) {
		t.Error("a non-zero exit with no fresh failure was excused")
	}
	if !excused(k, k, 1, false, []TestCase{{ID: "pkg.x", Failed: true}}) || !excused(k, k, 0, false, nil) {
		t.Error("a backed failure, or a carried one on exit 0, was not excused")
	}
}
