package cli

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/routing"
)

// modelsAddRoutingID is the model the routing tests add: a catalog-priced ID
// the project's route already claims by its `deepseek/*` pattern and the table
// routes with no entry at all — the state the owner was left in when
// `fugaro models use` refused a model `models add` had just priced and allowed.
const modelsAddRoutingID = "deepseek/deepseek-v4.1-flash"

// TestModelsAddWritesTheRoutingEntry is the red step: a model `models add`
// leaves priced, claimed and allowed is still a model no run can start, because
// the project's table is what routes a run's calls and no entry of it matches
// the ID (R1, R22) — what `fugaro models use` refuses and what the run's own
// gate refuses at (modelsUseTableCheck). The add writes that entry too, and the
// table it leaves matches the model.
//
// The second add changes nothing: the entry is there, so it is left alone
// rather than written a second time beside it.
func TestModelsAddWritesTheRoutingEntry(t *testing.T) {
	_, projectPath := modelsWriteHomeWith(t, modelsUseRouted)
	path := settingsWriteLayerFile(t, modelsUseLayerCommented)

	out, _, err := execute(t, "models", "add", modelsAddRoutingID)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lc := modelsWriteLocalConfig(t, projectPath)
	if _, err := routing.Resolve(lc.ModelRouting, modelsAddRoutingID); err != nil {
		t.Fatalf("the table still does not route the model it was added to: %v", err)
	}

	// The point of the entry: the pin a person writes next is judged by the
	// table and passes it.
	if out, _, err := execute(t, "models", "use", "coder", modelsAddRoutingID); err != nil {
		t.Fatalf("a model this command just added is refused by the table: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "coder: "+modelsAddRoutingID) {
		t.Errorf("the pin was not written:\n%s", got)
	}

	after := readFileString(t, path)
	if out, _, err := execute(t, "models", "add", modelsAddRoutingID); err != nil {
		t.Fatalf("the second add: %v\n%s", err, out)
	}
	if got := readFileString(t, path); got != after {
		t.Errorf("a second add changed the file:\ngot:\n%s\nwant:\n%s", got, after)
	}
	// One entry, not two: a pattern that matched beside a second entry written
	// for the same model is what the resolver's most-specific answer would hide.
	lc = modelsWriteLocalConfig(t, projectPath)
	n := 0
	for _, e := range lc.ModelRouting {
		if config.PatternMatches(e.Match, modelsAddRoutingID) {
			n++
		}
	}
	if n != 1 {
		// The fixture's own `vendor/model-x` entry does not match it; the entry
		// the add wrote is the only one.
		t.Errorf("the table carries %d entries matching the model, want one: %+v", n, lc.ModelRouting)
	}
}
