package scripts_test

// The launch's verify scope, driven hermetically: fugaro.yaml's commands.test
// is read out of this repository's configuration and run in a checkout under
// t.TempDir(), with a fake `go` on PATH standing for the selector
// (scripts/ci-affected) and for `go test` itself. A case says what one scoped
// launch runs, and what it runs instead -- the full selection, with one line
// saying why -- where the change is not confined to the names it was given
// (docs/test-level-selection/verify-scope.md, D3830).
//
// The shared-file half reads a real `git diff` in the checkout, the way the
// command does; the checkout is a repository of its own, so no case touches
// this repository's diff.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestVerifyScopeCommandScoped: both variables set, the change confined to the
// named packages and no shared file, and the named packages' tests run by the
// launch's -run expression alone -- through the wrapper and its report, with
// the skip the full selection carries, and nothing else.
func TestVerifyScopeCommandScoped(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestDoctor", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"./internal/cli", "TestDoctor\nTestDoctorHelper\n", nil)
	if !run.ran("--junitfile reports/scope.xml", "go test", "-run ^TestDoctor", "./internal/cli") {
		t.Errorf("calls = %v, want the scoped run", run.calls)
	}
	if !run.ran("reports/scope.xml", "-skip ^TestLiveCheckScripts$") {
		t.Errorf("calls = %v, want the scoped run to keep the skip", run.calls)
	}
	if run.ran("reports/tree.xml") || run.ran("reports/cli-update.xml") {
		t.Errorf("calls = %v, want no full-selection invocation beside the scoped one", run.calls)
	}
	if strings.Contains(out, "verify scope not used") {
		t.Errorf("output = %q, want no fallback notice", out)
	}
}

// TestVerifyScopeCommandOutOfScope: the change reaches a package the launch did
// not name, so the whole selection runs as it always has and one line says why.
func TestVerifyScopeCommandOutOfScope(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestDoctor", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"./internal/cli ./internal/policy", "TestDoctor\n", nil)
	if run.ran("reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run where the change reaches ./internal/policy", run.calls)
	}
	if !run.ran("reports/tree.xml", "./internal/policy") {
		t.Errorf("calls = %v, want the full selection", run.calls)
	}
	wantScopeNotice(t, out)
}

// TestVerifyScopeCommandNoSelection: the selector's empty answer is its doubt
// (R8) -- nothing was placed, not nothing reached -- so the whole selection
// runs. Without that guard an empty answer is inside every scope: the package
// loop has no package to reject and the shared-file and -list checks all pass,
// and the scope runs with the doubt unanswered.
func TestVerifyScopeCommandNoSelection(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestDoctor", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"", "TestDoctor\n", nil)
	if run.ran("reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run where the selector placed no package", run.calls)
	}
	if !run.ran("reports/tree.xml") {
		t.Errorf("calls = %v, want the full selection", run.calls)
	}
	if !strings.Contains(out, "the change reaches no package") {
		t.Errorf("output = %q, want the notice to name the doubt", out)
	}
	wantScopeNotice(t, out)
}

// TestVerifyScopeCommandSharedFile: the change is inside the named package but
// touches a shared file, which the scope never stands for.
func TestVerifyScopeCommandSharedFile(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestDoctor", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"./internal/cli", "TestDoctor\n", map[string]string{"go.mod": "module example\n\nrequire x v1\n"})
	if run.ran("reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run over a changed shared file", run.calls)
	}
	if !run.ran("reports/cli-update.xml") {
		t.Errorf("calls = %v, want the full selection", run.calls)
	}
	wantScopeNotice(t, out)
}

// TestVerifyScopeCommandNoTestMatches: a -run expression that matches no test
// runs nothing, and a green run of nothing is worse than a wide one: the full
// selection runs instead.
func TestVerifyScopeCommandNoTestMatches(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestNoSuchName", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"./internal/cli", "", nil)
	if run.ran("reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run for a filter matching no test", run.calls)
	}
	if !run.ran("reports/cli-update.xml") {
		t.Errorf("calls = %v, want the full selection", run.calls)
	}
	wantScopeNotice(t, out)
}

// TestVerifyScopeCommandUpdateRegex: a filter that would run any of
// internal/cli's ^TestU tests is not narrowed by name before Check 1023 (D3833),
// so the full selection runs.
func TestVerifyScopeCommandUpdateRegex(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestUpdate", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"./internal/cli", "TestUpdateInstall\n", nil)
	if run.ran("reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run whose filter matches a ^TestU test", run.calls)
	}
	if !run.ran("reports/cli-update.xml") {
		t.Errorf("calls = %v, want the full selection", run.calls)
	}
	wantScopeNotice(t, out)
}

// TestVerifyScopeCommandSubtestSeparator: `go test` splits a -run expression at
// unescaped '/', so its first element is what runs internal/cli's top-level
// tests, while `go test -list` answers for the top-level name alone: the
// expression below lists TestDoctor and runs every TestUpdate* test. A check
// asking -list with the whole expression would clear it (D3833).
func TestVerifyScopeCommandSubtestSeparator(t *testing.T) {
	run, out := verifyScopeDrive(t,
		[]string{"FUGARO_VERIFY_RUN=^TestDoctor|^TestUpdate/x", "FUGARO_VERIFY_PACKAGES=./internal/cli"},
		"./internal/cli", "TestDoctor\nTestUpdateInstall\n", nil)
	if run.ran("reports/scope.xml") {
		t.Errorf("calls = %v, want no scoped run whose filter reaches a ^TestU test", run.calls)
	}
	if !run.ran("reports/cli-update.xml") {
		t.Errorf("calls = %v, want the full selection", run.calls)
	}
	wantScopeNotice(t, out)
}

// TestVerifyScopeCommandUnset: with neither variable the command makes its
// selection exactly as it did before they existed -- no scoped invocation, no
// notice, and no `go test -list` to ask about the filter.
func TestVerifyScopeCommandUnset(t *testing.T) {
	run, out := verifyScopeDrive(t, nil, "./internal/config", "TestConfig\n", nil)
	if run.ran("reports/scope.xml") || run.ran("test -list") {
		t.Errorf("calls = %v, want the command untouched by an absent scope", run.calls)
	}
	if !run.ran("reports/tree.xml", "./internal/config") {
		t.Errorf("calls = %v, want the tree selection as before", run.calls)
	}
	if strings.Contains(out, "verify scope not used") {
		t.Errorf("output = %q, want no notice where the launch named no scope", out)
	}
}

// wantScopeNotice: the fallback prints one line saying why the scope was not
// used, and it is under 120 characters.
func wantScopeNotice(t *testing.T, out string) {
	t.Helper()
	line := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "verify scope not used") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("output = %q, want one line saying the scope was not used", out)
	}
	if len(line) >= 120 {
		t.Errorf("notice = %q (%d chars), want under 120", line, len(line))
	}
}

// verifyScopeDrive runs the configured test command once in a checkout under
// t.TempDir() whose working tree differs from its base commit in changed, with
// a fake `go` on PATH answering the selector and `go test -list`. scopeEnv is
// the launch's variables, in the NAME=value shape a case wants them in (none is
// no scope), appended to the engine's FUGARO_VERIFY_BASE and FUGARO_VERIFY_SCOPE
// so the command measures the checkout's base commit. It returns what the fake
// `go` was asked to run and the command's own output.
//
// The fake's `-list` answers like the real one, by matching the pattern it was
// given against the names: a case says what a filter reaches, and a filter that
// reaches a ^TestU test only through a subtest element is a case (D3833).
func verifyScopeDrive(t *testing.T, scopeEnv []string, selection, list string, changed map[string]string) (verifyRun, string) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "go.log")
	fake := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> \"$FAKE_GO_LOG\"\n" +
		"case \"$1 $2\" in\n" +
		"  'run ./scripts/ci-affected') printf '%s\\n' \"$FAKE_GO_SELECTION\" ;;\n" +
		"  'list ./...') printf '%s\\n' \"$FAKE_GO_PACKAGES\" ;;\n" +
		"  'test -list') printf '%s\\n' \"$FAKE_GO_LIST\" | grep -E -e \"$3\" || true ;;\n" +
		"esac\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fake), 0o755); err != nil {
		t.Fatalf("write the fake go: %v", err)
	}
	root, base := scopeRepo(t, changed)
	cmd := exec.Command("sh", "-c", verifyCommand(t))
	cmd.Dir = root
	cmd.Env = append(scopeFreeEnv(),
		"FUGARO_VERIFY_BASE="+base, "FUGARO_VERIFY_SCOPE=since")
	cmd.Env = append(cmd.Env, scopeEnv...)
	cmd.Env = append(cmd.Env,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"FAKE_GO_LOG="+log,
		"FAKE_GO_SELECTION="+selection,
		"FAKE_GO_LIST="+list,
		// What the whole tree `go list ./...` answers, where a case falls back.
		"FAKE_GO_PACKAGES=github.com/dimipaun/fugaro/internal/config\n"+
			"github.com/dimipaun/fugaro/internal/cli")
	out, err := cmd.CombinedOutput()
	if err != nil {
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
	if len(run.calls) == 0 {
		t.Fatalf("the command ran nothing:\n%s", out)
	}
	return run, string(out)
}

// scopeRepo is a checkout with one commit, the tree's wrapper in it, and its
// working tree changed in changed -- empty means the tree is clean, so the
// command's `git diff` names no shared file.
func scopeRepo(t *testing.T, changed map[string]string) (root, base string) {
	t.Helper()
	root = t.TempDir()
	scopeGit(t, root, "init", "-q", "-b", "main")
	scopeGit(t, root, "config", "user.email", "test@example.com")
	scopeGit(t, root, "config", "user.name", "test")
	wrapper := filepath.Join(root, "internal", "verify", "gotestjunit", "main.go")
	if err := os.MkdirAll(filepath.Dir(wrapper), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(wrapper, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatalf("write the wrapper: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	scopeGit(t, root, "add", "-A")
	scopeGit(t, root, "commit", "-qm", "base")
	for rel, body := range changed {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root, scopeGit(t, root, "rev-parse", "HEAD")
}

// scopeGit runs one git command in the checkout, with no user configuration
// read, and returns its trimmed standard output.
func scopeGit(t *testing.T, root string, args ...string) string {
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

// scopeFreeEnv is the process environment without the four variables the engine
// hands the command: this test itself runs under `fugaro verify test`, which may
// set them (internal/verify's Run), and a case that names its own must not read
// the run's.
func scopeFreeEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if name == "FUGARO_VERIFY_BASE" || name == "FUGARO_VERIFY_SCOPE" ||
			name == "FUGARO_VERIFY_RUN" || name == "FUGARO_VERIFY_PACKAGES" || name == "FUGARO_TEST_SELECTION" {
			continue
		}
		out = append(out, e)
	}
	return out
}
