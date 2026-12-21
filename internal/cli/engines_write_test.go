package cli

//fugaro:labels run

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// The tests here pin T7 of docs/engines/implementation-plan.md: the writes of
// `fugaro engines set|rm|use` into the project layer file, through rigor set's
// own write path.

func enginesLayer(t *testing.T, body string) string {
	t.Helper()
	settingsWriteHome(t)
	return settingsManagedLayerFile(t, rigorAnchors+body)
}

func enginesRead(t *testing.T, path string) *config.ProjectRepos {
	t.Helper()
	l, ps := config.ParseProjectRepos([]byte(readFileString(t, path)), rigorAnchor)
	if len(ps) > 0 {
		t.Fatalf("the file does not read back: %s", ps[0].String())
	}
	return l
}

func TestEnginesSetWritesTheLayer(t *testing.T) {
	path := enginesLayer(t, "")
	noAgentSession(t)
	noTerminal(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a", "--craft", "senior-review=vendor/model-b", "--description", "cheap")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Defaults.Engines["fast"]
	if e.Description != "cheap" || e.Crafts["coder"].Model != "vendor/model-a" || e.Crafts["senior-review"].Model != "vendor/model-b" {
		t.Fatalf("engine = %+v", e)
	}
	if _, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-c"); err != nil {
		t.Fatal(err)
	}
	e = enginesRead(t, path).Defaults.Engines["fast"]
	if e.Crafts["coder"].Model != "vendor/model-c" || len(e.Crafts) != 1 || e.Description != "" {
		t.Fatalf("a second set must replace the engine whole: %+v", e)
	}
	before := readFileString(t, path)
	if out, _, err := execute(t, "engines", "set", "bad", "--craft", "nope=vendor/model-a"); err == nil {
		t.Fatalf("an unknown craft was written:\n%s", out)
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}

func TestEnginesRmRefusesWhileUsed(t *testing.T) {
	path := enginesLayer(t, "defaults:\n  engines:\n    fast:\n      crafts:\n        coder:\n          model: vendor/model-a\n    lean:\n      extends: fast\n  engine:\n    default: fast\n    repos:\n      acme/app: lean\n")
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	_, _, err := execute(t, "engines", "rm", "fast")
	if err == nil || !strings.Contains(err.Error(), "the default") || !strings.Contains(err.Error(), "lean") {
		t.Fatalf("err = %v, want the default and lean named", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused rm changed the file")
	}
	_, _, err = execute(t, "engines", "rm", "lean")
	if err == nil || !strings.Contains(err.Error(), "acme/app") {
		t.Fatalf("err = %v, want the repository named", err)
	}
}

func TestEnginesRmRemovesAnUnusedEngine(t *testing.T) {
	path := enginesLayer(t, "defaults:\n  engines:\n    fast:\n      crafts:\n        coder:\n          model: vendor/model-a\n")
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "rm", "fast"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := enginesRead(t, path).Defaults.Engines; len(got) != 0 {
		t.Fatalf("engines = %v", got)
	}
}

func TestEnginesUseRepoAndArea(t *testing.T) {
	path := enginesLayer(t, "defaults:\n  engines:\n    fast:\n      crafts:\n        coder:\n          model: vendor/model-a\n    lean:\n      extends: fast\n")
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "use", "fast"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "engines", "use", "lean", "--repo", "acme/app"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "engines", "use", "lean", "--area", "docs/**", "--name", "docs"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := execute(t, "engines", "use", "lean", "--area", "web/**", "--name", "web", "--repo", "acme/app"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Defaults.Engine
	if e.Default != "fast" || e.Repos["acme/app"] != "lean" || len(e.Areas) != 2 {
		t.Fatalf("engine = %+v", e)
	}
	if e.Areas[0].Match != "docs/**" || e.Areas[0].Engine != "lean" || len(e.Areas[1].Members) != 1 || e.Areas[1].Members[0].Repo != "acme/app" {
		t.Fatalf("areas = %+v", e.Areas)
	}
	before := readFileString(t, path)
	if _, _, err := execute(t, "engines", "use", "ghost"); err == nil {
		t.Fatal("an engine outside the catalog was made the default")
	}
	if readFileString(t, path) != before {
		t.Error("a refused use changed the file")
	}
}

func TestEnginesWriteAsksNothing(t *testing.T) {
	enginesLayer(t, "")
	noAgentSession(t)
	noTerminal(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	assertNoPrompt(t, out)
}

func TestEnginesWriteEndsWithUpdate(t *testing.T) {
	enginesLayer(t, "")
	noAgentSession(t)
	noTerminal(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "next: fugaro update") {
		t.Errorf("output does not end with the update line:\n%s", out)
	}
}

func TestEnginesWriteGoesThroughTheManagedStep(t *testing.T) {
	path := enginesLayer(t, "")
	agentSession(t)
	out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a")
	if err != nil {
		t.Fatalf("an agent session's engine write needs no keep sentence: %v\n%s", err, out)
	}
	if _, ok := enginesRead(t, path).Defaults.Engines["fast"]; !ok {
		t.Error("the agent session's write did not land")
	}
}
