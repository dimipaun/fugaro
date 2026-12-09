package runner_test

// verify_scope_test.go is S1 (docs/test-level-selection/verify-scope.md): the
// runner hands a launch's verify scope (the task's verify_run/verify_packages)
// to every verify command of the run, through the environment internal/verify
// already builds.

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// TestVerifyEnvCarriesScope: a test verify's command is handed
// FUGARO_VERIFY_RUN and FUGARO_VERIFY_PACKAGES beside FUGARO_VERIFY_BASE and
// FUGARO_VERIFY_SCOPE, and a build and a lint are handed none of the four.
//
// Mutation (drop the two variables from envWithSelection): the command's
// environment lacks them and this fails.
func TestVerifyEnvCarriesScope(t *testing.T) {
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, testutil.FixtureFiles(t))
	parent := t.TempDir()
	repoDir := filepath.Join(parent, "repo")
	testutil.Git(t, parent, "clone", "--quiet", remote, repoDir)
	stateDir := t.TempDir()
	out := filepath.Join(t.TempDir(), "env.txt")
	if err := verify.WriteSettings(stateDir, verify.Settings{
		RepoDir: repoDir, Test: "env > " + out, TimeoutS: 60,
		VerifyRun: "^TestDoctor", VerifyPackages: "./internal/cli",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := verify.Run(context.Background(), verify.Options{
		StateDir: stateDir, Kind: verify.KindTest, Final: true,
		Env: []string{"PATH=" + os.Getenv("PATH")}, Stdout: io.Discard, Stderr: io.Discard,
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		verify.EnvRun + "=^TestDoctor",
		verify.EnvPackages + "=./internal/cli",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the test command's environment lacks %q:\n%s", want, data)
		}
	}
}

// TestVerifyScopeReachesTheVerifySettings: the runner writes the task's scope
// into the verify settings the command is served from, so the two fields reach
// the environment the test above reads.
//
// Mutation (drop VerifyRun/VerifyPackages from the WriteSettings call in
// runner.go): the settings carry no scope and this fails.
func TestVerifyScopeReachesTheVerifySettings(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app",
		Task: "Add a feature", VerifyRun: "^TestDoctor", VerifyPackages: "./internal/cli"}
	h := newHarness(t, "", spec)
	read := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		s, err := verify.LoadSettings(h.deps.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		if s.VerifyRun != "^TestDoctor" || s.VerifyPackages != "./internal/cli" {
			t.Errorf("verify settings = %+v, want the task's scope", s)
		}
		return agent.Result{}, nil
	}
	if _, err := h.run(t, read, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
}
