package scripts_test

// The batch check: scripts/batch-check.sh, driven against a fake `git` and a
// fake `go` on PATH. No case fetches a remote, adds a worktree or builds
// anything: the fake git answers the fetch, worktree and diff the check makes,
// and the fake go records the packages it is given and fails the command a case
// names. What is measured is that the check runs the census and then the
// affected packages of the batch's range in a worktree of the merged branch,
// runs the whole tree when the selector names nothing, and fails naming the test
// go printed.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// scriptFakes is a private bin directory holding a fake `git` and `go`, both
// logging every call into one state directory, so a case can say what the check
// ran and where. The fake go prints the packages in $state/packages for `go run`
// (nothing when the file is absent) and fails any `go test` whose arguments hold
// the string in $state/test.fail.
type scriptFakes struct {
	bin   string
	state string
}

func newScriptFakes(t *testing.T) *scriptFakes {
	t.Helper()
	f := &scriptFakes{bin: t.TempDir(), state: t.TempDir()}
	writeExec(t, filepath.Join(f.bin, "git"), `#!/usr/bin/env bash
set -Eeuo pipefail
dir=${FAKE_GIT_DIR:?}
printf '%s\n' "$*" >>"$dir/gitcalls"
case "$1 ${2:-}" in
"fetch origin") printf '%s\n' "${3:-}" >"$dir/fetched" ;;
"worktree add") printf '%s\n' "${4:-}" >"$dir/tree"; mkdir -p "${4:-}" ;;
"worktree remove") [ -n "${4:-}" ] && rm -rf "${4:-}" ;;
"rev-parse "*) printf '%s\n' "${FAKE_GIT_BASE_SHA:-base-sha}" ;;
esac
exit 0
`)
	writeExec(t, filepath.Join(f.bin, "go"), `#!/usr/bin/env bash
set -Eeuo pipefail
dir=${FAKE_GO_DIR:?}
printf '%s\n' "$*" >>"$dir/gocalls"
printf '%s\n' "$PWD" >>"$dir/gocwd"
case "${1:-}" in
run)
  [ -f "$dir/packages" ] && cat "$dir/packages"
  ;;
test)
  if [ -f "$dir/test.fail" ]; then
    pat=$(cat "$dir/test.fail")
    case "$*" in
    *"$pat"*)
      printf '%s\n' "--- FAIL: TestBatchPackage (0.01s)"
      printf '%s\n' "FAIL"
      printf 'FAIL\tgithub.com/dimipaun/fugaro/x\t0.02s\n'
      exit 1
      ;;
    esac
  fi
  printf 'ok  \tgithub.com/dimipaun/fugaro/x\t0.01s\n'
  ;;
*)
  printf 'ok  \tgithub.com/dimipaun/fugaro/x\t0.01s\n'
  ;;
esac
`)
	return f
}

func (f *scriptFakes) calls(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.state, name))
	if err != nil {
		return ""
	}
	return string(b)
}

// cwdFor is the working directory of the one go invocation whose arguments hold
// needle. The fake go logs its call and its directory in the same order, so the
// Nth gocalls line pairs with the Nth gocwd line: a case can say which directory
// a specific invocation ran in, not merely that some invocation ran in one.
func (f *scriptFakes) cwdFor(t *testing.T, needle string) string {
	t.Helper()
	calls := strings.Split(strings.TrimRight(f.calls(t, "gocalls"), "\n"), "\n")
	cwds := strings.Split(strings.TrimRight(f.calls(t, "gocwd"), "\n"), "\n")
	for i, c := range calls {
		if strings.Contains(c, needle) && i < len(cwds) {
			return cwds[i]
		}
	}
	return ""
}

// runBatchCheck runs scripts/batch-check.sh with the fakes on PATH and returns
// what it printed and its exit code.
func runBatchCheck(t *testing.T, f *scriptFakes, args ...string) (string, int) {
	t.Helper()
	script := filepath.Join(testutil.ModuleRoot(), "scripts", "batch-check.sh")
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(),
		"PATH="+f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_GIT_DIR="+f.state,
		"FAKE_GO_DIR="+f.state,
	)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("batch-check.sh: %v\n%s", err, out)
		}
		code = exit.ExitCode()
	}
	return string(out), code
}

// TestBatchCheckRunsTheAffectedPackages: the census runs first, then the
// packages ci-affected selects for the batch's range, in a worktree of the
// merged branch rather than the checkout the check was run from.
func TestBatchCheckRunsTheAffectedPackages(t *testing.T) {
	requireTools(t, "bash", "mktemp")

	f := newScriptFakes(t)
	writeFile(t, filepath.Join(f.state, "packages"), "./internal/cli ./scripts\n")
	out, code := runBatchCheck(t, f, "--base", "abc1234")
	if code != 0 {
		t.Fatalf("batch-check.sh exited %d:\n%s", code, out)
	}
	gocalls := f.calls(t, "gocalls")
	for _, want := range []string{
		"test ./internal/cli/ -run Docs -count=1 -timeout 9m",
		"test ./plugin/ -count=1 -timeout 5m",
		"run ./scripts/ci-affected --base abc1234",
		"test -timeout 40m ./internal/cli ./scripts",
	} {
		if !strings.Contains(gocalls, want) {
			t.Errorf("the check did not run %q:\n%s", want, gocalls)
		}
	}
	if !strings.Contains(out, "batch-check: ok") {
		t.Errorf("a passing check does not say so:\n%s", out)
	}
	// The affected tests ran in the worktree the check made, never in the
	// checkout it was run from: the cwd of the `test -timeout 40m` invocation
	// itself -- the selector's own `go run` is also run from the worktree, so
	// only pairing the call with its directory catches a `go test` moved back to
	// the caller's checkout.
	tree := strings.TrimSpace(f.calls(t, "tree"))
	if tree == "" {
		t.Fatal("no worktree was made")
	}
	if cwd := f.cwdFor(t, "test -timeout 40m"); cwd != tree {
		t.Errorf("the affected tests ran in %q, not the worktree %q:\n%s", cwd, tree, f.calls(t, "gocwd"))
	}
}

// TestBatchCheckFailsOnARedPackage: a failing affected package exits non-zero
// and names the test go printed.
func TestBatchCheckFailsOnARedPackage(t *testing.T) {
	requireTools(t, "bash", "mktemp")

	f := newScriptFakes(t)
	writeFile(t, filepath.Join(f.state, "packages"), "./internal/cli\n")
	writeFile(t, filepath.Join(f.state, "test.fail"), "40m\n")
	out, code := runBatchCheck(t, f, "--base", "abc1234")
	if code != 1 {
		t.Fatalf("a red package exited %d, want 1:\n%s", code, out)
	}
	for _, want := range []string{
		"batch-check: FAILED (go test -timeout 40m ./internal/cli)",
		"--- FAIL: TestBatchPackage",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("a red package is not reported with %q:\n%s", want, out)
		}
	}
}

// TestBatchCheckRunsEverythingWhenNothingIsSelected: a selector that names no
// package runs the whole tree, the one direction it may fail in.
func TestBatchCheckRunsEverythingWhenNothingIsSelected(t *testing.T) {
	requireTools(t, "bash", "mktemp")

	f := newScriptFakes(t)
	out, code := runBatchCheck(t, f, "--base", "abc1234")
	if code != 0 {
		t.Fatalf("batch-check.sh exited %d:\n%s", code, out)
	}
	if !strings.Contains(f.calls(t, "gocalls"), "test -timeout 40m ./...") {
		t.Errorf("a selector that named nothing did not run the whole tree:\n%s", f.calls(t, "gocalls"))
	}
}
