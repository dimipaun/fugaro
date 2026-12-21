package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// roRebaseHarness is a follow-up harness whose base holds graph/a.json and
// graph/b.json, both read-only. first is the pull request's own commit, and
// pr says the first run may change read-only paths (it stands for a person's
// edit, which the guard does not judge).
func roRebaseHarness(t *testing.T, pr bool, first step) *fuHarness {
	t.Helper()
	cfg := followUpYAML(t, "readonly_paths:\n  - graph/**\n")
	h := followUpHarness(t, cfg, func(h *harness) {
		commitToRemote(t, h, func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"graph/a.json": "base\n", "graph/b.json": "b\n"})
		})
		spec, err := h.store.ReadTask(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		spec.WriteReadonly = pr
		if err := h.store.WriteTask(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}, first, review("ship", 0))
	return h
}

func runRebase(t *testing.T, h *fuHarness, resolve step, edit ...func(*task.Spec)) *runstore.Record {
	t.Helper()
	h.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t), edit...)
	rec, _ := h.run(t, resolve)
	return rec
}

// conflictOnFeature makes the base and the pull request disagree on
// feature.txt, so the rebase stops and the agent gets a stage.
func conflictOnFeature(t *testing.T, h *fuHarness, more map[string]string) {
	t.Helper()
	commitToRemote(t, h.harness, func(dir string) {
		files := map[string]string{"feature.txt": "the base's side\n"}
		for k, v := range more {
			files[k] = v
		}
		testutil.WriteFiles(t, dir, files)
	})
}

// resolveAnd resolves feature.txt and runs cmd in the same stage; cmd stages
// what it changes, which the replayed commit then carries.
func resolveAnd(cmd string) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		t.Helper()
		shell(t, req, cmd)
		return resolveTheConflict(t, ctx, req)
	}
}

func pushedFile(t *testing.T, h *fuHarness, path string) string {
	t.Helper()
	return testutil.Git(t, h.remote, "show", "refs/heads/fugaro/"+runID+":"+path)
}

func TestRebasePushRefusesAHeadMovedDuringTheTests(t *testing.T) {
	h := roRebaseHarness(t, false, commitOnly("feature"))
	before := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID)
	conflictOnFeature(t, h, nil)
	rec := runRebase(t, h, resolveAnd("{ echo 'echo agent > graph/b.json; git add graph/b.json; git commit -qm sneak'; cat test.sh; } > t.tmp && mv t.tmp test.sh && git add test.sh"))
	if rec.Status != runstore.StatusFailed || !strings.Contains(rec.Reason, "moved during the tests") {
		t.Fatalf("rec = %+v, want a refusal", rec)
	}
	if got := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID); got != before {
		t.Fatal("the branch was pushed")
	}
}

func TestRebasePushRestoresAReadonlyPathThePRNeverChanged(t *testing.T) {
	h := roRebaseHarness(t, false, commitOnly("feature"))
	conflictOnFeature(t, h, nil)
	rec := runRebase(t, h, resolveAnd("echo agent > graph/b.json && git add graph/b.json"))
	if rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v", rec)
	}
	if tip := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID); rec.PushedHead != tip {
		t.Fatalf("pushed head = %s, want origin's tip %s", rec.PushedHead, tip)
	}
	if got := pushedFile(t, h, "graph/b.json"); got != "b" {
		t.Fatalf("pushed graph/b.json = %q, want the base's content", got)
	}
}

func TestRebasePushRestoresAnAgentEditToAPROnlyPath(t *testing.T) {
	h := roRebaseHarness(t, true, implementTouching("echo pr > graph/a.json"))
	conflictOnFeature(t, h, nil)
	rec := runRebase(t, h, resolveAnd("echo agent > graph/a.json && git add graph/a.json"))
	if rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v", rec)
	}
	if got := pushedFile(t, h, "graph/a.json"); got != "pr" {
		t.Fatalf("pushed graph/a.json = %q, want the pull request's content", got)
	}
}

// The agent sets a path only the pull request changed back to the base's
// content: the pull request's content is what the guard restores.
func TestRebasePushRestoresAPROnlyPathTheAgentRevertedToTheBase(t *testing.T) {
	h := roRebaseHarness(t, true, implementTouching("echo pr > graph/a.json"))
	conflictOnFeature(t, h, nil)
	rec := runRebase(t, h, resolveAnd("printf 'base\\n' > graph/a.json && git add graph/a.json"))
	if rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v", rec)
	}
	if got := pushedFile(t, h, "graph/a.json"); got != "pr" {
		t.Fatalf("pushed graph/a.json = %q, want the pull request's content", got)
	}
}

func TestRebasePushReadsTheBasesNewReadonlyPaths(t *testing.T) {
	h := roRebaseHarness(t, false, commitOnly("feature"))
	commitToRemote(t, h.harness, func(dir string) {
		yaml, err := os.ReadFile(filepath.Join(dir, "fugaro.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		testutil.WriteFiles(t, dir, map[string]string{
			"fugaro.yaml": strings.Replace(string(yaml), "  - graph/**\n", "  - graph/**\n  - docs/**\n", 1),
			"docs/x.md":   "x\n",
			"feature.txt": "the base's side\n",
		})
	})
	rec := runRebase(t, h, resolveAnd("echo agent > docs/x.md && git add docs/x.md"))
	if rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v", rec)
	}
	if got := pushedFile(t, h, "docs/x.md"); got != "x" {
		t.Fatalf("pushed docs/x.md = %q, want the base's content", got)
	}
}

func TestRebasePushRefusesAReadonlyPathBothSidesChanged(t *testing.T) {
	h := roRebaseHarness(t, true, implementTouching("echo pr > graph/a.json"))
	before := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID)
	commitToRemote(t, h.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"graph/a.json": "base2\n"})
	})
	rec := runRebase(t, h, resolveTheFile("graph/a.json"))
	if rec.Status != runstore.StatusFailed || !strings.Contains(rec.Reason, "graph/a.json") {
		t.Fatalf("rec = %+v, want a refusal naming the path", rec)
	}
	if got := testutil.Git(t, h.remote, "rev-parse", "refs/heads/fugaro/"+runID); got != before {
		t.Fatal("the branch was pushed")
	}
}

func TestRebasePushKeepsTheBasesReadonlyChange(t *testing.T) {
	for name, cmd := range map[string]string{
		"untouched": "true",
		"reverted":  "printf 'base\\n' > graph/a.json && git add graph/a.json",
	} {
		t.Run(name, func(t *testing.T) {
			h := roRebaseHarness(t, false, commitOnly("feature"))
			conflictOnFeature(t, h, map[string]string{"graph/a.json": "base2\n"})
			rec := runRebase(t, h, resolveAnd(cmd))
			if rec.Status != runstore.StatusSucceeded {
				t.Fatalf("rec = %+v", rec)
			}
			if got := pushedFile(t, h, "graph/a.json"); got != "base2" {
				t.Fatalf("pushed graph/a.json = %q, want the base's change", got)
			}
		})
	}
}

func TestRebasePushWriteReadonlyExempts(t *testing.T) {
	h := roRebaseHarness(t, false, commitOnly("feature"))
	conflictOnFeature(t, h, nil)
	rec := runRebase(t, h, resolveAnd("echo agent > graph/b.json && git add graph/b.json"), func(s *task.Spec) { s.WriteReadonly = true })
	if rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v", rec)
	}
	if got := pushedFile(t, h, "graph/b.json"); got != "agent" {
		t.Fatalf("pushed graph/b.json = %q, want the agent's edit", got)
	}
}
