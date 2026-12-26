package cli

//fugaro:labels models,craft

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// The tests here pin T8 of docs/craft-model-lists: the two writers of a
// craft's model list, and the two listings that print it.

const craftListProvider = `providers:
  openrouter:
    kind: anthropic-compat
    auth: bearer
    base_url: https://openrouter.ai/api
    secret: openrouter-key
    models: ["vendor/*"]
`

const craftListEngines = `"engines":{"cheap":{"crafts":{` +
	`"coder":{"model":"vendor/model-a","models":["vendor/model-a","vendor/model-b"]},` +
	`"senior-review":{"model":"vendor/model-c"}}}}`

func craftListLocal(t *testing.T, body string) string {
	t.Helper()
	path := enginesLocal(t, craftListProvider+body)
	noAgentSession(t)
	noTerminal(t)
	return path
}

func mustExecute(t *testing.T, args ...string) string {
	t.Helper()
	out, _, err := execute(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

func TestEnginesSetWritesAList(t *testing.T) {
	path := craftListLocal(t, "")
	mustExecute(t, "engines", "set", "cheap", "--craft", "coder=vendor/model-a,vendor/model-b", "--craft", "senior-review=vendor/model-c")
	e := enginesRead(t, path).Engines["cheap"]
	if e.Crafts["coder"] != listCraft("vendor/model-a", "vendor/model-b") || e.Crafts["senior-review"] != (config.Craft{Model: "vendor/model-c"}) {
		t.Fatalf("engine = %+v", e)
	}
	before := readFileString(t, path)
	for _, bad := range []string{"vendor/model-a,", ",vendor/model-a", "vendor/model-a,vendor/model-a", "vendor/model-a,elsewhere/model-b"} {
		if _, _, err := execute(t, "engines", "set", "cheap", "--craft", "coder="+bad); err == nil || !strings.Contains(err.Error(), "engines.cheap.crafts.coder.models[") {
			t.Errorf("%s: err = %v, want the list refused at its own key", bad, err)
		}
	}
	if readFileString(t, path) != before {
		t.Error("a refused list changed the file")
	}
}

func TestEnginesSetOneModelClearsTheList(t *testing.T) {
	path := craftListLocal(t, "engines:\n  cheap:\n    crafts:\n      coder:\n        models: [vendor/model-a, vendor/model-b]\n")
	mustExecute(t, "engines", "set", "cheap", "--craft", "coder=vendor/model-b")
	if c := enginesRead(t, path).Engines["cheap"].Crafts["coder"]; c != (config.Craft{Model: "vendor/model-b"}) {
		t.Fatalf("coder = %+v, want the one model and no list", c)
	}
}

func TestEnginesSetStrengthKeepsTheList(t *testing.T) {
	for _, flag := range [][]string{{"--strength", "40"}, {"--effort", "senior-review=high"}} {
		t.Run(flag[0], func(t *testing.T) {
			f := newCloudFixture(t)
			engineCheckout(t, f, runEngineRepoYAML)
			appendConfig(t, strings.Replace(craftListProvider, `"vendor/*"`, `"vendor/model-a", "vendor/model-b"`, 1))
			publishEngines(t, f, craftListEngines)
			noAgentSession(t)
			noTerminal(t)
			mustExecute(t, append([]string{"engines", "set", "cheap"}, flag...)...)
			e := enginesRead(t, os.Getenv("FUGARO_CONFIG")).Engines["cheap"]
			if e.Crafts["coder"] != listCraft("vendor/model-a", "vendor/model-b") {
				t.Fatalf("coder = %+v, want the node's list copied", e.Crafts["coder"])
			}
		})
	}
}

func TestModelsUseWritesACraftList(t *testing.T) {
	for name, body := range map[string]string{
		"no craft":       "",
		"one model":      "crafts:\n  coder:\n    # why this one\n    model: vendor/model-c\n",
		"a block list":   "crafts:\n  coder:\n    models:\n      - vendor/model-c\n      - vendor/model-a\n",
		"an inline list": "crafts:\n  coder:\n    models: [vendor/model-c, vendor/model-a]\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := craftListLocal(t, body)
			mustExecute(t, "models", "use", "crafts.coder.models", "vendor/model-a,vendor/model-b")
			if c := enginesRead(t, path).Crafts.Coder; c != listCraft("vendor/model-a", "vendor/model-b") {
				t.Fatalf("coder = %+v\n%s", c, readFileString(t, path))
			}
		})
	}
	t.Run("an engine's craft", func(t *testing.T) {
		path := craftListLocal(t, "engines:\n  cheap:\n    crafts:\n      coder:\n        model: vendor/model-c\n")
		mustExecute(t, "models", "use", "engines.cheap.crafts.coder.models", "vendor/model-a,vendor/model-b")
		if c := enginesRead(t, path).Engines["cheap"].Crafts["coder"]; c != listCraft("vendor/model-a", "vendor/model-b") {
			t.Fatalf("coder = %+v", c)
		}
	})
	t.Run("a bad list", func(t *testing.T) {
		path := craftListLocal(t, "crafts:\n  coder:\n    model: vendor/model-c\n")
		before := readFileString(t, path)
		for _, args := range [][]string{
			{"crafts.coder.models", "vendor/model-a,"},
			{"crafts.coder.models", "vendor/model-a,elsewhere/model-b"},
			{"crafts.coder.models", ""},
			{"crafts.nobody.models", "vendor/model-a,vendor/model-b"},
			{"crafts.coder.models", "vendor/model-a,vendor/model-b", "--layer", "project"},
		} {
			if out, _, err := execute(t, append([]string{"models", "use"}, args...)...); err == nil {
				t.Errorf("%v was written:\n%s", args, out)
			}
		}
		if readFileString(t, path) != before {
			t.Error("a refused list changed the file")
		}
	})
}

func TestCraftListWriteKeepsAnUnchangedList(t *testing.T) {
	path := []string{"crafts", "coder"}
	for _, list := range []string{
		"models: [a/one, b/two] # cheap first\n",
		"models: [\n      a/one, # the usual\n      b/two,\n    ]\n",
		"models:\n      - a/one # the usual\n      - b/two\n",
	} {
		src := "crafts:\n  coder:\n    " + list
		if got, err := setCraftModels([]byte(src), path, []string{"a/one", "b/two"}); err != nil || string(got) != src {
			t.Errorf("err = %v, got\n%swant\n%s", err, got, src)
		}
	}
}

func TestModelsUseWithOneModelClearsTheList(t *testing.T) {
	path := craftListLocal(t, "crafts:\n  coder:\n    models: [vendor/model-a, vendor/model-b]\n")
	mustExecute(t, "models", "use", "crafts.coder.models", "vendor/model-b")
	if c := enginesRead(t, path).Crafts.Coder; c != (config.Craft{Model: "vendor/model-b"}) {
		t.Fatalf("coder = %+v, want the one model and no list", c)
	}
}

func TestCraftListWritesRefuseACodingAgentSession(t *testing.T) {
	path := craftListLocal(t, "")
	before := readFileString(t, path)
	t.Setenv("CLAUDECODE", "1")
	for _, args := range [][]string{
		{"models", "use", "crafts.coder.models", "vendor/model-a,vendor/model-b"},
		{"engines", "set", "cheap", "--craft", "coder=vendor/model-a,vendor/model-b"},
	} {
		if out, _, err := execute(t, args...); err == nil || !strings.Contains(err.Error(), "coding agent's session") {
			t.Errorf("%v: err = %v, want the session refused\n%s", args, err, out)
		}
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}

// craftListFixture is craftFixture with the coder on a list of two.
func craftListFixture(t *testing.T, second string) {
	t.Helper()
	craftFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	const one = "coder: {model: deepseek/deepseek-v4.1-flash,"
	body := readFileString(t, path)
	if !strings.Contains(body, one) {
		t.Fatalf("the fixture's coder moved:\n%s", body)
	}
	body = strings.Replace(body, one, "coder: {models: [deepseek/deepseek-v4.1-flash, "+second+"],", 1)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCraftLsShowsAList(t *testing.T) {
	craftListFixture(t, "deepseek/deepseek-v4-pro")
	rows := craftEffortJSON(t)
	for _, name := range []string{"coder", "test-selector"} {
		if r := rows[name]; r.Model != "deepseek/deepseek-v4.1-flash" || strings.Join(r.Models, " ") != "deepseek/deepseek-v4.1-flash deepseek/deepseek-v4-pro" {
			t.Errorf("%s = %+v, want the first model and both on the list", name, r)
		}
	}
	if r := rows["senior-review"]; r.Models != nil {
		t.Errorf("senior-review = %+v, want no list", r)
	}
	if out := mustExecute(t, "craft", "ls"); !strings.Contains(out, "deepseek/deepseek-v4.1-flash or deepseek/deepseek-v4-pro, cheapest per run") {
		t.Errorf("the text does not show the list:\n%s", out)
	}
}

func TestCraftLsNamesAnUnservableListedModel(t *testing.T) {
	craftListFixture(t, "deepseek/no-such-model")
	r := craftEffortJSON(t)["coder"]
	if r.Servable || !strings.HasPrefix(r.ModelProblem, "deepseek/no-such-model: ") {
		t.Errorf("coder = %+v, want the second model named as unservable", r)
	}

	path := os.Getenv("FUGARO_CONFIG")
	body := strings.Replace(readFileString(t, path), "match: deepseek/*", "match: deepseek/deepseek-v4.1-flash", 1)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r = craftEffortJSON(t)["coder"]
	if !strings.HasPrefix(r.ChainProblem, "deepseek/no-such-model: ") || len(r.Chain) != 1 {
		t.Errorf("coder = %+v, want the first model's chain and the second's problem", r)
	}
}

func TestEnginesListShowsAList(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, strings.TrimSuffix(craftListEngines, "}")+`,"plain":{"crafts":{"coder":{"model":"vendor/model-a"}}}}`)
	if out := mustExecute(t, "engines", "list"); !strings.Contains(out, "coder=vendor/model-a or vendor/model-b, cheapest per run") {
		t.Errorf("the text does not show the list:\n%s", out)
	}
	js := mustExecute(t, "engines", "list", "--json")
	var doc enginesListDoc
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatal(err)
	}
	if c := doc.Engines[0]; c.Crafts["coder"] != "vendor/model-a" || strings.Join(c.CraftModels["coder"], " ") != "vendor/model-a vendor/model-b" || c.CraftModels["senior-review"] != nil {
		t.Errorf("cheap = %+v", c)
	}
	if strings.Count(js, `"craft_models"`) != 1 {
		t.Errorf("an engine with no list carries craft_models:\n%s", js)
	}
}
