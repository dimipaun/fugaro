package cli

//fugaro:labels run

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// The tests here pin C1 of docs/grade-engines: `fugaro engines set --strength`
// and the strength in `fugaro engines list`.

const strengthLayerBody = "defaults:\n  engines:\n    fast:\n      crafts:\n        coder:\n          model: vendor/model-a\n    big:\n      strength: 20\n      crafts:\n        coder:\n          model: vendor/model-b\n"

func TestEnginesSetStrengthAloneKeepsTheCrafts(t *testing.T) {
	path := enginesLayer(t, strengthLayerBody)
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "fast", "--strength", "10"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Defaults.Engines["fast"]
	if e.Strength == nil || *e.Strength != 10 || e.Crafts["coder"].Model != "vendor/model-a" {
		t.Fatalf("engine = %+v, want strength 10 and its coder kept", e)
	}
}

func TestEnginesSetStrengthWithCrafts(t *testing.T) {
	path := enginesLayer(t, "")
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a", "--strength", "5"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if e := enginesRead(t, path).Defaults.Engines["fast"]; e.Strength == nil || *e.Strength != 5 {
		t.Fatalf("engine = %+v, want strength 5", e)
	}
}

func TestEnginesSetStrengthDuplicateNamesTheOther(t *testing.T) {
	path := enginesLayer(t, strengthLayerBody)
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	_, _, err := execute(t, "engines", "set", "fast", "--strength", "20")
	if err == nil || !strings.Contains(err.Error(), "big") {
		t.Fatalf("err = %v, want the duplicate refused naming big", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
	if _, _, err := execute(t, "engines", "set", "fast", "--strength", "0"); err == nil {
		t.Error("a strength of 0 was accepted")
	}
}

func TestEnginesListShowsTheStrength(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, `"engines":{"fast":{"strength":10,"crafts":{"coder":{"model":"vendor/model-a"}}}}`)
	out, _, err := execute(t, "engines", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "STRENGTH") || !strings.Contains(out, "fast    10") {
		t.Errorf("the list does not show the strength:\n%s", out)
	}
	js, _, err := execute(t, "engines", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(js, `"strength": 10`) {
		t.Errorf("the JSON does not carry the strength:\n%s", js)
	}
}

func TestEnginesSetStrengthCopiesANodeOnlyEngine(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	path := settingsManagedLayerFile(t, "version: 1\nproject: aurora\ngcp_project: proj-1234\n"+strengthLayerBody)
	publishEngines(t, f, `"engines":{"node-only":{"description":"d","crafts":{"coder":{"model":"vendor/model-a"},"senior-review":{"model":"vendor/model-b"}}}}`)
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "node-only", "--strength", "40"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	l, ps := config.ParseProjectRepos([]byte(readFileString(t, path)), config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if len(ps) > 0 {
		t.Fatal(ps[0].String())
	}
	e := l.Defaults.Engines["node-only"]
	if e.Strength == nil || *e.Strength != 40 || e.Description != "d" || e.Crafts["coder"].Model != "vendor/model-a" || e.Crafts["senior-review"].Model != "vendor/model-b" {
		t.Fatalf("engine = %+v, want the node's engine whole with strength 40", e)
	}
}

func TestEnginesSetStrengthUnknownEngineRefuses(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	path := settingsManagedLayerFile(t, "version: 1\nproject: aurora\ngcp_project: proj-1234\n"+strengthLayerBody)
	publishEngines(t, f, `"engines":{"other":{"crafts":{"coder":{"model":"vendor/model-a"}}}}`)
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	if _, _, err := execute(t, "engines", "set", "ghost", "--strength", "40"); err == nil || !strings.Contains(err.Error(), "neither") {
		t.Fatalf("err = %v, want the unknown engine refused", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}
