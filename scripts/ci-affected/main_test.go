package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/ciselect"
)

// The command is the seam between the package selector and the label selector:
// what it prints without --tests is the packages, unchanged, and what it prints
// with it is one line per package, the tests of it a change reaches. The
// package selector is stubbed and the diff is a real git call in a temp
// checkout, so a case says what the labelled answer is without a module for
// `go list` to read.

// testMap opts app in, with the doctor area.
const testMap = `{"version":1,"packages":["app"],"labels":{"doctor":["app/doctor*.go"]}}`

// doctorTest is a test file of app, labelled doctor.
const doctorTest = "package app\n\n//fugaro:labels doctor\n\nimport \"testing\"\n\nfunc TestDoctor(t *testing.T) {}\n"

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

// git runs one git command in the checkout and returns its standard output. The
// environment is the test's own, so no user or system configuration is read.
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

// answer runs the command with the package selector stubbed, and returns what
// it printed and what it logged.
func answer(t *testing.T, root, base string, tests bool, packages ...string) (out, log string) {
	t.Helper()
	restore := selectVerify
	selectVerify = func(context.Context, string, string) ciselect.VerifySelection {
		return ciselect.VerifySelection{Packages: packages, Reason: "stubbed"}
	}
	t.Cleanup(func() { selectVerify = restore })
	var o, e bytes.Buffer
	if err := run(context.Background(), &o, &e, root, base, tests); err != nil {
		t.Fatalf("run: %v", err)
	}
	return strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
}

// TestCIAffectedTestsPrintsTheLabelledForm: behind --tests a package comes with
// the tests of it the change reaches, one line per package.
func TestCIAffectedTestsPrintsTheLabelledForm(t *testing.T) {
	root, base := repo(t, map[string]string{
		"docs/test-labels/map.json": testMap,
		"app/doctor.go":             "package app\n",
		"app/doctor_test.go":        doctorTest,
	})
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	out, log := answer(t, root, base, true, "./app")
	if want := "./app -run '^(TestDoctor)$'"; out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
	if !strings.Contains(log, "stubbed") {
		t.Fatalf("log = %q, want the selector's reason", log)
	}
}

// TestCIAffectedWithoutTestsIsUnchanged: without the flag the output is the
// packages on one line, exactly as before it existed.
func TestCIAffectedWithoutTestsIsUnchanged(t *testing.T) {
	root, base := repo(t, map[string]string{
		"docs/test-labels/map.json": testMap,
		"app/doctor.go":             "package app\n",
		"app/doctor_test.go":        doctorTest,
	})
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	out, _ := answer(t, root, base, false, "./app", "./other")
	if want := "./app ./other"; out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
}

// TestCIAffectedTestsWholeOutsideTheMap is the red step of the labels: until
// the map opts a package in, a doctor-only diff selects the whole package.
func TestCIAffectedTestsWholeOutsideTheMap(t *testing.T) {
	root, base := repo(t, map[string]string{
		"docs/test-labels/map.json": `{"version":1,"packages":[],"labels":{}}`,
		"app/doctor.go":             "package app\n",
		"app/doctor_test.go":        doctorTest,
	})
	write(t, root, "app/doctor.go", "package app\n\n// changed\n")
	out, _ := answer(t, root, base, true, "./app")
	if want := "./app"; out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
}

// TestCIAffectedTestsWithNoSelectionPrintsNothing: the doubt is still the empty
// answer, which the caller reads as "run everything".
func TestCIAffectedTestsWithNoSelectionPrintsNothing(t *testing.T) {
	root, base := repo(t, map[string]string{"app/doctor.go": "package app\n"})
	out, _ := answer(t, root, base, true)
	if out != "" {
		t.Fatalf("out = %q, want nothing", out)
	}
}

// TestCIAffectedRefusesNoBase: there is nothing to measure the change from.
func TestCIAffectedRefusesNoBase(t *testing.T) {
	if err := run(context.Background(), io.Discard, io.Discard, t.TempDir(), "", false); err == nil {
		t.Fatal("a run with no base was accepted")
	}
}
