package e2e

// I2 (docs/test-level-selection/implementation-plan.md): the labelled
// selection joined end to end. A fixture checkout opts one package in; the real
// selector (internal/testlabels) answers for a real git diff, and its line is
// handed to this repository's own commands.test, run with a fake `go` that only
// records the invocations. The tree's own labels must also pass T1's check.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/ciselect"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testlabels"
)

const labelsFixtureMap = `{"version":1,"packages":["internal/cli"],"labels":{
"doctor":["internal/cli/doctor*.go"],"budget":["internal/cli/budget*.go"]}}`

func labelsTestFile(label, fn string) string {
	return "package cli\n\n" + testlabels.Directive + " " + label + "\n\nimport \"testing\"\n\nfunc " + fn + "(t *testing.T) {}\n"
}

func TestLabelledSelectionEndToEnd(t *testing.T) {
	data, err := os.ReadFile("../../fugaro.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, problems := config.Parse(data)
	if len(problems) > 0 {
		t.Fatalf("fugaro.yaml does not parse: %v", problems)
	}
	block := cfg.Workflows["go"].Commands.Test
	if strings.TrimSpace(block) == "" {
		t.Fatal("the `go` workflow configures no commands.test")
	}

	root := t.TempDir()
	git := func(args ...string) string {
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
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "test")
	write("go.mod", "module example\n")
	write("internal/verify/gotestjunit/main.go", "package main\n\nfunc main() {}\n")
	write("docs/test-labels/map.json", labelsFixtureMap)
	write("internal/cli/doctor.go", "package cli\n")
	write("internal/cli/unmapped.go", "package cli\n")
	write("internal/cli/doctor_test.go", labelsTestFile("doctor", "TestDoctorA"))
	write("internal/cli/doctor_update_test.go", labelsTestFile("doctor", "TestUpdateX"))
	write("internal/cli/core_test.go", labelsTestFile("core", "TestCoreA"))
	write("internal/cli/budget_test.go", labelsTestFile("budget", "TestBudgetA"))
	git("add", "-A")
	git("commit", "-qm", "base")
	base := git("rev-parse", "HEAD")

	// drive changes one file, asks the real selector, and runs the block on it.
	drive := func(changed string) (line string, calls []string) {
		t.Helper()
		write(changed, "package cli\n\n// changed\n")
		defer git("checkout", "-q", "--", ".")
		sels := testlabels.Select(context.Background(), testlabels.Input{
			Root: root, Base: base, Packages: []string{"./internal/cli"}, Command: ciselect.ExecCommand{}})
		line = strings.Join(testlabels.Lines(sels), "\n")

		bin := t.TempDir()
		log := filepath.Join(t.TempDir(), "go.log")
		fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$FAKE_GO_LOG\"\n" +
			"case \"$*\" in\n  *--tests*) printf '%s\\n' \"$FAKE_GO_TESTS\" ;;\n  'run ./scripts/ci-affected'*) echo ./internal/cli ;;\nesac\nexit 0\n"
		if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", block)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "FUGARO_VERIFY_BASE="+base, "FUGARO_VERIFY_SCOPE=since",
			"FUGARO_VERIFY_RUN=", "FUGARO_VERIFY_PACKAGES=", "FUGARO_VERIFY_LABELS=1", "FUGARO_TEST_SELECTION=",
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"FAKE_GO_LOG="+log, "FAKE_GO_TESTS="+line)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("commands.test exited %v:\n%s", err, out)
		}
		logged, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return line, strings.Split(strings.TrimSpace(string(logged)), "\n")
	}
	ran := func(calls []string, parts ...string) bool {
		for _, c := range calls {
			ok := true
			for _, p := range parts {
				ok = ok && strings.Contains(c, p)
			}
			if ok {
				return true
			}
		}
		return false
	}

	line, calls := drive("internal/cli/doctor.go")
	if want := "./internal/cli -run '^(TestCoreA|TestDoctorA|TestUpdateX)$'"; line != want {
		t.Fatalf("doctor diff selected %q, want %q", line, want)
	}
	if !ran(calls, "cli-update.xml", "-run ^TestU ") ||
		!ran(calls, "cli-rest-a.xml", "-run ^(TestCoreA|TestDoctorA)$") ||
		ran(calls, "cli-rest-b.xml") || ran(calls, "TestBudgetA") {
		t.Errorf("doctor diff calls = %v, want ^TestU on its own and the doctor and core tests in the A-M half", calls)
	}

	line, calls = drive("internal/cli/unmapped.go")
	if line != "./internal/cli" {
		t.Fatalf("unmapped diff selected %q, want the whole package", line)
	}
	if !ran(calls, "cli-update.xml", "-run ^TestU ") || !ran(calls, "cli-rest-a.xml", "-run ^Test[A-M] ") ||
		!ran(calls, "cli-rest-b.xml", "-run ^Test[^A-MU] ") {
		t.Errorf("unmapped diff calls = %v, want the three whole cuts", calls)
	}

	m, err := testlabels.LoadMap("../../" + testlabels.MapPath)
	if err != nil {
		t.Fatal(err)
	}
	findings, err := testlabels.Check("../..", m)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Errorf("the tree's labels fail the check:\n\t%s", strings.Join(findings, "\n\t"))
	}
}
