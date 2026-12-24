package cli

//fugaro:labels secrets

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// namedEditRun lowers the binaries cap with no terminal, beside a model price
// this machine's config states and the node does not, and answers the node.
func namedEditRun(t *testing.T, agent bool, args ...string) (map[string]any, string, error) {
	t.Helper()
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "binaries:\n  max_bytes: 2097152\nmodel_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n")
	noAgentSession(t)
	if agent {
		t.Setenv("CLAUDECODE", "1")
	}
	screen, err := writeCallerRun(t, args...)
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	return node, screen, err
}

var lowerBinariesCap = []string{"project", "binaries", "max-bytes", "1048576"}

func TestNoTerminalPublishesTheNamedMemberAndCutsAnUnrelatedOne(t *testing.T) {
	node, screen, err := namedEditRun(t, false, lowerBinariesCap...)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	if jsonText(node["binaries"]) != `{"max_bytes":1048576}` || node["model_prices"] != nil {
		t.Errorf("binaries %s, model_prices %s:\n%s", jsonText(node["binaries"]), jsonText(node["model_prices"]), screen)
	}
	if !strings.Contains(screen, "only this command's change is published") {
		t.Errorf("the screen does not say what was left:\n%s", screen)
	}
}

func TestNoTerminalInAnAgentSessionStillCutsTheNamedMember(t *testing.T) {
	node, screen, err := namedEditRun(t, true, lowerBinariesCap...)
	if err == nil || node["binaries"] != nil || node["model_prices"] != nil {
		t.Errorf("err %v, binaries %s, model_prices %s:\n%s", err, jsonText(node["binaries"]), jsonText(node["model_prices"]), screen)
	}
}

func TestNoTerminalNamedEditDoesNotWaiveACeiling(t *testing.T) {
	node, screen, err := namedEditRun(t, false, "settings", "set", "budget.per_run_usd", "9", "--layer", "local")
	budget, _ := node["budget"].(map[string]any)
	if err == nil || jsonText(budget["per_run_usd"]) != "5" {
		t.Errorf("err %v, budget %s:\n%s", err, jsonText(node["budget"]), screen)
	}
}

// A model_grades block that was already waiting becomes `engines` on the node:
// that is not the command's edit.
func TestNoTerminalNamedEditLeavesWaitingGradesOut(t *testing.T) {
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "binaries:\n  max_bytes: 2097152\nmodel_grades:\n  strong: {model: claude-sonnet-4-6}\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, lowerBinariesCap...)
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if node["binaries"] == nil || node["engines"] != nil {
		t.Errorf("binaries %s, engines %s:\n%s", jsonText(node["binaries"]), jsonText(node["engines"]), screen)
	}
}

// The exemption's own check refuses an agent's session, whatever the gate and
// the confirmation behind it would say.
func TestNameOwnEditRefusesAnAgentSession(t *testing.T) {
	for _, agent := range []bool{false, true} {
		f := newProjectFixture(t, chainInstallationYAML)
		f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
		noAgentSession(t)
		if agent {
			t.Setenv("CLAUDECODE", "1")
		}
		old, err := localcfg.ReadConfigFile(f.path)
		if err != nil {
			t.Fatal(err)
		}
		h := newMigrationRig(t, f, &initOptions{wroteOver: old})
		m, _, err := h.s.plan(t.Context())
		if err != nil || m == nil {
			t.Fatalf("plan: %v %v", m, err)
		}
		h.s.nameOwnEdit(t.Context(), m)
		if (m.before == nil) != agent {
			t.Errorf("agent session %v: the command's own edit named = %v", agent, m.before != nil)
		}
	}
}

// An API root waiting in the file is a host the Bitbucket token could be sent
// to: a command that adds or removes another one publishes its own only.
func TestNoTerminalNamedEditLeavesAPlantedAPIRootOut(t *testing.T) {
	r, db := afterWriteFixture(t)
	r.appendConfig(t, "bitbucket_api_roots:\n  - https://planted.example.com\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, "secrets", "set", "--bitbucket-api-root", "https://bb.example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if got := jsonText(node["bitbucket_api_roots"]); got != `["https://bb.example.com"]` {
		t.Errorf("bitbucket_api_roots %s:\n%s", got, screen)
	}
}

// A grant command with no terminal publishes its own grant, not the ones
// waiting in the file (D4960).
func TestNoTerminalGrantPublishesOnlyTheNamedOne(t *testing.T) {
	r, db := afterWriteFixture(t)
	node := rigDerived(v3Node(nil))
	var published map[string]any
	if err := json.Unmarshal([]byte(`{"allow_repos":["github/acme/app"],"budget":{"mode":"enforce","per_run_usd":5},
		"craft_credentials":[{"name":"a","type":"claude-oauth"},{"name":"b","type":"claude-oauth"}],"version":15}`), &published); err != nil {
		t.Fatal(err)
	}
	maps.Copy(node, published)
	db.Set(projectpolicy.PathShared(), node)
	r.appendConfig(t, "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"+
		"pools:\n  - name: waiting\n    owner: w@example.com\n    members:\n      - a\n")
	noAgentSession(t)
	screen, err := writeCallerRun(t, "accounts", "pool", "add", "--shared", "team", "b", "--owner", "o@example.com")
	if err != nil {
		t.Fatalf("%v\n%s", err, screen)
	}
	got, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
	if pools := jsonText(got["craft_pools"]); pools != `[{"members":["b"],"name":"team","owner":"o@example.com"}]` {
		t.Errorf("craft_pools %s:\n%s", pools, screen)
	}
}

func TestOwnEdit(t *testing.T) {
	for _, tc := range []struct {
		name, base, before, after, want string
		rest                            bool
	}{
		{"an unrelated member stays", `{}`, `{"a":1}`, `{"a":1,"b":2}`, `{"b":2}`, true},
		{"an unrelated entry stays", `{}`, `{"p":{"x":{"u":1}}}`, `{"p":{"x":{"u":1},"y":{"u":2}}}`, `{"p":{"y":{"u":2}}}`, true},
		{"a new entry goes whole", `{}`, `{"p":{"x":{"u":1,"v":1}}}`, `{"p":{"x":{"u":2,"v":1}}}`, `{"p":{"x":{"u":2,"v":1}}}`, false},
		{"a new entry's untouched lists stay", `{}`, `{"p":{"x":{"u":1,"l":["w"],"s":{"l":["w"],"v":1}}}}`, `{"p":{"x":{"u":2,"l":["w"],"s":{"l":["w"],"v":1}}}}`, `{"p":{"x":{"s":{"v":1},"u":2}}}`, true},
		{"a removal goes", `{"p":{"x":1,"y":2}}`, `{"p":{"x":1,"y":2}}`, `{"p":{"y":2}}`, `{"p":{"y":2}}`, false},
		{"a list takes what is added", `{"l":["n"]}`, `{"l":["w"]}`, `{"l":["w","c"]}`, `{"l":["n","c"]}`, true},
		{"a list the node lacks takes what is added", `{}`, `{"m":{"l":["w"]}}`, `{"m":{"l":["w","c"]}}`, `{"m":{"l":["c"]}}`, true},
		{"a list loses what is removed", `{"l":["a","b"]}`, `{"l":["a","b","w"]}`, `{"l":["b","w"]}`, `{"l":["b"]}`, true},
		{"a reorder goes", `{"l":["a","b"]}`, `{"l":["a","b"]}`, `{"l":["b","a"]}`, `{"l":["b","a"]}`, false},
		{"an insert keeps its place", `{"l":["a","b"]}`, `{"l":["a","b","w"]}`, `{"l":["c","a","b","w"]}`, `{"l":["c","a","b"]}`, true},
		{"a keyed entry is one entry", `{"l":[{"match":"x","v":0}]}`, `{"l":[{"match":"x","v":1},{"match":"w","v":1}]}`, `{"l":[{"match":"x","v":2},{"match":"w","v":1}]}`, `{"l":[{"match":"x","v":2}]}`, true},
		{"a new keyed entry goes whole", `{}`, `{"l":[{"match":"w","v":1}]}`, `{"l":[{"match":"w","v":1},{"match":"c","v":1}]}`, `{"l":[{"match":"c","v":1}]}`, true},
		{"images follow", `{}`, `{"image_map":1}`, `{"image_map":1}`, `{"image_map":1}`, false},
	} {
		got, rest, err := ownEdit([]byte(tc.base), []byte(tc.before), []byte(tc.after))
		if err != nil || string(got) != tc.want || rest != tc.rest {
			t.Errorf("%s: got %s rest=%v err=%v, want %s rest=%v", tc.name, got, rest, err, tc.want, tc.rest)
		}
	}
}
