package cli

//fugaro:labels project,update

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

func coderOf(engines config.Engines, name string) string { return engines[name].Crafts["coder"].Model }

// TestUpdateNamesItsOwnRefusalBeforeATeammatesEngine: #6911 item 1. This
// machine's plan is refused for its unrouted z, which no merge cures, so the
// project file's routed n is never planned on and never named.
func TestUpdateNamesItsOwnRefusalBeforeATeammatesEngine(t *testing.T) {
	r := newEnginesTeammateRig(t)
	lc := r.local(t)
	lc.Engines["z"] = config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "vendor/model-x"}}}
	data, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, data); err != nil {
		t.Fatal(err)
	}
	five := 5
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		delete(lc.Engines, "z")
		lc.Engines["n"] = config.Engine{Strength: &five, Crafts: map[string]config.Craft{"coder": {Model: "qwen/model-q"}}}
		p := lc.Providers["openrouter"]
		p.Models = append(p.Models[:len(p.Models):len(p.Models)], "qwen/*")
		lc.Providers["openrouter"] = p
		lc.ModelRouting = append(lc.ModelRouting[:len(lc.ModelRouting):len(lc.ModelRouting)],
			routing.Entry{Match: "qwen/*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter"}}})
	}, "")

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("the update went past this machine's unrouted engine:\n%s", out+errOut)
	}
	if !strings.Contains(err.Error(), "engines.z") || strings.Contains(err.Error(), "engines.n") {
		t.Errorf("the refusal names %v, want this machine's engines.z and not the teammate's engines.n", err)
	}
}

// TestUpdateRouteRemovalConvergesInOneRun: this machine's d runs on a model
// whose routing entry a teammate removed, moving d off it. Its own plan is
// refused for the unrouted d, and the merged engines cure that (#6911). The
// file states no table of its own; one that does is #6911 item 2.
func TestUpdateRouteRemovalConvergesInOneRun(t *testing.T) {
	r := newEnginesTeammateRig(t)
	lc := r.local(t)
	lc.ModelRouting = nil
	lc.Engines["d"] = config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "deepseek/model-a"}}}
	data, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, data); err != nil {
		t.Fatal(err)
	}
	r.update(t)
	r.update(t)

	moved := config.Engine{Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		lc.Engines["d"] = moved
		lc.ModelRouting = []routing.Entry{{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindAnthropic}}}}
	}, "")
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	node["engines"].(map[string]any)["d"] = moved
	// The node's own entries, filtered: the publisher's admit lists stay, and
	// a table written here without them would read as drift.
	table := node["model_routing"].(map[string]any)
	var kept []any
	for _, e := range table["entries"].([]any) {
		if e.(map[string]any)["match"] != "deepseek/*" {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(table["entries"].([]any)) {
		t.Fatalf("the node routes no deepseek/* to remove: %s", jsonText(table))
	}
	table["entries"] = kept
	r.conv.db.Set(projectpolicy.PathShared(), node)

	all := r.update(t)

	for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
		if got := coderOf(engines, "d"); got != "claude-opus-5" {
			t.Errorf("%s runs d's coder on %q, want the teammate's claude-opus-5:\n%s", where, got, all)
		}
	}
	// The file is not compared: the second update puts launcher-pool first in
	// its routing chain (putLauncherPoolFirst), as it does on main.
	was := nodeJSONOf(t, r.conv)
	again := r.update(t)
	if now := nodeJSONOf(t, r.conv); now != was {
		t.Errorf("a second update wrote the node:\n%s\nwas:\n%s", now, was)
	}
	if got := coderOf(r.local(t).Engines, "d"); got != "claude-opus-5" || strings.Contains(again, "replaced on the node") {
		t.Errorf("a second update left d's coder on %q in this machine's file, or replaced an engine:\n%s", got, again)
	}
}
