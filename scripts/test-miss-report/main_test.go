package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/ciselect"
)

// The command is the report of the failures a labelled selection would have
// missed. The selector's package question is stubbed and the diff is a real git
// call in a temp checkout, so a case says which failures are misses without a
// module for `go list` to read.

// testMap opts app in, with the doctor area.
const testMap = `{"version":1,"packages":["app"],"labels":{"doctor":["app/doctor*.go"]}}`

// doctorTest is a test file of app, labelled doctor, declaring two tests.
const doctorTest = "package app\n\n//fugaro:labels doctor\n\nimport \"testing\"\n\nfunc TestDoctor(t *testing.T) {}\n\nfunc TestDoctorSlow(t *testing.T) {}\n"

// write lays one file into the checkout, making the directories first.
func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// git runs one git command in the checkout and returns its standard output.
func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// repo is a checkout with one commit, and the base its head.
func repo(t *testing.T, files map[string]string) (root, base string) {
	t.Helper()
	root = t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "config", "user.email", "test@example.com")
	git(t, root, "config", "user.name", "test")
	for rel, body := range files {
		write(t, root, rel, body)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "base")
	return root, git(t, root, "rev-parse", "HEAD")
}

// appRepo is a checkout of app, with the map, a doctor source file and the
// doctor-labelled test file committed.
func appRepo(t *testing.T) (root, base string) {
	t.Helper()
	return repo(t, map[string]string{
		"go.mod":                    "module github.com/dimipaun/fugaro\n\ngo 1.27\n",
		"docs/test-labels/map.json": testMap,
		"app/doctor.go":             "package app\n",
		"app/doctor_test.go":        doctorTest,
	})
}

// stubPackages answers the selector's package question with the given packages.
func stubPackages(t *testing.T, packages ...string) {
	t.Helper()
	restore := selectPackages
	selectPackages = func(context.Context, ciselect.Input) ciselect.VerifySelection {
		return ciselect.VerifySelection{Packages: packages, Reason: "stubbed"}
	}
	t.Cleanup(func() { selectPackages = restore })
}

// report runs the live report and returns what it printed.
func report(t *testing.T, root, base, failed string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(context.Background(), &out, root, base, failed, ""); err != nil {
		t.Fatalf("run: %v", err)
	}
	return strings.TrimSpace(out.String())
}

// failedFile writes the given `<package>\t<Test>` lines and returns the path.
func failedFile(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "test-failed.txt")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestMissReportPrintsTheMissedFailure: a failure outside the selection is a
// miss and is printed; a failure inside it is not.
func TestMissReportPrintsTheMissedFailure(t *testing.T) {
	root, base := appRepo(t)
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	stubPackages(t, "./app")
	failed := failedFile(t,
		"github.com/dimipaun/fugaro/app\tTestOther",
		"github.com/dimipaun/fugaro/app\tTestDoctor",
	)
	if got, want := report(t, root, base, failed), "./app TestOther"; got != want {
		t.Fatalf("out = %q, want %q", got, want)
	}
}

// TestMissReportASelectedTestCoversItsSubtests: the selector names top-level
// tests and its -run pattern runs their subtests, so a failed subtest whose
// parent is selected is no miss; one whose parent is not selected still is.
func TestMissReportASelectedTestCoversItsSubtests(t *testing.T) {
	root, base := appRepo(t)
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	stubPackages(t, "./app")
	failed := failedFile(t,
		"github.com/dimipaun/fugaro/app\tTestDoctor/one",
		"github.com/dimipaun/fugaro/app\tTestOther/two",
	)
	if got, want := report(t, root, base, failed), "./app TestOther/two"; got != want {
		t.Fatalf("out = %q, want %q", got, want)
	}
}

// TestMissReportWholePackageIsNoMiss: a package the selector runs whole runs
// every test of it, so nothing is missed.
func TestMissReportWholePackageIsNoMiss(t *testing.T) {
	root, base := repo(t, map[string]string{
		"go.mod":                    "module github.com/dimipaun/fugaro\n\ngo 1.27\n",
		"docs/test-labels/map.json": `{"version":1,"packages":[],"labels":{}}`,
		"app/doctor.go":             "package app\n",
		"app/doctor_test.go":        doctorTest,
	})
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	stubPackages(t, "./app")
	failed := failedFile(t, "github.com/dimipaun/fugaro/app\tTestOther")
	if got := report(t, root, base, failed); got != "" {
		t.Fatalf("out = %q, want nothing", got)
	}
}

// TestMissReportDoubtIsNoMiss is the red step's other half: a change the
// selector cannot place runs everything, so nothing is missed.
func TestMissReportDoubtIsNoMiss(t *testing.T) {
	root, base := appRepo(t)
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	stubPackages(t)
	failed := failedFile(t, "github.com/dimipaun/fugaro/app\tTestOther")
	if got := report(t, root, base, failed); got != "" {
		t.Fatalf("out = %q, want nothing", got)
	}
}

// TestMissReportPackageNotReachedIsAMiss: a package the change does not reach
// is not selected at all, so a failure there is a miss too.
func TestMissReportPackageNotReachedIsAMiss(t *testing.T) {
	root, base := appRepo(t)
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	stubPackages(t, "./app")
	failed := failedFile(t, "github.com/dimipaun/fugaro/other\tTestThing")
	if got, want := report(t, root, base, failed), "./other TestThing"; got != want {
		t.Fatalf("out = %q, want %q", got, want)
	}
}

// TestMissReportReadsADirectoryOfArtifacts: the failed tests come from a
// directory of artifacts, each in its own subdirectory, as gh run download
// writes them.
func TestMissReportReadsADirectoryOfArtifacts(t *testing.T) {
	root, base := appRepo(t)
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	stubPackages(t, "./app")
	dir := t.TempDir()
	write(t, dir, "test-failed-cli/app.tsv", "github.com/dimipaun/fugaro/app\tTestOther\n")
	write(t, dir, "test-failed-rest/rest.tsv", "github.com/dimipaun/fugaro/other\tTestThing\n")
	if got, want := report(t, root, base, dir), "./app TestOther\n./other TestThing"; got != want {
		t.Fatalf("out = %q, want %q", got, want)
	}
}

// TestMissReportReplayPrintsTheMisses is the red step: a failure outside the
// selection for a commit's change prints nothing until the replay exists, and
// once it does it is printed with the commit it failed in.
//
// The working tree carries a change no commit does (a go.mod edit), so the case
// also pins the replay's diff: it must measure the commit's own change, base to
// head, not the checkout's working tree. go.mod is a path the map cannot place,
// so were the diff taken against the working tree the package would run whole
// and the miss would vanish.
func TestMissReportReplayPrintsTheMisses(t *testing.T) {
	root, base := appRepo(t)
	stubPackages(t, "./app")
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "head")
	head := git(t, root, "rev-parse", "HEAD")
	write(t, root, "go.mod", "module github.com/dimipaun/fugaro\n\ngo 1.27\n\n// worktree\n")
	replay := filepath.Join(t.TempDir(), "replay.tsv")
	body := base + "\t" + head + "\tgithub.com/dimipaun/fugaro/app\tTestOther\n" +
		base + "\t" + head + "\tgithub.com/dimipaun/fugaro/app\tTestDoctor\n"
	if err := os.WriteFile(replay, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), &out, root, "", "", replay); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got, want := strings.TrimSpace(out.String()), head+" ./app TestOther"; got != want {
		t.Fatalf("out = %q, want %q", got, want)
	}
}

// TestMissReportRefusesNoBase: the live report has nothing to measure from.
func TestMissReportRefusesNoBase(t *testing.T) {
	if err := run(context.Background(), &bytes.Buffer{}, t.TempDir(), "", failedFile(t, "a\tTestB"), ""); err == nil {
		t.Fatal("a live report with no base was accepted")
	}
}

// TestMissReportRefusesBothModes: --replay carries its own base and heads, so
// the live flags are not read with it.
func TestMissReportRefusesBothModes(t *testing.T) {
	if err := run(context.Background(), &bytes.Buffer{}, t.TempDir(), "base", "failed", "replay"); err == nil {
		t.Fatal("--replay with --base was accepted")
	}
}

// TestMissReportRefusesNothingToReport: neither mode named.
func TestMissReportRefusesNothingToReport(t *testing.T) {
	if err := run(context.Background(), &bytes.Buffer{}, t.TempDir(), "", "", ""); err == nil {
		t.Fatal("a report with no input was accepted")
	}
}
