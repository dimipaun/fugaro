package cli

//fugaro:labels run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The tests here pin that `engines set` and `engines rm` read the node of the
// project whose file they write, never the one a second selection lands on.

const nodeOnlyEngine = `"engines":{"node-only":{"strength":30,"crafts":{"coder":{"model":"vendor/model-a"}}}}`

// enginesOtherProject leaves the working directory a checkout of aurora and
// aims FUGARO_CONFIG at a second project, other, with a database of its own;
// a write there from this checkout names it with --config.
func enginesOtherProject(t *testing.T) (aurora *cloudFixture, other *testutil.Budget, auroraPath, otherPath string) {
	t.Helper()
	aurora = newCloudFixture(t)
	engineCheckout(t, aurora, runEngineRepoYAML)
	auroraPath = os.Getenv("FUGARO_CONFIG")
	other = testutil.NewBudget(t)
	// Deployed rules and no policy node: nothing is published there yet.
	adoptBudgetFake(other.DB)
	other.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	body := strings.Replace(readFileString(t, auroraPath), "name: aurora", "name: other", 1)
	body = strings.ReplaceAll(body, aurora.budget.DB.URL, other.DB.URL)
	otherPath = filepath.Join(filepath.Dir(auroraPath), "other.yaml")
	if err := os.WriteFile(otherPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", otherPath)
	noAgentSession(t)
	noTerminal(t)
	return aurora, other, auroraPath, otherPath
}

func publishEnginesTo(b *testutil.Budget, body string) {
	b.DB.Set(projectpolicy.PathShared(), json.RawMessage(withLaunchJob(`{"version":16,"allow_repos":["*"],`+body+`}`)))
}

func TestEnginesSetReadsTheEditedProjectsNode(t *testing.T) {
	t.Run("the checkout's node holds it, the edited project's has no node", func(t *testing.T) {
		aurora, other, auroraPath, otherPath := enginesOtherProject(t)
		publishEngines(t, aurora, nodeOnlyEngine)
		if other.DB.Value(projectpolicy.PathShared()) != nil {
			t.Fatal("the edited project's database holds a policy node")
		}
		before := readFileString(t, auroraPath)
		if out, _, err := execute(t, "engines", "set", "node-only", "--effort", "coder=high", "--config", otherPath); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		e := enginesRead(t, otherPath).Engines["node-only"]
		if e.Strength != nil || len(e.Crafts) != 1 || e.Crafts["coder"] != (config.Craft{Effort: "high"}) {
			t.Fatalf("engine = %+v, want the effort alone: the checkout's engine is another project's", e)
		}
		if readFileString(t, auroraPath) != before {
			t.Error("the checkout's project file changed")
		}
	})
	t.Run("the edited project's node holds it", func(t *testing.T) {
		_, other, _, otherPath := enginesOtherProject(t)
		publishEnginesTo(other, nodeOnlyEngine)
		if out, _, err := execute(t, "engines", "set", "node-only", "--effort", "coder=high", "--config", otherPath); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		e := enginesRead(t, otherPath).Engines["node-only"]
		if e.Strength == nil || *e.Strength != 30 || e.Crafts["coder"] != (config.Craft{Model: "vendor/model-a", Effort: "high"}) {
			t.Fatalf("engine = %+v, want the edited project's engine copied with the effort", e)
		}
	})
}

func TestEnginesRmReadsTheEditedProjectsNode(t *testing.T) {
	aurora, _, _, otherPath := enginesOtherProject(t)
	publishEngines(t, aurora, nodeOnlyEngine)
	before := readFileString(t, otherPath)
	_, _, err := execute(t, "engines", "rm", "node-only", "--config", otherPath)
	if err == nil || !strings.Contains(err.Error(), "no engine named node-only") {
		t.Fatalf("err = %v, want the unknown engine refused", err)
	}
	if readFileString(t, otherPath) != before {
		t.Error("a refused rm changed the file")
	}
}

func TestEnginesSetNodeReadFailureWritesNothing(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	path := os.Getenv("FUGARO_CONFIG")
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`"not a policy"`))
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	out, _, err := execute(t, "engines", "set", "fresh", "--effort", "coder=high")
	if err == nil || strings.Contains(err.Error(), "neither") {
		t.Fatalf("err = %v, want the read's own error\n%s", err, out)
	}
	if readFileString(t, path) != before {
		t.Error("a failed read changed the file")
	}
}

func TestEnginesSetCopyRefusesAStrengthTie(t *testing.T) {
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	appendConfig(t, strengthLocalBody)
	path := os.Getenv("FUGARO_CONFIG")
	publishEngines(t, f, `"engines":{"node-only":{"strength":20,"crafts":{"coder":{"model":"vendor/model-a"}}}}`)
	noAgentSession(t)
	noTerminal(t)
	before := readFileString(t, path)
	_, _, err := execute(t, "engines", "set", "node-only", "--effort", "coder=high")
	if err == nil || !strings.Contains(err.Error(), "big") || !strings.Contains(err.Error(), "node-only") || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err = %v, want the tie refused naming big and node-only", err)
	}
	if readFileString(t, path) != before {
		t.Error("a refused write changed the file")
	}
}
