package cli

//fugaro:labels run,project

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/runner"
)

// e2eEnginesYAML: `large` is the repository's own entry and `small` an area
// that names the repository as a member, which outranks it (D4124).
const e2eEnginesYAML = `
engines:
  small:
    crafts:
      coder: {model: deepseek/model-a}
      senior-review: {model: deepseek/model-b}
      review: {model: deepseek/model-b}
  large:
    crafts:
      coder: {model: deepseek/model-c}
      senior-review: {model: deepseek/model-d}
      review: {model: deepseek/model-d}
engine:
  repos:
    acme/app: large
  areas:
    - name: cheap
      engine: small
      members: [{repo: acme/app}]
model_routing:
  - match: deepseek/*
    chain:
      - {kind: provider, provider: openrouter}
`

// TestEnginesEndToEnd drives the engines slice as one path: publish the
// catalog, resolve it as the runner does, launch with and without --engine,
// follow up, and meet the two refusals. The runner's own slots and record are
// unexported, so the slots are checked through its exported writers.
func TestEnginesEndToEnd(t *testing.T) {
	noAgentSession(t)

	pf := newProjectFixture(t, e2eEnginesYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	node := publishedPolicy(t, pf)
	cfg := engine.Config{Catalog: node.Engines, Project: node.Engine.Default, ProjectRepos: node.Engine.Repos, ProjectAreas: node.Engine.Areas}

	res, lineup := engine.Resolve(cfg, engine.Request{Repo: "acme/app"})
	if res.Name != "small" || res.From != engine.FromArea || res.Area != "cheap" {
		t.Fatalf("resolved %+v, want small from the member area", res)
	}
	res, lineup = engine.Resolve(cfg, engine.Request{Repo: "acme/app", Engine: "large"})
	if res.Name != "large" || res.From != engine.FromRequest {
		t.Fatalf("resolved %+v, want --engine large to beat the area", res)
	}
	res, _ = engine.Resolve(cfg, engine.Request{Repo: "acme/app", Engine: "large", Carried: true})
	if res.Name != "large" || res.From != engine.FromCarried {
		t.Fatalf("resolved %+v, want a carried large", res)
	}

	c := &config.Config{}
	running := map[policy.Level]bool{policy.LevelL1: true, policy.LevelL2: true, policy.LevelL3: true}
	runner.WriteEngineLevels(c, lineup, running)
	if got := c.Agent.Levels.L1.Model; got != "deepseek/model-d" {
		t.Errorf("level 1 runs %q, want large's review model", got)
	}
	if got := c.Agent.Levels.L2.Model; got != "deepseek/model-d" {
		t.Errorf("level 2 runs %q, want large's senior-review model", got)
	}

	rewriteProjectConfig(t, pf, strings.Replace(e2eEnginesYAML, "match: deepseek/*", "match: deepseek/model-a", 1))
	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil || !strings.Contains(err.Error(), "fugaro routing") {
		t.Fatalf("an unrouted engine model was published: %v", err)
	}

	path := enginesLocal(t, "")
	before := readFileString(t, path)
	if _, _, err := execute(t, "engines", "set", "x", "--craft", "coder.access=pool"); err == nil {
		t.Error("engines set took an access")
	}
	if readFileString(t, path) != before {
		t.Error("a refused engines set changed the file")
	}
	_, ps := config.ParseProjectRepos([]byte(rigorAnchors+"defaults:\n  engines:\n    x:\n      crafts:\n        coder: {model: vendor/model-a, access: pool}\n"), rigorAnchor)
	if len(ps) > 0 {
		t.Errorf("a layer is refused for its retired engines block (D5097): %v", ps)
	}

	f := newCloudFixture(t)
	body, err := json.Marshal(map[string]any{"engines": node.Engines, "engine": node.Engine})
	if err != nil {
		t.Fatal(err)
	}
	publishEngines(t, f, strings.TrimSuffix(strings.TrimPrefix(string(body), "{"), "}"))
	largeID := wallRunIDAt(0, "100000", "abcd")
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", largeID, "--engine", "large", "A task"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, largeID).Engine; got != "large" {
		t.Fatalf("task carries engine %q, want large", got)
	}
	seedRootEngine(t, f, "large")
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).Engine; got != "large" {
		t.Fatalf("the follow-up carries engine %q, want large", got)
	}
}
