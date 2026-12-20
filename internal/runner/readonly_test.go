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

// A read-only path the base branch changed, merged in by the agent, is the
// base's change and is pushed as merged, not reverted to the start.
func TestReadonlyMergedBaseChangeKept(t *testing.T) {
	h := readonlyHarness(t, nil)
	merge := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		advanceMain(t, h, func(dir string) { testutil.WriteFiles(t, dir, map[string]string{"graph/a.json": "refreshed\n"}) })
		shell(t, req, "git fetch -q origin main && git merge -q --no-edit origin/main")
		return implement("feature")(t, ctx, req)
	}
	if _, err := h.run(t, merge, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got, _ := remoteFile(t, h, "graph/a.json"); got != "refreshed" {
		t.Fatalf("pushed graph/a.json = %q, want the base's refresh kept", got)
	}
}

// No push before finalize carries a read-only change: the checkpoint that
// would open the early draft skips, and the pull request opens at finalize
// with the path restored.
func TestReadonlyNothingPushedMidRun(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, "")+"readonly_paths:\n  - graph/**\n")
	mid := probe(func(t *testing.T) {
		if _, ok := remoteFile(t, h, "graph/new.json"); ok {
			t.Error("a mid-run push carried a read-only path")
		}
	}, review("ship", 0))
	if _, err := h.run(t, implementTouching("mkdir -p graph && echo new > graph/new.json"), mid); err != nil {
		t.Fatal(err)
	}
	if _, ok := remoteFile(t, h, "graph/new.json"); ok {
		t.Fatal("finalize pushed a read-only path")
	}
	if _, ok := remoteFile(t, h, "feature.txt"); !ok {
		t.Fatal("the run's own work was not pushed")
	}
}

// A checkpoint never pushes a read-only change, and skips rather than
// restoring, so the agent's working tree is left as it is mid-stage.
func TestReadonlyCheckpointSkipped(t *testing.T) {
	g := newCkptRig(t, prCfg(t, 2, ", early_draft: false")+"readonly_paths:\n  - graph/**\n")
	long := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "mkdir -p graph && echo new > graph/new.json && git add -A && git commit -qm graph")
		g.settle()
		if remoteTip(t, g.harness) != "" {
			t.Error("a checkpoint pushed a read-only change")
		}
		return implement("feature")(t, ctx, req)
	}
	if _, err := g.run(t, long, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.logs.String(), "checkpoint skipped") {
		t.Fatalf("no skip logged:\n%s", g.logs)
	}
}
