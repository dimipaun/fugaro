package runner_test

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
)

// TestCraftSkillsFromConfigToPrompt: the project's list for coder and the
// repository's for senior-review each reach their own stage, and neither
// reaches the first-line or the security review.
func TestCraftSkillsFromConfigToPrompt(t *testing.T) {
	cfg := strings.Replace(securityLoopCfg(t), "agent:\n", "agent:\n  crafts:\n    senior-review: { skills: [edge-review] }\n", 1)
	spec := layerSpec("version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  agent:\n    crafts:\n      coder: { skills: [\"project:go-style\"] }\n")
	spec.Workflow = "app"
	h := newHarnessFiles(t, cfg, spec, securityLoopFiles)
	told := map[string]string{}
	seen := func(s step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			rec, err := h.store.ReadRecord(ctx)
			if err != nil {
				t.Fatal(err)
			}
			told[rec.Stage] = req.Prompt + req.AppendSystemPrompt
			return s(t, ctx, req)
		}
	}
	rec, err := h.run(t, seen(implementOnAListedPath), seen(review("ship", 0)), seen(review("ship", 0)), seen(review("ship", 0)))
	if err != nil {
		t.Fatal(err)
	}
	if got := stageNames(rec); !eq(got, "implement", "review_first", "review", "adversarial") {
		t.Fatalf("stages = %v", got)
	}
	for stage, names := range map[string]string{"implement": "project:go-style", "review": "edge-review"} {
		if !strings.Contains(told[stage], skillWords+names+skillGoOn) {
			t.Errorf("%s is not told to load %s:\n%s", stage, names, told[stage])
		}
	}
	for _, stage := range []string{"review_first", "adversarial"} {
		if strings.Contains(told[stage], skillWords) {
			t.Errorf("%s is told to load skills:\n%s", stage, told[stage])
		}
	}
}
