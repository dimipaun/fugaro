package e2e

// I1 (docs/test-level-selection/implementation-plan.md): a scoped launch's
// verify, end to end. The run is launched with --verify-run and
// --verify-packages, so its task carries verify_run/verify_packages and every
// test verify of the run hands them to the repository's own commands.test as
// FUGARO_VERIFY_RUN and FUGARO_VERIFY_PACKAGES. The fixture's commands.test is
// this repository's own test block (read out of fugaro.yaml), so what runs here
// is the block S2 wrote; a fake `go` stands for scripts/ci-affected, for
// `go test -list` and for the gotestjunit wrapper, and records what it was
// asked to run.
//
// Two launches: one whose change the selector places inside the named packages,
// where the scoped -run invocation is what runs, and one whose change reaches a
// package outside them, where the block falls back to the full selection. Both
// carry the launch's scope on the record -- S3 records the claim the launch
// made, not the selection the block chose -- and `fugaro runs show` prints it.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// scopeFilterWant is the scope the two launches name, and so the line S3 puts
// on the record and `runs show` prints.
const scopeFilterWant = "-run ^TestDoctor on ./internal/cli"

func TestVerifyScopeEndToEnd(t *testing.T) {
	// Two launches, one fake claude: the script carries both runs' calls.
	rig := newCloudRig(t, `{"calls":[`+implementOK+`,`+reviewShip+`,`+implementOK+`,`+reviewShip+`]}`, 100*time.Millisecond, scopeFixture)
	dir := t.TempDir()
	sel := filepath.Join(dir, "selection")
	pkgs := filepath.Join(dir, "packages")
	list := filepath.Join(dir, "list")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(pkgs, "github.com/dimipaun/fugaro/internal/cli\n")
	write(list, "TestDoctor\n")
	calls := testutil.FakeCommand(t, "go", scopeFakeGo(sel, pkgs, list))

	launch := func(selection string) (id, show string, ran []string) {
		t.Helper()
		write(sel, selection+"\n")
		// Each launch's calls are its own: the fake appends to one file, and
		// the previous launch has finished (waitStatus below) before the next
		// writes it.
		if err := os.Remove(calls); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		id = newRunID(t)
		if _, err := rig.cli("run", "--repo", "acme/app", "--run-id", id,
			"--verify-run", "^TestDoctor", "--verify-packages", "./internal/cli",
			"Add a feature"); err != nil {
			t.Fatalf("launch: %v", err)
		}
		row := rig.waitStatus(id, "succeeded", "failed", "infra_error", "cancelled")
		if row["status"] != "succeeded" {
			t.Fatalf("run %s ended %v", id, row)
		}
		// The execution's goroutine has drained, so nothing will append to the
		// call log after this read.
		rig.wait()
		if show, err := rig.cli("runs", "show", "--repo", "acme/app", id); err == nil {
			return id, show, readCallLines(t, calls)
		} else {
			t.Fatalf("runs show: %v", err)
		}
		return "", "", nil
	}

	// (a) the change is inside the named packages: the scoped -run invocation
	// is what runs, on the named package alone, and no full-selection
	// invocation is made.
	id, show, ran := launch("./internal/cli")
	if !callRan(ran, "--junitfile reports/scope.xml", "-run ^TestDoctor", "./internal/cli") {
		t.Errorf("calls = %v, want the scoped run on ./internal/cli", ran)
	}
	if callRan(ran, "reports/tree.xml") || callRan(ran, "reports/cli-update.xml") {
		t.Errorf("calls = %v, want no full selection beside the scoped run", ran)
	}
	wantScopeRecord(t, rig, id)
	if !strings.Contains(show, "scoped: "+scopeFilterWant) {
		t.Errorf("runs show = %q, want the scope line %q", show, "scoped: "+scopeFilterWant)
	}

	// (b) the change reaches a package the launch did not name: the block
	// notices and runs the full selection instead, and the record still names
	// the scope the launch asked for.
	id, show, ran = launch("./internal/cli ./internal/policy")
	if callRan(ran, "reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run where the change reaches ./internal/policy", ran)
	}
	if !callRan(ran, "reports/tree.xml", "./internal/policy") || !callRan(ran, "reports/cli-update.xml") {
		t.Errorf("calls = %v, want the full selection", ran)
	}
	wantScopeRecord(t, rig, id)
	if !strings.Contains(show, "scoped: "+scopeFilterWant) {
		t.Errorf("runs show = %q, want the scope line %q", show, "scoped: "+scopeFilterWant)
	}
}

// wantScopeRecord fails unless the run's record carries the launch's scope on
// its test verify.
func wantScopeRecord(t *testing.T, rig *cloudRig, id string) {
	t.Helper()
	_, rec := rig.launched(id)
	for i := range rec.Verify {
		if rec.Verify[i].ScopeFilter == scopeFilterWant {
			return
		}
	}
	t.Errorf("record's verify entries = %+v, want scope_filter %q", rec.Verify, scopeFilterWant)
}

// callRan reports whether one call line contains every substring in subs.
func callRan(calls []string, subs ...string) bool {
	for _, c := range calls {
		all := true
		for _, s := range subs {
			if !strings.Contains(c, s) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// readCallLines is the fake go's log as lines, empty when it was never called.
func readCallLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// scopeFakeGo is the fake `go` the fixture's commands.test runs: it answers the
// selector and `go test -list` from files the test writes, and writes a fresh
// JUnit report wherever the gotestjunit wrapper was asked to put one, so the
// verify's report scan finds a passing run. The selector's answer is read per
// invocation, so one fake serves both launches.
func scopeFakeGo(sel, pkgs, list string) string {
	return "sel=$(cat '" + sel + "')\n" +
		"pkgs=$(cat '" + pkgs + "')\n" +
		"list=$(cat '" + list + "')\n" +
		"case \"$1 $2\" in\n" +
		"  'run ./scripts/ci-affected') printf '%s\\n' $sel ;;\n" +
		"  'list ./...') printf '%s\\n' $pkgs ;;\n" +
		"  'test -list') printf '%s\\n' $list | grep -E -e \"$3\" || true ;;\n" +
		"  'run ./internal/verify/gotestjunit')\n" +
		"    jf=; prev=\n" +
		"    for a in \"$@\"; do if [ \"$prev\" = --junitfile ]; then jf=$a; fi; prev=$a; done\n" +
		"    if [ -n \"$jf\" ]; then\n" +
		"      mkdir -p \"$(dirname \"$jf\")\" 2>/dev/null\n" +
		"      printf '<testsuite name=\"scope\">\\n<testcase classname=\"fixture.Scope\" name=\"ran\"/>\\n</testsuite>\\n' > \"$jf\"\n" +
		"    fi ;;\n" +
		"esac\n" +
		"exit 0\n"
}

// scopeFixture seeds the rig's remote with the fixture whose commands.test is
// this repository's own test block, so the run's verify exercises S2 rather
// than the fixture's `sh test.sh`.
func scopeFixture(rig *cloudRig) { rig.seedRemote(scopeFixtureFiles(rig.t)) }

// scopeFixtureFiles is the fixture tree: the ordinary fixture plus the files the
// real test block needs -- the gotestjunit wrapper whose presence selects it,
// the go.mod it builds in, the package the change lands in, the one outside the
// scope, and a .gitignore that keeps reports/ out of the tree, so the verify's
// clean-tree check still passes once a report is written.
func scopeFixtureFiles(t *testing.T) map[string]string {
	t.Helper()
	files := testutil.FixtureFiles(t)
	files["fugaro.yaml"] = scopeFugaroYAML(t)
	files[".gitignore"] = "build/\nreports/\n"
	files["internal/verify/gotestjunit/main.go"] = "package main\n\nfunc main() {}\n"
	files["internal/cli/doctor.go"] = "package cli\n\n// Doctor is where the scoped launch's change lands.\nfunc Doctor() string { return \"ok\" }\n"
	files["internal/policy/policy.go"] = "package policy\n\n// Policy is the package outside the launch's scope.\nfunc Policy() string { return \"policy\" }\n"
	return files
}

// scopeFugaroYAML is the fixture's fugaro.yaml with this repository's own
// commands.test block, read out of this checkout's fugaro.yaml so the test
// cannot drift from what S2 shipped.
func scopeFugaroYAML(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(testutil.ModuleRoot(), "fugaro.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, problems := config.Parse(raw)
	if len(problems) > 0 {
		t.Fatalf("fugaro.yaml: %v", problems)
	}
	block := cfg.Workflows["go"].Commands.Test
	if block == "" {
		t.Fatal("this checkout's fugaro.yaml carries no workflows.go.commands.test to run")
	}
	var b strings.Builder
	b.WriteString("version: 1\nproject: aurora\ngit:\n  provider: github\n  base_branch: main\n" +
		"agent:\n  auth: api-key\n  triage: false\n  review_rounds: 2\n" +
		"workflows:\n  app:\n    commands:\n      build: sh build.sh\n      test: |\n")
	for _, line := range strings.Split(strings.TrimRight(block, "\n"), "\n") {
		b.WriteString("        " + line + "\n")
	}
	b.WriteString("      rerun_failed:\n        command: sh test.sh\n        each: \"{id}\"\n" +
		"      reports: [\"reports/**/*.xml\"]\n" +
		"    secrets:\n      - { name: fixture-fails, env: FIXTURE_FAILS_FILE }\n" +
		"    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }\n")
	return b.String()
}
