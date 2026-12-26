package cli

//fugaro:labels models

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// e2eEffortRouting routes vendor/*, which no provider of the fixture serves by
// its own models list: the loader refuses an effort on a model one does (D4636).
const e2eEffortRouting = `
model_routing:
  - match: deepseek/*
    chain:
      - {kind: provider, provider: openrouter}
  - match: vendor/*
    chain:
      - {kind: provider, provider: openrouter}
`

// stageEnvEffort is what the runner does for a stage (stageEffort): the craft's
// resolved effort and the variable that reaches the stage's environment.
func stageEnvEffort(t *testing.T, layers []craft.Layer, stage string) (string, string) {
	t.Helper()
	eff, _ := craft.Resolve(layers, false)
	effort, _ := craft.EffortFor(eff, stage)
	vars, err := agent.EffortVars(effort, false)
	if err != nil {
		t.Fatal(err)
	}
	return effort, vars["CLAUDE_CODE_EFFORT_LEVEL"]
}

// TestCraftEffortEndToEnd follows an effort from the command that writes it to
// the stage that runs at it, by the two roads a value takes: an engine's, set
// and published, and a level's, moved to a craft by `update`.
func TestCraftEffortEndToEnd(t *testing.T) {
	noAgentSession(t)

	was := Version
	Version = "0.46.0"
	t.Cleanup(func() { Version = was })
	pf := newProjectFixture(t, e2eEffortRouting)
	if out, _, err := execute(t, "engines", "set", "deep", "--craft", "coder=vendor/model-a", "--effort", "coder=high"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	node := publishedPolicy(t, pf)
	if got := node.Engines["deep"].Crafts[config.CraftCoder].Model; got != "vendor/model-a" {
		t.Fatalf("the published engine's coder model = %q, want vendor/model-a", got)
	}
	if got := node.Engines["deep"].Crafts[config.CraftCoder].Effort; got != "high" {
		t.Fatalf("the published engine's coder effort = %q, want high", got)
	}
	engine := craft.Layer{Name: "engine deep", Crafts: config.Crafts{Coder: node.Engines["deep"].Crafts[config.CraftCoder]}}
	effort, env := stageEnvEffort(t, []craft.Layer{engine}, "implement")
	if effort != "high" || env != "high" {
		t.Errorf("the coder stage runs at %q with %q in its environment, want high", effort, env)
	}
	r := newLayerRig(t, levelEffortLayer())
	fakeTerminal(t)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	lc.SetEffortHold("")
	project := craft.Layer{Name: craft.SourceProject, Crafts: *publishedCrafts(lc, nil)}
	for stage, want := range map[string]string{"review_first": "low", "review": "high", "triage": "high"} {
		if got, env := stageEnvEffort(t, []craft.Layer{project}, stage); got != want || env != want {
			t.Errorf("%s runs at %q with %q in its environment, want %s", stage, got, env, want)
		}
	}
	if published, _ := layerObject(t, r); strings.Contains(published, "effort") {
		t.Errorf("the published layer still carries an effort:\n%s", published)
	}
}
