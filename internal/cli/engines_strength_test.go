package cli

//fugaro:labels run

import (
	"strings"
	"testing"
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
	before := readFileString(t, path)
	if _, _, err := execute(t, "engines", "set", "new", "--strength", "30"); err == nil || !strings.Contains(err.Error(), "--craft") {
		t.Errorf("err = %v, want a new engine refused naming --craft", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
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
