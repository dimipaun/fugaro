package cli

//fugaro:labels models

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/testutil"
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

// TestModelsUseSendsACatalogModelToModelsAdd: a model nobody added — the state
// the owner was left in, priced and allowed but routed by no entry — is still
// refused by `fugaro models use`, and the refusal names the one command that
// fixes it. Where the built-in catalog prices the model that command is
// `fugaro models add <id>`, which writes the route, the claim, the price, the
// allow-list entry and the entry as one; a model only `--price-in`/`--price-out`
// could add keeps RT3's own `fugaro routing set`, because the add would not take
// it without those rates.
func TestModelsUseSendsACatalogModelToModelsAdd(t *testing.T) {
	modelsWriteHomeWith(t, modelsUseRouted)
	path := settingsWriteLayerFile(t, modelsUseLayerCommented)
	before := readFileString(t, path)

	out, _, err := execute(t, "models", "use", "coder", modelsAddRoutingID)
	if err == nil {
		t.Fatalf("a model no entry of the table matches was accepted:\n%s", out)
	}
	if !strings.Contains(err.Error(), "fugaro models add "+modelsAddRoutingID) {
		t.Errorf("the refusal does not name the one command that writes the entry:\n%v", err)
	}
	if strings.Contains(err.Error(), "fugaro routing set "+modelsAddRoutingID) {
		t.Errorf("the refusal of a catalog model still sends the person to `routing set`:\n%v", err)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused switch wrote the file:\n%s", got)
	}

	// The fix the refusal names is the one that works: the same model, through
	// the command it names, and the pin the owner wanted lands.
	if out, _, err := execute(t, "models", "add", modelsAddRoutingID); err != nil {
		t.Fatalf("the command the refusal names refused the model: %v\n%s", err, out)
	}
	if out, _, err := execute(t, "models", "use", "coder", modelsAddRoutingID); err != nil {
		t.Fatalf("the pin the refusal was about is still refused: %v\n%s", err, out)
	}

	// A model the catalog does not price keeps the `routing set` pointer: an
	// `models add` of it would refuse without the two rates.
	if out, _, err := execute(t, "models", "use", "coder", "qwen/qwen3-coder"); err == nil {
		t.Fatalf("a model no entry of the table matches was accepted:\n%s", out)
	} else if !strings.Contains(err.Error(), "fugaro routing set qwen/qwen3-coder") {
		t.Errorf("the refusal of a model the catalog does not price lost the entry it names:\n%v", err)
	}
}

// TestModelsAddRefusesToPublishATableThatLeavesAPinUnrouted: the entry the add
// writes turns a project that routes by nothing into one that routes by that
// table (the node's table is replaced by the locally stated one,
// modelRoutingForPublish), and a table only one model has an entry in refuses
// every other model a run of the project can call (R22) — here the two the
// checkout's own file pins. The table's own checks are what `fugaro routing set`
// gates on, and this write gates on the same list: the add is refused, nothing
// is written and the refusal names the entry each pin needs.
func TestModelsAddRefusesToPublishATableThatLeavesAPinUnrouted(t *testing.T) {
	_, path := modelsWriteHome(t)
	file := strings.ReplaceAll(readFileString(t, path), "aurora-gcp", testutil.PinsGCPProject)
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	modelsWriteCheckout(t, modelsWriteHomeDir(t, path), "owner/repo-b", modelsWriteRepoYAML)
	before := readFileString(t, path)

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err == nil {
		t.Fatalf("the add published a table that leaves the project's pins unrouted:\n%s", out)
	}
	for _, pin := range []string{"deepseek/deepseek-v4-flash", "claude-sonnet-5-5"} {
		if !strings.Contains(err.Error(), "no entry of the table matches \""+pin+"\"") {
			t.Errorf("the refusal does not name the pin that would be left unrouted (%s):\n%v", pin, err)
		}
	}
	if !strings.Contains(err.Error(), "fugaro routing set ") {
		t.Errorf("the refusal names no fix for the pins:\n%v", err)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused add wrote the file:\n%s", got)
	}
	settingsNoBackup(t, path)
}
