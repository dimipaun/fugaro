package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// wantRunVars is what every stage of the harness's default run must see.
func wantRunVars() map[string]string {
	return map[string]string{
		"FUGARO":             "true",
		"FUGARO_RUN_ID":      runID,
		"FUGARO_REPO":        "acme/app",
		"FUGARO_WORKFLOW":    "app",
		"FUGARO_BASE_BRANCH": "main",
		"FUGARO_BRANCH":      "fugaro/" + runID,
	}
}

// TestStageEnvCarriesRunVars: every agent stage's environment, which is the
// one verify, the gate, shards and render run on too (r.env), carries the
// run's fixed variables.
func TestStageEnvCarriesRunVars(t *testing.T) {
	h := newHarness(t, "", nil)
	if _, err := h.run(t, implement("feature"), review("changes", 1), idle, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) < 2 {
		t.Fatalf("want several stages, got %d", len(h.agent.calls))
	}
	for i, req := range h.agent.calls {
		for k, want := range wantRunVars() {
			if got := envValue(req.Env, k); got != want {
				t.Errorf("call %d: %s = %q, want %q", i, k, got, want)
			}
		}
	}
}

// TestStageEnvRunVarsCannotBeShadowed: a catalog image's ENV (the job's own
// environment under the image stamp) cannot override a run variable, and a
// launch --env naming one is refused at bootstrap.
func TestStageEnvRunVarsCannotBeShadowed(t *testing.T) {
	t.Run("image ENV", func(t *testing.T) {
		h := newHarness(t, "", nil)
		h.deps.Env = append(h.deps.Env, runner.ImageNameEnv+"=base", "IMAGE_PROBE=arrives")
		for k := range wantRunVars() {
			h.deps.Env = append(h.deps.Env, k+"=shadowed")
		}
		if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
			t.Fatal(err)
		}
		if len(h.agent.calls) == 0 {
			t.Fatal("no stage ran")
		}
		for i, req := range h.agent.calls {
			if got := envValue(req.Env, "IMAGE_PROBE"); got != "arrives" {
				t.Errorf("call %d: IMAGE_PROBE = %q: the image's own variables did not arrive, so this proves nothing", i, got)
			}
			for k, want := range wantRunVars() {
				if got := envValue(req.Env, k); got != want {
					t.Errorf("call %d: %s = %q, want %q", i, k, got, want)
				}
			}
		}
	})
	for k := range wantRunVars() {
		t.Run("launch --env "+k, func(t *testing.T) {
			spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app",
				Task: "Add a feature", ShardEnv: map[string]string{k: "shadowed"}}
			h := newHarness(t, "", spec)
			_, err := h.run(t, implement("feature"), review("ship", 0))
			if err == nil || !strings.Contains(err.Error(), "reserved") {
				t.Fatalf("--env %s was not refused as reserved: %v", k, err)
			}
			if len(h.agent.calls) != 0 {
				t.Fatalf("a stage ran with --env %s", k)
			}
		})
	}
}

// TestStageEnvBranchOnlyWhereARunHasOne: a review run pushes no branch, so
// FUGARO_BRANCH is unset there; a follow-up's is the pull request's branch.
// An evaluate run is not here: it starts no agent and runs no repository
// command, so no stage of it could read the variable.
func TestStageEnvBranchOnlyWhereARunHasOne(t *testing.T) {
	t.Run("review", func(t *testing.T) {
		h := newHarness(t, "", reviewTaskSpec("reviewonly", reviewOnlyYAML, 7))
		pushReviewBranch(t, h, "someone-elses-change", func(dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"other.txt": "x\n"})
		})
		addPR(h, 7, "someone-elses-change", "")
		if _, err := h.run(t, review("changes", 1)); err != nil {
			t.Fatal(err)
		}
		if len(h.agent.calls) == 0 {
			t.Fatal("no stage ran")
		}
		for i, req := range h.agent.calls {
			if envValue(req.Env, "FUGARO_RUN_ID") == "" {
				t.Fatalf("call %d: no run variables at all, so this proves nothing", i)
			}
			for _, kv := range req.Env {
				if strings.HasPrefix(kv, "FUGARO_BRANCH=") {
					t.Errorf("call %d: %s in a review run, which pushes no branch", i, kv)
				}
			}
		}
	})
	t.Run("follow-up", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.followUp(t, followID, runID, "")
		if _, err := h.run(t, implement("rename"), review("ship", 0)); err != nil {
			t.Fatal(err)
		}
		if len(h.agent.calls) == 0 {
			t.Fatal("no stage ran")
		}
		for i, req := range h.agent.calls {
			if got, want := envValue(req.Env, "FUGARO_BRANCH"), "fugaro/"+runID; got != want {
				t.Errorf("call %d: FUGARO_BRANCH = %q, want the pull request's %q", i, got, want)
			}
		}
	})
}

// TestCIUnsetByDefault: a repository that does not opt in gets no CI from
// Fugaro in any stage, and an image's own CI arrives untouched, so no
// repository's runs change on upgrade.
func TestCIUnsetByDefault(t *testing.T) {
	h := newHarness(t, "", nil)
	h.deps.Env = append(h.deps.Env, runner.ImageNameEnv+"=base", "CI=false")
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) == 0 {
		t.Fatal("no stage ran")
	}
	for i, req := range h.agent.calls {
		if got := envValue(req.Env, "CI"); got != "false" {
			t.Errorf("call %d: CI = %q, want the image's own false", i, got)
		}
	}
}

// TestCIOptInSetsIt: agent.ci: true sets CI=true in every stage, over an
// image's own CI.
func TestCIOptInSetsIt(t *testing.T) {
	cfg := strings.Replace(testutil.FixtureFiles(t)["fugaro.yaml"], "  triage: false\n", "  triage: false\n  ci: true\n", 1)
	h := newHarness(t, cfg, nil)
	h.deps.Env = append(h.deps.Env, runner.ImageNameEnv+"=base", "CI=false")
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) == 0 {
		t.Fatal("no stage ran")
	}
	for i, req := range h.agent.calls {
		if got := envValue(req.Env, "CI"); got != "true" {
			t.Errorf("call %d: CI = %q, want true", i, got)
		}
	}
}
