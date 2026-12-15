package cli

//fugaro:labels run

import (
	"encoding/json"
	"strings"
	"testing"
)

// The tests here pin T6 of docs/engines/implementation-plan.md:
// `fugaro engines list` reads the published node and prints the catalog with
// each craft's model after inheritance, the picks, and the effective engine.

const enginesListBody = `"engines":{` +
	`"fast":{"crafts":{"coder":{"model":"vendor/model-a"},"senior-review":{"model":"vendor/model-b"}}},` +
	`"lean":{"extends":"fast","crafts":{"coder":{"model":"vendor/model-c"}}}},` +
	`"engine":{"default":"fast","repos":{"acme/other":"lean"}}`

func TestEnginesListPrintsTheCatalog(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, enginesListBody)

	out, _, err := execute(t, "engines", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"fast", "lean", "coder=vendor/model-c", "senior-review=vendor/model-b", "default: fast", "repo acme/other: lean"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestEnginesListJSON(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, enginesListBody)

	out, _, err := execute(t, "engines", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc enginesListDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not one document: %v\n%s", err, out)
	}
	if doc.Version != 1 || len(doc.Engines) != 2 || doc.Default != "fast" {
		t.Fatalf("doc = %+v", doc)
	}
	if doc.Engines[1].Crafts["coder"] != "vendor/model-c" || doc.Engines[1].Crafts["senior-review"] != "vendor/model-b" {
		t.Errorf("lean's crafts = %v, want its own coder and the parent's senior review", doc.Engines[1].Crafts)
	}
}

func TestEnginesListEmptySaysHow(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)

	out, _, err := execute(t, "engines", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no engines") || !strings.Contains(out, "fugaro engines set") {
		t.Errorf("output = %q", out)
	}
}

func TestEnginesListShowsEffective(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, enginesListBody)

	out, _, err := execute(t, "engines", "list")
	if err != nil {
		t.Fatal(err)
	}
	if want := "effective for acme/other: lean (repo)"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}
