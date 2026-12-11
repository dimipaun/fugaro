package scripts_test

// The labelled selection in fugaro.yaml's commands.test (T4): the selector's
// `--tests` line for internal/cli cut into the three invocations' ranges, run in
// a checkout under t.TempDir() with a fake `go`, as verify_scope_test.go does.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const labelsCLI = "./internal/cli"

// TestVerifyLabelsCommandBuckets: the names split over the three cuts, each
// invocation running its own regex, and the update tests as the whole ^TestU.
func TestVerifyLabelsCommandBuckets(t *testing.T) {
	run := verifyLabelsDrive(t, "1", labelsCLI+" -run '^(TestDoctor|TestBudget|TestRun|TestUpdateX)$'")
	if !run.ran("cli-update.xml", "-run ^TestU ", labelsCLI) {
		t.Errorf("calls = %v, want the whole ^TestU invocation", run.calls)
	}
	if !run.ran("cli-rest-a.xml", "-run ^(TestDoctor|TestBudget)$") {
		t.Errorf("calls = %v, want the A-M bucket", run.calls)
	}
	if !run.ran("cli-rest-b.xml", "-run ^(TestRun)$") {
		t.Errorf("calls = %v, want the rest bucket", run.calls)
	}
}

// TestVerifyLabelsCommandEmptyBucket: a bucket with no selected test is not run.
func TestVerifyLabelsCommandEmptyBucket(t *testing.T) {
	run := verifyLabelsDrive(t, "1", labelsCLI+" -run '^(TestDoctor)$'")
	if !run.ran("cli-rest-a.xml", "-run ^(TestDoctor)$") {
		t.Errorf("calls = %v, want the A-M bucket", run.calls)
	}
	if run.ran("cli-rest-b.xml") || run.ran("cli-update.xml") {
		t.Errorf("calls = %v, want the empty buckets left out", run.calls)
	}
}

// TestVerifyLabelsCommandUpdateBucketApart: update tests never ride in a rest
// bucket, and selecting only them runs only the ^TestU invocation.
func TestVerifyLabelsCommandUpdateBucketApart(t *testing.T) {
	run := verifyLabelsDrive(t, "1", labelsCLI+" -run '^(TestUpdateA|TestUpgradeB)$'")
	if !run.ran("cli-update.xml", "-run ^TestU ") {
		t.Errorf("calls = %v, want the ^TestU invocation", run.calls)
	}
	if run.ran("cli-rest-a.xml") || run.ran("cli-rest-b.xml") {
		t.Errorf("calls = %v, want no rest invocation", run.calls)
	}
}

// TestVerifyLabelsCommandOffOrDoubt: without the opt-in, or with a selector
// line that names no -run (the whole package), the three cuts run whole.
func TestVerifyLabelsCommandOffOrDoubt(t *testing.T) {
	for name, c := range map[string]struct{ on, tests string }{
		"off":   {"", labelsCLI + " -run '^(TestDoctor)$'"},
		"whole": {"1", labelsCLI},
		"empty": {"1", ""},
	} {
		run := verifyLabelsDrive(t, c.on, c.tests)
		if !run.ran("cli-update.xml", "-run ^TestU ") || !run.ran("cli-rest-a.xml", "-run ^Test[A-M] ") ||
			!run.ran("cli-rest-b.xml", "-run ^Test[^A-MU] ") {
			t.Errorf("%s: calls = %v, want the three whole cuts", name, run.calls)
		}
	}
}

func verifyLabelsDrive(t *testing.T, on, tests string) verifyRun {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "go.log")
	fake := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"$FAKE_GO_LOG\"\n" +
		"case \"$*\" in\n" +
		"  *--tests*) printf '%s\\n' \"$FAKE_GO_TESTS\" ;;\n" +
		"  'run ./scripts/ci-affected'*) printf '%s\\n' \"$FAKE_GO_SELECTION\" ;;\n" +
		"esac\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fake), 0o755); err != nil {
		t.Fatalf("write the fake go: %v", err)
	}
	root, base := scopeRepo(t, nil)
	cmd := exec.Command("sh", "-c", verifyCommand(t))
	cmd.Dir = root
	cmd.Env = append(scopeFreeEnv(), "FUGARO_VERIFY_BASE="+base, "FUGARO_VERIFY_SCOPE=since",
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"FAKE_GO_LOG="+log, "FAKE_GO_SELECTION="+labelsCLI, "FAKE_GO_TESTS="+tests,
		"FUGARO_VERIFY_LABELS="+on)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the configured command exited %v:\n%s", err, out)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("read the fake go's log: %v", err)
	}
	var run verifyRun
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			run.calls = append(run.calls, line)
		}
	}
	return run
}
