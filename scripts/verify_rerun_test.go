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
package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

// rerunFixture is a module holding the stub wrapper and one passing package, so
// the script has something real to hand `go test` and the retry needs no
// network and no home directory.
func rerunFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":                              "module example.com/m\n\ngo 1.21\n",
		"pkg/ok/ok_test.go":                   "package ok\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n",
		"internal/verify/gotestjunit/main.go": stubWrapper,
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// runRerun runs the repository's script from a fixture checkout with the two
// kinds of ID a retry is handed: a package whose whole result failed, and one
// test to re-run. It answers the checkout, the script's output and its error.
func runRerun(t *testing.T) (string, string, error) {
	t.Helper()
	dir := rerunFixture(t)
	script, err := filepath.Abs("verify-rerun.sh")
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, e := range os.Environ() {
		switch name, _, _ := strings.Cut(e, "="); name {
		case "HOME", "GOCACHE", "GOPATH", "GOFLAGS", "GOPROXY", "GOTOOLCHAIN":
		default:
			env = append(env, e)
		}
	}
	env = append(env,
		"HOME="+home,
		"GOCACHE="+filepath.Join(home, "go-build"),
		"GOPATH="+filepath.Join(home, "go"),
		"GOFLAGS=-mod=mod",
		"GOPROXY=off",
		"GOTOOLCHAIN=local",
	)
	cmd := exec.Command("sh", script, "example.com/m/pkg/ok.[build failed]", "example.com/m/pkg/ok.TestOK")
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return dir, string(out), err
}

// TestVerifyRerunWritesBothKindsOfReport: a retry that writes no report is what
// leaves the old failures looking like they still fail, and the two kinds of ID
// cover a package that never built and a test to re-run. A package's id is
// cleared by a case of that package appearing (verify.packageRan), so the
// package path's report is what has to carry one.
func TestVerifyRerunWritesBothKindsOfReport(t *testing.T) {
	dir, out, err := runRerun(t)
	if err != nil {
		t.Fatalf("the retry failed with %v, and a retry that exits non-zero stops the whole test command after it:\n%s", err, out)
	}
	for _, report := range []string{"rerun-tree.xml", "rerun.xml"} {
		body, err := os.ReadFile(filepath.Join(dir, "reports", report))
		if err != nil {
			t.Fatalf("the retry wrote no %s, so `fugaro verify` counts the old failures as still failing: %v\n%s", report, err, out)
		}
		if !strings.Contains(string(body), `classname="example.com/m/pkg/ok"`) {
			t.Errorf("%s holds no case of the package, so a package-level id could not clear:\n%s", report, body)
		}
	}
}

// TestVerifyRerunAsksForLessParallelism: the retry runs at -p 1, below
// commands.test's -p 2, because a test that failed under the first run's memory
// pressure is not re-run under the same pressure (owner ruling 2026-12-04). The
// package whose whole result failed is built and not run -- a -run name matches
// no test in it that never compiled, and the whole suite does not fit the wall
// for the largest packages -- and neither path caps `go test`'s own clock, so
// the step's `timeouts.verify` is the one that can stop a retry.
func TestVerifyRerunAsksForLessParallelism(t *testing.T) {
	_, out, err := runRerun(t)
	if err != nil {
		t.Fatalf("the retry failed with %v:\n%s", err, out)
	}
	var runs []string
	for _, line := range strings.Split(out, "\n") {
		if args, ok := strings.CutPrefix(line, "gotestjunit-args: "); ok {
			runs = append(runs, args)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("the retry ran go test %d times, want the package and the test:\n%s", len(runs), out)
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
