package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// wantSignatures is spelled out so that a signature lost from the code fails
// here. A failure names one by its index and never prints it: a run on this
// repository would match its own test's failure.
var wantSignatures = []string{
	"Could not find a valid Docker environment",
	"Previous attempts to find a Docker environment failed",
	"Could not find a working container runtime strategy",
	"rootless Docker not found",
	"Error while fetching server API version",
	"Docker is either not running or misconfigured",
	"Cannot connect to the Docker daemon",
	"failed to connect to the docker API",
}

const (
	passedCase  = `<testcase classname="T" name="ok"/>`
	skippedCase = `<testcase classname="T" name="skip"><skipped/></testcase>`
	plainCase   = `<testcase classname="T" name="plain"><failure message="boom">want 1, got 2</failure></testcase>`
)

func dockerCase(sig string) string {
	return `<testcase classname="T" name="docker"><error message="init">java.lang.IllegalStateException: ` + sig + `. See logs</error></testcase>`
}

// report is a command line that writes a fresh report of cases under
// build/<dir>.
func report(dir string, cases ...string) string {
	return "mkdir -p build/" + dir + "; printf '%s' " + shellQuote("<testsuite>"+strings.Join(cases, "")+"</testsuite>") + " > build/" + dir + "/TEST.xml; "
}

func say(s string) string { return "echo " + shellQuote(s) + "; " }

// dockerVerify runs one unsharded verify of kind over command.
func dockerVerify(t *testing.T, f fixture, kind Kind, command string, change func(*Settings)) Record {
	t.Helper()
	s := Settings{RepoDir: f.repoDir, Build: "exit 0", Test: "exit 0", Reports: []string{"build/*/TEST.xml"}, ReportsDeclared: true, TimeoutS: 60}
	switch kind {
	case KindBuild:
		s.Build = command
	case KindTest:
		s.Test = command
	case KindLint:
		s.Lint = command
	}
	if change != nil {
		change(&s)
	}
	writeShards(t, f, s)
	return runOpts(t, Options{StateDir: f.stateDir, Kind: kind})
}

// wantNoDocker checks the answer; want "none" is no match.
func wantNoDocker(t *testing.T, what string, rec Record, want string) {
	t.Helper()
	got := "none"
	if rec.NoDocker != nil {
		got = fmt.Sprintf("%q", *rec.NoDocker)
	}
	if want != "none" {
		want = fmt.Sprintf("%q", want)
	}
	if got != want {
		t.Errorf("%s: NoDocker = %s, want %s", what, got, want)
	}
}

func TestDockerMissingSignatures(t *testing.T) {
	f := setup(t)
	if len(dockerSignatures) != len(wantSignatures) {
		t.Errorf("%d signatures, want %d", len(dockerSignatures), len(wantSignatures))
	}
	for i, sig := range wantSignatures {
		for _, s := range []string{sig, strings.ToUpper(sig)} {
			rec := dockerVerify(t, f, KindTest, report("a", passedCase, dockerCase(s))+"exit 1", nil)
			wantNoDocker(t, fmt.Sprintf("signature %d in the body", i), rec, "T.docker")
		}
		cases, err := ParseJUnit(strings.NewReader(`<testsuite><testcase name="m"><failure message="` + sig + `"/></testcase></testsuite>`))
		if err != nil || len(cases) != 1 || !cases[0].NoDocker {
			t.Errorf("signature %d in the message attribute: no match (err %v)", i, err)
		}
	}
}

func TestDockerMissingNeedsAFailure(t *testing.T) {
	f := setup(t)
	sig := wantSignatures[0]
	for _, kind := range []Kind{KindBuild, KindTest, KindLint} {
		wantNoDocker(t, string(kind), dockerVerify(t, f, kind, say(sig)+"exit 0", nil), "none")
	}
	rec := dockerVerify(t, f, KindTest, report("a", passedCase)+say(sig)+"exit 0", nil)
	wantNoDocker(t, "a passing test", rec, "none")
	// A report can carry a failed case beside an exit of 0, and it fails the verify.
	rec = dockerVerify(t, f, KindTest, report("a", dockerCase(sig))+"exit 0", nil)
	wantNoDocker(t, "a failed case with exit 0", rec, "T.docker")
}

func TestDockerMissingReadsOnlyFailedTests(t *testing.T) {
	f := setup(t)
	sig := wantSignatures[0]
	loud := `<testcase classname="T" name="loud"><failure message="boom"/><system-out>` + sig + `</system-out></testcase>`
	skip := `<testcase classname="T" name="skip"><skipped message="` + sig + `">` + sig + `</skipped></testcase>`
	rec := dockerVerify(t, f, KindTest, report("a", plainCase, loud, skip)+say(sig)+"exit 1", nil)
	wantNoDocker(t, "signatures outside the failure text", rec, "none")
}

func TestDockerMissingTwoFailuresInOneCase(t *testing.T) {
	for _, el := range []string{"failure", "error"} {
		in := `<testsuite><testcase name="two"><` + el + `>` + wantSignatures[0] + `</` + el + `><` + el + ` message="later">other</` + el + `></testcase></testsuite>`
		cases, err := ParseJUnit(strings.NewReader(in))
		if err != nil || len(cases) != 1 || !cases[0].Failed || !cases[0].NoDocker {
			t.Errorf("%s: the first of two is not matched (err %v)", el, err)
		}
	}
}

func TestDockerMissingBuildFailureBesideASkip(t *testing.T) {
	f := setup(t)
	built := `<testcase classname="pkg" name="[build failed]"><failure/></testcase>`
	rec := dockerVerify(t, f, KindTest, report("a", built, skippedCase)+say(wantSignatures[0])+"exit 1", nil)
	wantNoDocker(t, "an empty failed case", rec, "none")
}

// A verify fails on an earlier failure that did not run again, though its
// command did not.
func TestDockerMissingNeedsAFreshFailure(t *testing.T) {
	f := setup(t)
	s := Settings{RepoDir: f.repoDir, Reports: []string{"build/*/TEST.xml"}, TimeoutS: 60,
		Shards: []Shard{{Name: "one", Run: []string{say(wantSignatures[0])}}}}
	prev := &Record{Kind: KindTest, HeadSHA: testutil.Git(t, f.repoDir, "rev-parse", "HEAD"), CleanTree: true,
		Failed: []string{"T.old"}, Shards: []ShardResult{{Name: "one", Ran: true, Failed: []string{"T.old"}}}}
	rec := runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: prev, Settings: &s})
	if rec.Passed {
		t.Fatal("setup: the sharded rerun passed")
	}
	wantNoDocker(t, "sharded", rec, "none")

	s.Shards = nil
	s.RerunFailed = &config.RerunFailed{Command: say(wantSignatures[0]) + ":", Each: "{id}"}
	rec = runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, Rerun: true, Prev: prev, Settings: &s})
	if rec.Passed {
		t.Fatal("setup: the rerun passed")
	}
	wantNoDocker(t, "unsharded", rec, "none")
}

func TestDockerMissingSkipBesideACompileError(t *testing.T) {
	f := setup(t)
	rec := dockerVerify(t, f, KindTest, report("a", passedCase, skippedCase)+say(wantSignatures[0])+"exit 1", nil)
	wantNoDocker(t, "results and none failed", rec, "none")
}

func TestDockerMissingInOutput(t *testing.T) {
	f := setup(t)
	sig := wantSignatures[0]
	noise := "head -c 1200000 /dev/zero | tr '\\0' x; echo; "
	for _, to := range []string{"", ">&2 "} {
		rec := dockerVerify(t, f, KindTest, noise+to+say(sig)+"yes filler | head -n 2000; exit 1", nil)
		wantNoDocker(t, "past 1 MiB "+to, rec, "")
		tail, err := LogTail(f.stateDir, rec.N)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(tail, sig) {
			t.Fatal("setup: the stored tail holds the signature")
		}
	}
	rec := dockerVerify(t, f, KindTest, "printf %s "+shellQuote(sig[:12])+"; printf %s "+shellQuote(sig[12:])+" >&2; exit 1", nil)
	wantNoDocker(t, "one half on each stream", rec, "none")

	for i, sig := range wantSignatures {
		for cut := range sig {
			var m dockerMatcher
			for _, part := range []string{strings.Repeat("x", 200) + sig[:cut], sig[cut:] + "y"} {
				if n, err := m.Write([]byte(part)); n != len(part) || err != nil {
					t.Fatalf("Write = %d, %v", n, err)
				}
			}
			if !m.found.Load() {
				t.Errorf("signature %d split at %d: no match", i, cut)
			}
		}
		var m dockerMatcher
		for j := range len(sig) {
			_, _ = m.Write([]byte{sig[j]})
		}
		if !m.found.Load() {
			t.Errorf("signature %d a byte at a time: no match", i)
		}
	}
}

func TestDockerMissingPerShard(t *testing.T) {
	f := setup(t)
	shard := func(name, command string) Shard {
		return Shard{Name: name, Run: []string{command}, Reports: []string{"build/" + name + "/*.xml"}}
	}
	plain := shard("plain", report("plain", plainCase)+"exit 1")
	silent := shard("silent", say(wantSignatures[0])+"exit 1")
	loud := shard("loud", ">&2 "+say(wantSignatures[0])+"exit 1")
	named := shard("named", report("named", dockerCase(wantSignatures[0]))+"exit 1")
	passing := shard("passing", say(wantSignatures[0])+"exit 0")
	for _, tc := range []struct {
		name   string
		shards []Shard
		want   string
	}{
		{"a plain failure beside a silent shard", []Shard{plain, silent}, ""},
		{"the same on stderr", []Shard{plain, loud}, ""},
		{"a failed test's own text", []Shard{plain, named}, "T.docker"},
		{"the first match is kept", []Shard{named, silent, plain}, "T.docker"},
		{"a passing shard beside a plain failure", []Shard{passing, plain}, "none"},
	} {
		writeShards(t, f, shardedSettings(f, tc.shards, "", nil))
		wantNoDocker(t, tc.name, runOpts(t, Options{StateDir: f.stateDir, Kind: KindTest, AllShards: true}), tc.want)
	}
}

func TestDockerMissingInBuildAndLint(t *testing.T) {
	f := setup(t)
	fails := say(wantSignatures[0]) + "exit 1"
	wantNoDocker(t, "build", dockerVerify(t, f, KindBuild, fails, nil), "")
	wantNoDocker(t, "lint", dockerVerify(t, f, KindLint, fails, nil), "")

	for _, to := range []string{"", ">&2 "} {
		writeShards(t, f, buildSettings(f, []Shard{{Name: "a", Run: []string{"exit 1"}}, {Name: "b", Run: []string{to + fails}}, {Name: "c", Run: []string{"exit 1"}}}, "", nil))
		wantNoDocker(t, "sharded build "+to, buildRun(t, f, Options{}), "")
	}
	writeShards(t, f, buildSettings(f, []Shard{{Name: "a", Run: []string{"exit 1"}}, {Name: "b", Run: []string{say(wantSignatures[0])}}}, "", nil))
	wantNoDocker(t, "a passing build shard", buildRun(t, f, Options{}), "none")
}

// timedOutAt is a context whose deadline passes once the file marker exists, so
// a command times out where it says and not where a slow machine has got to.
type timedOutAt struct {
	context.Context
	marker string
	done   chan struct{}
}

func (c timedOutAt) Done() <-chan struct{} { return c.done }

func (c timedOutAt) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c timedOutAt) watch() {
	for {
		if _, err := os.Stat(c.marker); err == nil {
			close(c.done)
			return
		}
		select {
		case <-c.Context.Done():
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestDockerMissingAfterATimeout(t *testing.T) {
	f := setup(t)
	sig := wantSignatures[0]
	marker := filepath.Join(t.TempDir(), "cut")
	cut := ": > " + shellQuote(marker) + "; sleep 30"
	unsharded := func(kind Kind, command string) Settings {
		s := shardedSettings(f, nil, "", nil)
		if s.Test = command; kind == KindBuild {
			s.Build = command
		}
		return s
	}
	one := func(command string) []Shard { return []Shard{{Name: "one", Run: []string{command}}} }
	failed := report("a", dockerCase(sig)) + cut
	output := "rm -rf build; " + say(sig) + cut
	for _, tc := range []struct {
		name, want string
		kind       Kind
		settings   Settings
	}{
		{"a failed case", "T.docker", KindTest, unsharded(KindTest, failed)},
		{"the output alone", "none", KindTest, unsharded(KindTest, output)},
		{"a build", "none", KindBuild, unsharded(KindBuild, output)},
		{"a failed case in a shard", "T.docker", KindTest, shardedSettings(f, one(failed), "", nil)},
		{"a shard's output alone", "none", KindTest, shardedSettings(f, one(output), "", nil)},
		{"a sharded build", "none", KindBuild, buildSettings(f, one(output), "", nil)},
	} {
		_ = os.Remove(marker)
		ctx := timedOutAt{t.Context(), marker, make(chan struct{})}
		go ctx.watch()
		rec, err := Run(ctx, Options{StateDir: f.stateDir, Kind: tc.kind, Settings: &tc.settings, Stdout: io.Discard, Stderr: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		if !rec.TimedOut {
			t.Fatalf("setup: %s did not time out", tc.name)
		}
		wantNoDocker(t, tc.name, rec, tc.want)
	}
}

func TestDockerMissingIgnoresAConnectionRefused(t *testing.T) {
	f := setup(t)
	const refused = "Connection refused: localhost:4566"
	wantNoDocker(t, "in a failed test", dockerVerify(t, f, KindTest, report("a", dockerCase(refused))+"exit 1", nil), "none")
	wantNoDocker(t, "in the output", dockerVerify(t, f, KindTest, "rm -rf build; "+say(refused)+"exit 1", nil), "none")
}

func TestDockerMissingIsNotStored(t *testing.T) {
	f := setup(t)
	rec := dockerVerify(t, f, KindTest, report("a", dockerCase(wantSignatures[0]))+"exit 1", func(s *Settings) { s.TestHistory = true })
	wantNoDocker(t, "setup", rec, "T.docker")
	stored, err := os.ReadFile(filepath.Join(f.stateDir, recordsDir, fmt.Sprintf("%04d.json", rec.N)))
	if err != nil {
		t.Fatal(err)
	}
	rec.NoDocker = nil
	want, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(want) || strings.Contains(string(stored), "NoDocker") {
		t.Error("the stored record says more than it did")
	}
	cases, err := os.ReadFile(casesPath(f.stateDir, rec.N))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(cases), `[{"ID":"T.docker","Failed":true,"Skipped":false,"Duration":0,"File":""}]`; got != want {
		t.Errorf("stored cases = %s, want %s", got, want)
	}
}
