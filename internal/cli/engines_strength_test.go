package cli

//fugaro:labels run

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// The tests here pin C1 of docs/grade-engines: `fugaro engines set --strength`
// and the strength in `fugaro engines list`.

const strengthLocalBody = "engines:\n  fast:\n    crafts:\n      coder:\n        model: vendor/model-a\n  big:\n    strength: 20\n    crafts:\n      coder:\n        model: vendor/model-b\n"

func TestEnginesSetStrengthAloneKeepsTheCrafts(t *testing.T) {
	path := enginesLocal(t, strengthLocalBody)
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "fast", "--strength", "10"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Engines["fast"]
	if e.Strength == nil || *e.Strength != 10 || e.Crafts["coder"].Model != "vendor/model-a" {
		t.Fatalf("engine = %+v, want strength 10 and its coder kept", e)
	}
}

func TestEnginesSetStrengthWithCrafts(t *testing.T) {
	path := enginesLocal(t, "")
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "fast", "--craft", "coder=vendor/model-a", "--strength", "5"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if e := enginesRead(t, path).Engines["fast"]; e.Strength == nil || *e.Strength != 5 {
		t.Fatalf("engine = %+v, want strength 5", e)
	}
}

func TestEnginesSetStrengthDuplicateNamesTheOther(t *testing.T) {
	path := enginesLocal(t, strengthLocalBody)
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
	appendConfig(t, strengthLocalBody)
	path := os.Getenv("FUGARO_CONFIG")
	publishEngines(t, f, `"engines":{"node-only":{"description":"d","crafts":{"coder":{"model":"vendor/model-a","effort":"low"},"senior-review":{"model":"vendor/model-b"}}}}`)
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "node-only", "--strength", "40"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Engines["node-only"]
	if e.Strength == nil || *e.Strength != 40 || e.Description != "d" || e.Crafts["coder"] != (config.Craft{Model: "vendor/model-a", Effort: "low"}) || e.Crafts["senior-review"].Model != "vendor/model-b" {
		t.Fatalf("engine = %+v, want the node's engine whole with strength 40", e)
	}
}

func TestEnginesSetStrengthUnknownEngineRefuses(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	appendConfig(t, strengthLocalBody)
	path := os.Getenv("FUGARO_CONFIG")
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

// D5161: a file entry replaces the node's by name, so a bare --effort on an
// engine only the node holds would publish an engine with no model.
func TestEnginesSetEffortCopiesANodeOnlyEngine(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	appendConfig(t, strengthLocalBody)
	path := os.Getenv("FUGARO_CONFIG")
	publishEngines(t, f, `"engines":{"node-only":{"description":"d","strength":30,"crafts":{"coder":{"model":"vendor/model-a","effort":"low"},"senior-review":{"model":"vendor/model-b"}}}}`)
	noAgentSession(t)
	noTerminal(t)
	if out, _, err := execute(t, "engines", "set", "node-only", "--effort", "senior-review=high"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	e := enginesRead(t, path).Engines["node-only"]
	if e.Strength == nil || *e.Strength != 30 || e.Description != "d" ||
		e.Crafts["coder"] != (config.Craft{Model: "vendor/model-a", Effort: "low"}) ||
		e.Crafts["senior-review"] != (config.Craft{Model: "vendor/model-b", Effort: "high"}) {
		t.Fatalf("engine = %+v, want the node's engine whole with the asked effort", e)
	}
	help, _, err := execute(t, "engines", "set", "--help")
	if err != nil || !strings.Contains(help, "either flag copies the engine whole") {
		t.Errorf("the help does not say a bare --effort copies a node-only engine: %v\n%s", err, help)
	}
}

// The loader refuses an effort on a craft whose model a provider of this
// machine serves, so a copy that kept the node's would refuse the whole write.
func TestEnginesSetCopySkipsAServedCraftsEffort(t *testing.T) {
	for _, flag := range [][]string{{"--strength", "40"}, {"--effort", "senior-review=high"}} {
		t.Run(flag[0], func(t *testing.T) {
			f := newCloudFixture(t)
			engineCheckout(t, f, runEngineRepoYAML)
			appendConfig(t, "providers:\n  openrouter: { kind: anthropic-compat, base_url: \"https://openrouter.ai/api\", auth: bearer, secret: other-key, models: [\"deepseek/*\"], allow_data_to: [\"acme/app\"] }\n")
			path := os.Getenv("FUGARO_CONFIG")
			publishEngines(t, f, `"engines":{"node-only":{"crafts":{"coder":{"model":"deepseek/model-a","effort":"high"},"senior-review":{"model":"vendor/model-b","effort":"low"}}}}`)
			noAgentSession(t)
			noTerminal(t)
			if out, _, err := execute(t, append([]string{"engines", "set", "node-only"}, flag...)...); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			e := enginesRead(t, path).Engines["node-only"]
			if e.Crafts["coder"] != (config.Craft{Model: "deepseek/model-a"}) {
				t.Errorf("coder = %+v, want the served model with no effort", e.Crafts["coder"])
			}
			if got := e.Crafts["senior-review"]; got.Model != "vendor/model-b" || got.Effort == "" {
				t.Errorf("senior-review = %+v, want its model and an effort kept", got)
			}
		})
	}
}

// An effort-only engine is a legal one (D4633): a name the node does not hold
// has nothing to copy, and the efforts are written alone.
func TestEnginesSetEffortOnANewNameWritesTheEffortAlone(t *testing.T) {
	for name, node := range map[string]string{
		"another engine published": `"engines":{"other":{"crafts":{"coder":{"model":"vendor/model-a"}}}}`,
		"no engines published":     `"engines":{}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			engineCheckout(t, f, runEngineRepoYAML)
			path := os.Getenv("FUGARO_CONFIG")
			publishEngines(t, f, node)
			noAgentSession(t)
			noTerminal(t)
			if out, _, err := execute(t, "engines", "set", "fresh", "--effort", "coder=high"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			e := enginesRead(t, path).Engines["fresh"]
			if len(e.Crafts) != 1 || e.Crafts["coder"] != (config.Craft{Effort: "high"}) {
				t.Fatalf("engine = %+v, want the coder effort alone", e)
			}
		})
	}
}

// The copy would state an `extends` this file cannot resolve, and the loader's
// refusal names a key the file does not hold.
func TestEnginesSetCopyRefusesAnExtendsTheFileLacks(t *testing.T) {
	parent := strings.Repeat("p", 32)
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	appendConfig(t, strengthLocalBody)
	path := os.Getenv("FUGARO_CONFIG")
	publishEngines(t, f, `"engines":{"`+parent+`":{"crafts":{"coder":{"model":"vendor/model-a"}}},"`+rmLongName+`":{"extends":"`+parent+`"}}`)
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	for _, flag := range [][]string{{"--strength", "40"}, {"--effort", "coder=high"}} {
		_, _, err := execute(t, append([]string{"engines", "set", rmLongName}, flag...)...)
		want := "engine " + rmLongName + " extends " + parent + ": set that one first; nothing was written"
		if err == nil || err.Error() != want {
			t.Fatalf("%s: err = %v, want %q", flag[0], err, want)
		}
		rmOneLine(t, err.Error())
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}
