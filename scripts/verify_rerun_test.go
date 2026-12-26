// scripts/verify-rerun.sh, the command this repository's fugaro.yaml names as
// commands.rerun_failed: the failed test IDs `fugaro verify` hands a retry, one
// argument each. The wrapper the script runs reads its own arguments only up to
// the command it was given (internal/verify/gotestjunit's Usage, main.go), so
// where the `-json` sits is the difference between a retry that runs and one
// that dies in the wrapper's own flag parsing before any test starts -- a
// failure the verify record then reads as the tests still failing, with nothing
// in it to say the rerun never ran. The four IDs of this repository's own retry
// (three packages that failed to build, one test to re-run) are what the
// fixture below stands in for: a real Go toolchain and a real `go test`, over a
// module whose gotestjunit is a stub of the same contract, with no network.
//
// The build cache a rebuild frees first (D3505) is seeded the same way: entries
// written as go writes them, on both sides of the job's own start, so what the
// script deletes and what it keeps can be read without a 3.7 GiB compile.
package scripts_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/verify"
)

// stubWrapper is the fixture's internal/verify/gotestjunit: only --junitfile
// and a command after it, the real one's Usage. An argument it does not know
// exits 2 before the command runs, which is the whole point of running the
// script against it, and each run echoes the command it was handed so the test
// can read what the script asked `go test` for.
const stubWrapper = `package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	file := flag.String("junitfile", "", "the JUnit XML report to write")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: gotestjunit --junitfile FILE <command> [args...]")
	}
	flag.Parse()
	args := flag.Args()
	if *file == "" || len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	fmt.Fprintf(os.Stderr, "gotestjunit-args: %s\n", strings.Join(args, " "))
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	code := 0
	if err := cmd.Run(); err != nil {
		code = 1
	}
	if dir := filepath.Dir(*file); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "gotestjunit: %v\n", err)
			os.Exit(1)
		}
	}
	doc := ` + "`" + `<testsuites><testsuite name="example.com/m/pkg/ok" tests="1"><testcase classname="example.com/m/pkg/ok" name="TestOK"/></testsuite></testsuites>` + "`" + `
	// A package that ran no test carries no case, the real wrapper's own rule
	// (results, main.go): the script's build-only path has to write its own.
	if strings.Contains(strings.Join(args, " "), "-run ^$") {
		doc = ` + "`" + `<testsuites></testsuites>` + "`" + `
	}
	if err := os.WriteFile(*file, []byte(doc), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "gotestjunit: %v\n", err)
		os.Exit(1)
	}
	os.Exit(code)
}
`

// fixture is a checkout the script runs in, with the state directory holding
// the verify settings the runner writes once at bootstrap: their mtime is the
// job's own start, the line the build cache is freed against (D3505).
type fixture struct {
	dir   string
	state string
}

// writeFixture lays a checkout down: a module of the files given, and the settings.
func writeFixture(t *testing.T, files map[string]string) fixture {
	t.Helper()
	f := fixture{dir: t.TempDir()}
	files["go.mod"] = "module example.com/m\n\ngo 1.21\n"
	for name, body := range files {
		path := filepath.Join(f.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.state = filepath.Join(f.dir, "state")
	if err := os.MkdirAll(f.state, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state, "workflow.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// rerunFixture is a module holding the stub wrapper and one passing package, so
// the script has something real to hand `go test` and the retry needs no
// network and no home directory: what the reports and the arguments are read
// from.
func rerunFixture(t *testing.T) fixture {
	t.Helper()
	return writeFixture(t, map[string]string{
		"pkg/ok/ok_test.go":                   "package ok\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n",
		"internal/verify/gotestjunit/main.go": stubWrapper,
	})
}

// bareFixture is the same checkout with no wrapper and no package to build: the
// script runs `go test` plain (see the header) and the build fails on the
// package, which is what a `[build failed]` id names and what the cache cases
// run. A checkout with nothing to compile costs a twentieth of a second where
// the toolchain's own costs fifteen -- this package's tests share one 15m cap
// with every other package of the tree (commands.test), and what these cases
// read is which files the script touched, a decision it makes before any
// compile.
func bareFixture(t *testing.T) fixture {
	t.Helper()
	return writeFixture(t, map[string]string{})
}

// rerun is what a fixture run leaves behind: the checkout, the script's output
// and error, and the cache files the fixture wrote, split by who wrote them.
type rerun struct {
	dir string
	out string
	err error
	// job is what the job's own verify wrote, baked what the image's bake did.
	job   []string
	baked []string
}

// all is every cache file the fixture wrote, both sides of the job's start.
func (r rerun) all() []string { return append(append([]string{}, r.job...), r.baked...) }

// seedEntry writes one build-cache entry the way go writes it: an index file
// named after the action, holding `v1 <action> <output> <size> <stored>` -- the
// stored time last, in nanoseconds -- and the output's data file beside it.
// mtime is set apart from stored on purpose: go rewrites an mtime to the time
// the entry was last read, so the two disagree for anything the first verify
// touched, and only stored can say who wrote an entry.
func seedEntry(t *testing.T, cache, action, output string, size int, stored, mtime time.Time) (index, data string) {
	t.Helper()
	index = filepath.Join(cache, action[:2], action+"-a")
	data = filepath.Join(cache, output[:2], output+"-d")
	for _, path := range []string{index, data} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	line := fmt.Sprintf("v1 %s %s %20d %20d\n", action, output, size, stored.UnixNano())
	if err := os.WriteFile(index, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(data, []byte(strings.Repeat("x", size)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{index, data} {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	return index, data
}

// seedJobCache fills the fixture's build cache with the entries these cases are
// about, anchor being the job's own start. A baked entry the first verify read
// carries a fresh mtime and an old stored time, which is the pair a deletion by
// mtime gets wrong; the empty output is named by an entry on each side, which
// is the pair a deletion by entry alone gets wrong.
func seedJobCache(t *testing.T, home string, anchor time.Time) (cache string, job, baked []string) {
	t.Helper()
	cache = filepath.Join(home, "go-build")
	now := time.Now()
	id := func(c byte) string { return strings.Repeat(string(c), 64) }
	old, own := anchor.Add(-time.Hour), anchor.Add(30*time.Minute)
	entry := func(action, output byte, size int, stored, mtime time.Time) (string, string) {
		return seedEntry(t, cache, id(action), id(output), size, stored, mtime)
	}
	aIndex, aData := entry('a', 'b', 4096, old, old)
	rIndex, rData := entry('c', 'd', 4096, old, now)
	jIndex, jData := entry('e', 'f', 8192, own, own)
	sIndex, sData := entry('1', '0', 0, old, old)
	entry('2', '0', 0, own, own)
	// go stores a cached executable's output as a directory, not a file: rm -rf
	// is what frees it, and a plain rm leaves it and its bytes behind.
	if err := os.Remove(jData); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(jData, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jData, "exe"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	job = []string{jIndex, jData, filepath.Join(cache, id('2')[:2], id('2')+"-a")}
	baked = []string{aIndex, aData, rIndex, rData, sIndex, sData}
	return cache, job, baked
}

// runRerun runs the repository's script from a fixture checkout with the IDs
// given -- a package whose whole result failed, one test to re-run, or either
// alone -- and answers what the run left behind.
func runRerun(t *testing.T, f fixture, ids ...string) rerun {
	t.Helper()
	script, err := filepath.Abs("verify-rerun.sh")
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(f.dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	anchor := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(f.state, "workflow.json"), anchor, anchor); err != nil {
		t.Fatal(err)
	}
	cache, job, baked := seedJobCache(t, home, anchor)
	var env []string
	for _, e := range os.Environ() {
		switch name, _, _ := strings.Cut(e, "="); name {
		case "HOME", "GOCACHE", "GOPATH", "GOFLAGS", "GOPROXY", "GOTOOLCHAIN", "FUGARO_STATE_DIR":
		default:
			env = append(env, e)
		}
	}
	env = append(env,
		"HOME="+home,
		"GOCACHE="+cache,
		"GOPATH="+filepath.Join(home, "go"),
		"GOFLAGS=-mod=mod",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
		"FUGARO_STATE_DIR="+f.state,
	)
	cmd := exec.Command("sh", append([]string{script}, ids...)...)
	cmd.Dir = f.dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return rerun{dir: f.dir, out: string(out), err: err, job: job, baked: baked}
}

// ran checks the script got as far as handing `go test` the package, which the
// build failure names: a case that asserts a file was kept would otherwise pass
// on a script that never ran at all.
func ran(t *testing.T, r rerun) {
	t.Helper()
	if !strings.Contains(r.out, "example.com/m/pkg/gone") {
		t.Errorf("the retry never reached `go test`, so the run says nothing about the cache:\n%s", r.out)
	}
}

// gone and kept read the fixture's cache after a run.
func gone(t *testing.T, paths []string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("the re-run kept %s, which this job's own verify wrote: the rebuild runs in the disk that killed it (F9)", path)
		}
	}
}

func kept(t *testing.T, paths []string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the re-run freed %s, which the image baked: the rebuild is the cold compile that gets killed (F9): %v", path, err)
		}
	}
}

// TestVerifyRerunFreesTheJobsOwnCacheOnABuildFailure: the rebuild of a package
// whose whole result failed has to fit the memory the first verify's own cache
// has already taken -- 3.7 GiB of the job's 8 GiB disk in run f51b, where both
// re-runs were killed again -- so the re-run frees the entries this job wrote
// and keeps the image's bake (D3505). What tells them apart is when an entry
// was stored, never its mtime: go rewrites an mtime to the time the entry was
// last read, so the baked objects the first verify reused look as fresh as the
// ones it wrote, and a deletion by mtime would take the baked graph with it --
// the cold compile this is here to avoid.
//
// The run exits non-zero, because the fixture has no package to build: the
// freeing happens before any compile, which is what this pins, and the run's
// own reports and arguments are the passing fixture's cases below.
func TestVerifyRerunFreesTheJobsOwnCacheOnABuildFailure(t *testing.T) {
	r := runRerun(t, bareFixture(t), "example.com/m/pkg/gone.[build failed]")
	ran(t, r)
	gone(t, r.job)
	kept(t, r.baked)
}

// TestVerifyRerunFreesTheCacheOnRequest: the review brief frees the job's own
// entries before a reviewer's first compile, and no test runs for it.
func TestVerifyRerunFreesTheCacheOnRequest(t *testing.T) {
	r := runRerun(t, bareFixture(t), "--free-cache")
	if r.err != nil || r.out != "" {
		t.Fatalf("err = %v, output = %q, want a silent success", r.err, r.out)
	}
	gone(t, r.job)
	kept(t, r.baked)
}

// TestVerifyRerunKeepsTheCacheForATestFailure: only a `[build failed]` id
// rebuilds a package, and only that rebuild needs the room. A re-run of a
// failed test compiles nothing new, so it frees nothing -- not even the entries
// this job wrote, which the package it re-runs is already built from. Its ID
// names the same absent package for the same reason the case above does: what
// is under test is which files the run touches, not what builds.
func TestVerifyRerunKeepsTheCacheForATestFailure(t *testing.T) {
	r := runRerun(t, bareFixture(t), "example.com/m/pkg/gone.TestGone")
	ran(t, r)
	kept(t, r.all())
}

// TestVerifyRerunKeepsAnIncompletePackageFailed: neither a build nor the named
// tests stand for a package's whole suite, so the re-run writes the [incomplete]
// case again, runs nothing for it, and says what does clear it.
func TestVerifyRerunKeepsAnIncompletePackageFailed(t *testing.T) {
	r := runRerun(t, bareFixture(t), "example.com/m/pkg/gone.[incomplete]", "example.com/m/pkg/gone.[incomplete]")
	var exit *exec.ExitError
	if !errors.As(r.err, &exit) {
		t.Errorf("err = %v, want a non-zero exit", r.err)
	}
	if want := "verify-rerun: example.com/m/pkg/gone ended early; run `fugaro verify test` again on this commit\n"; r.out != want {
		t.Errorf("output = %q, want %q and no `go test`", r.out, want)
	}
	f, err := os.Open(filepath.Join(r.dir, "reports", "rerun-incomplete.xml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cases, err := verify.ParseJUnit(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 || cases[0].ID != "example.com/m/pkg/gone.[incomplete]" || !cases[0].Failed {
		t.Errorf("the report holds %+v, want the one failed [incomplete] case", cases)
	}
	kept(t, r.all())
}

// TestVerifyRerunAsksForLessParallelismAndWritesBothReports: the one run both
// kinds of ID are handed, which the two cases above and below do not make. The
// retry runs at -p 1, below commands.test's -p 2, because a test that failed
// under the first run's memory pressure is not re-run under the same pressure
// (owner ruling 2026-12-04); the package whose whole result failed is built and
// not run -- a -run name matches no test in it that never compiled, and the
// whole suite does not fit the wall for the largest packages -- and neither
// path caps `go test`'s own clock, so the step's `timeouts.verify` is the one
// that can stop a retry. And a retry that writes no report is what leaves the
// old failures looking like they still fail: a package's id is cleared by a
// case of that package appearing (verify.packageRan), so the package path's
// report is what has to carry one.
//
// One run answers both, and this file runs the script once for it: the fixture
// builds the toolchain, and the `scripts` package's tests share one 15m cap
// with every other package of the tree (commands.test) that it sits at.
func TestVerifyRerunAsksForLessParallelismAndWritesBothReports(t *testing.T) {
	r := runRerun(t, rerunFixture(t), "example.com/m/pkg/ok.[build failed]", "example.com/m/pkg/ok.TestOK")
	if r.err != nil {
		t.Fatalf("the retry failed with %v, and a retry that exits non-zero stops the whole test command after it:\n%s", r.err, r.out)
	}
	for _, report := range []string{"rerun-tree.xml", "rerun.xml"} {
		body, err := os.ReadFile(filepath.Join(r.dir, "reports", report))
		if err != nil {
			t.Fatalf("the retry wrote no %s, so `fugaro verify` counts the old failures as still failing: %v\n%s", report, err, r.out)
		}
		if !strings.Contains(string(body), `classname="example.com/m/pkg/ok"`) {
			t.Errorf("%s holds no case of the package, so a package-level id could not clear:\n%s", report, body)
		}
	}
	var runs []string
	for _, line := range strings.Split(r.out, "\n") {
		if args, ok := strings.CutPrefix(line, "gotestjunit-args: "); ok {
			runs = append(runs, args)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("the retry ran go test %d times, want the package and the test:\n%s", len(runs), r.out)
	}
	for _, args := range runs {
		if !strings.Contains(" "+args+" ", " -p 1 ") {
			t.Errorf("the retry ran `go test %s`, want -p 1 there", args)
		}
		if !strings.Contains(" "+args+" ", " -timeout 0 ") {
			t.Errorf("the retry ran `go test %s`, want no clock of go test's own", args)
		}
	}
	whole, named := runs[0], runs[1]
	if !strings.HasSuffix(whole, " -run ^$ example.com/m/pkg/ok") {
		t.Errorf("the package path ran `go test %s`, want the package built with no test selected", whole)
	}
	if !strings.Contains(named, "-run ^(TestOK)$ example.com/m/pkg/ok") {
		t.Errorf("the test path ran `go test %s`, want the one test selected", named)
	}
}
