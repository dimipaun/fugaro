package runner_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// readonlyHarness is a repository whose fugaro.yaml names graph/** read-only
// and whose base holds graph/a.json.
func readonlyHarness(t *testing.T, spec *task.Spec) *harness {
	t.Helper()
	cfg := testutil.FixtureFiles(t)["fugaro.yaml"] + "readonly_paths:\n  - graph/**\n"
	return newHarnessFiles(t, cfg, spec, map[string]string{"graph/a.json": "base\n"})
}

// implementTouching commits a feature plus the shell command's changes.
func implementTouching(cmd string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, cmd+" && git add -A && git commit -qm 'Touch graph'")
		return implement("feature")(t, ctx, req)
	}
}

func remoteFile(t *testing.T, h *harness, path string) (string, bool) {
	t.Helper()
	out, err := exec.Command("git", "-C", h.remote, "show", "refs/heads/fugaro/"+runID+":"+path).Output()
	return strings.TrimSpace(string(out)), err == nil
}

func TestReadonlyAgentCommitRestored(t *testing.T) {
	h := readonlyHarness(t, nil)
	if _, err := h.run(t, implementTouching("echo agent > graph/a.json"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got, _ := remoteFile(t, h, "graph/a.json"); got != "base" {
		t.Fatalf("pushed graph/a.json = %q, want the start content", got)
	}
	if _, ok := remoteFile(t, h, "feature.txt"); !ok {
		t.Fatal("the run's own work was not pushed")
	}
	if pr := onlyPR(t, h.provider); !strings.Contains(pr.Body, "graph/a.json") || !strings.Contains(pr.Body, "--write-readonly") {
		t.Errorf("the pull request does not name the restored path:\n%s", pr.Body)
	}
}

func TestReadonlyNewFileRemoved(t *testing.T) {
	h := readonlyHarness(t, nil)
	if _, err := h.run(t, implementTouching("echo new > graph/new.json"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if _, ok := remoteFile(t, h, "graph/new.json"); ok {
		t.Fatal("a new read-only file was pushed")
	}
}

// The guard reads readonly_paths from the start commit: the agent dropping
// the key from fugaro.yaml does not switch it off.
func TestReadonlyConfigFromStartCommit(t *testing.T) {
	h := readonlyHarness(t, nil)
	cmd := "echo agent > graph/a.json && perl -0pi -e 's/readonly_paths:\\n  - graph\\/\\*\\*\\n//' fugaro.yaml"
	if _, err := h.run(t, implementTouching(cmd), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got, _ := remoteFile(t, h, "graph/a.json"); got != "base" {
		t.Fatalf("pushed graph/a.json = %q after the agent edited fugaro.yaml", got)
	}
}

func TestWriteReadonlyKeepsChanges(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Refresh the graph", WriteReadonly: true}
	h := readonlyHarness(t, spec)
	if _, err := h.run(t, implementTouching("echo agent > graph/a.json"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got, _ := remoteFile(t, h, "graph/a.json"); got != "agent" {
		t.Fatalf("pushed graph/a.json = %q, want the run's change kept", got)
	}
}
