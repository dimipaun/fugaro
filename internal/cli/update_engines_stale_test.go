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

const enginesStaleLocalYAML = "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n  mine:\n    crafts:\n      coder: {model: claude-opus-5}\n"

const enginesTookDeep = "engine deep: took the published one; change it with `fugaro engines set`"

// wantNoTake asks for the cause on the line under the replace's, whole.
func wantNoTake(t *testing.T, all, replaced, cause string) {
	t.Helper()
	wantLines(t, all, "; replaced on the node: "+replaced+"\n  no published engine taken: "+cause+"\n")
}

// wantNoTakeUnsaid: where no take was possible the update names no cause.
func wantNoTakeUnsaid(t *testing.T, all string) {
	t.Helper()
	if strings.Contains(all, "engine taken") {
		t.Errorf("the update names a cause for a take that was never possible:\n%s", all)
	}
}

// staleEngines leaves the rig's file behind a node on which a teammate changed
// deep and added theirs, and which lacks this machine's mine.
func (r *enginesMoveRig) staleEngines(t *testing.T) {
	t.Helper()
	r.staleMachine(t, func(node map[string]any) {
		theirs := map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "claude-sonnet-5-5"}}}
		engines := node["engines"].(map[string]any)
		engines["deep"], engines["theirs"] = theirs, theirs
		delete(engines, "mine")
	})
}

func coderOf(engines config.Engines, name string) string { return engines[name].Crafts["coder"].Model }

// TestUpdateStaleMachineTakesTheNodesEngine: D5158 and D5178. The move rig's
// project file never merges (its loopback database is no URL a published
// document may carry), which is the machine with no merged document.
func TestUpdateStaleMachineTakesTheNodesEngine(t *testing.T) {
	t.Run("no merge", func(t *testing.T) {
		r := newEnginesMoveRig(t, enginesStaleLocalYAML)
		r.staleEngines(t)

		all := r.update(t)

		wantLines(t, all, enginesTookDeep, "added to the node: mine")
		wantNoTakeUnsaid(t, all)
		if strings.Contains(all, "replaced on the node") {
			t.Errorf("the update says it replaced an engine on the node:\n%s", all)
		}
		node, lc := convergeNode(t, r.conv), r.local(t)
		for where, engines := range map[string]config.Engines{"the node": node.Engines, "this machine's file": lc.Engines} {
			if got := coderOf(engines, "deep"); got != "claude-sonnet-5-5" {
				t.Errorf("%s runs deep's coder on %q, want the teammate's claude-sonnet-5-5:\n%s", where, got, all)
			}
			if got := coderOf(engines, "mine"); got != "claude-opus-5" {
				t.Errorf("%s runs mine's coder on %q, want this machine's claude-opus-5", where, got)
			}
		}
		if got := coderOf(node.Engines, "theirs"); got != "claude-sonnet-5-5" {
			t.Errorf("the node runs theirs's coder on %q, want it left as the teammate wrote it", got)
		}
		if lc.PolicyGeneration == "" || lc.PolicyGeneration == "an-older-generation" {
			t.Errorf("the file records the policy generation %q, want the node's", lc.PolicyGeneration)
		}

		file, was := string(readJoined(t, r.cfg)), nodeJSONOf(t, r.conv)
		again := r.update(t)
		if strings.Contains(again, "took the published one") {
			t.Errorf("a second update takes an engine again:\n%s", again)
		}
		if now := string(readJoined(t, r.cfg)); now != file {
			t.Errorf("a second update wrote this machine's file:\n%s\nwas:\n%s", now, file)
		}
		if now := nodeJSONOf(t, r.conv); now != was {
			t.Errorf("a second update wrote the node:\n%s\nwas:\n%s", now, was)
		}

		if out, errOut, err := execute(t, "engines", "set", "deep", "--craft", "coder=claude-opus-5"); err != nil {
			t.Fatalf("engines set after the update: %v\n%s", err, out+errOut)
		}
		after := r.update(t)
		if got := coderOf(convergeNode(t, r.conv).Engines, "deep"); got != "claude-opus-5" {
			t.Errorf("the node runs deep's coder on %q after engines set, want claude-opus-5:\n%s", got, after)
		}
		if strings.Contains(after, "took the published one") {
			t.Errorf("the update took the node's engine over a new edit:\n%s", after)
		}
	})

	// A plan the confirmation cuts takes nothing: a file written there, with
	// no generation recorded, would be taken again over each later edit.
	t.Run("no terminal", func(t *testing.T) {
		r := newEnginesMoveRig(t, enginesStaleLocalYAML)
		r.staleEngines(t)
		file, was := string(readJoined(t, r.cfg)), nodeJSONOf(t, r.conv)
		// After the rig, whose own updates need its terminal.
		noTerminalCron(t)

		out, errOut, _ := executeStdin(t, "", "update")
		all := out + errOut

		if strings.Contains(all, "panicked") {
			t.Fatalf("the policy stage panicked:\n%s", all)
		}
		wantLines(t, all, "a widening needs a terminal")
		if strings.Contains(all, "took the published one") {
			t.Errorf("a cut update says it took an engine:\n%s", all)
		}
		if now := string(readJoined(t, r.cfg)); now != file {
			t.Errorf("a cut update wrote this machine's file:\n%s\nwas:\n%s", now, file)
		}
		if now := nodeJSONOf(t, r.conv); now != was {
			t.Errorf("the update wrote the node:\n%s\nwas:\n%s", now, was)
		}

		// Still stale, so the update at a terminal is the one that takes.
		fakeTerminal(t)
		all = r.update(t)
		wantLines(t, all, enginesTookDeep)
		lc := r.local(t)
		if got := coderOf(lc.Engines, "deep"); got != "claude-sonnet-5-5" || lc.PolicyGeneration == "an-older-generation" {
			t.Errorf("after the update at a terminal the file runs deep's coder on %q at generation %q:\n%s", got, lc.PolicyGeneration, all)
		}
		if out, errOut, err := execute(t, "engines", "set", "deep", "--craft", "coder=claude-haiku-5-5"); err != nil {
			t.Fatalf("engines set after the take: %v\n%s", err, out+errOut)
		}
		all = r.update(t)
		for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
			if got := coderOf(engines, "deep"); got != "claude-haiku-5-5" {
				t.Errorf("%s runs deep's coder on %q after engines set, want claude-haiku-5-5:\n%s", where, got, all)
			}
		}
	})

	t.Run("an agent's session", func(t *testing.T) {
		r := newEnginesMoveRig(t, enginesStaleLocalYAML)
		r.staleEngines(t)
		file := string(readJoined(t, r.cfg))
		t.Setenv("CLAUDECODE", "1")

		out, errOut, _ := executeStdin(t, "", "update")

		if strings.Contains(out+errOut, "took the published one") {
			t.Errorf("an agent's session took the node's engine:\n%s", out+errOut)
		}
		wantNoTakeUnsaid(t, out+errOut)
		if now := string(readJoined(t, r.cfg)); now != file {
			t.Errorf("an agent's session wrote this machine's file:\n%s\nwas:\n%s", now, file)
		}
	})

	t.Run("a merge that ran", func(t *testing.T) {
		r := newEnginesTeammateRig(t)
		cfg := string(readJoined(t, r.cfg))
		if !strings.Contains(cfg, "strength: 1") {
			t.Fatalf("the rig's file does not hold b at strength 1:\n%s", cfg)
		}
		if err := localcfg.WriteConfigFile(r.cfg, []byte(strings.Replace(cfg, "strength: 1", "strength: 3", 1))); err != nil {
			t.Fatal(err)
		}
		// The project file and the node take 3; then only the node moves.
		r.staleMachine(t, func(node map[string]any) {
			node["engines"].(map[string]any)["b"].(map[string]any)["strength"] = 2
		})

		all := r.update(t)

		// The line as main prints it, with nothing under it.
		wantLines(t, all, "  engines merged with this machine's entries; replaced on the node: b\nnote: ")
		wantNoTakeUnsaid(t, all)
		if strings.Contains(all, "took the published one") {
			t.Errorf("the update took the node's engine where the project file merged:\n%s", all)
		}
		for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
			if s := engines["b"].Strength; s == nil || *s != 3 {
				t.Errorf("%s holds b at strength %v, want this machine's 3", where, s)
			}
		}
	})
}

// TestEnginesTookLineWithinTheCap: the line at a 32-character engine name.
func TestEnginesTookLineWithinTheCap(t *testing.T) {
	// The test binary's own path stands where the command's name prints.
	line := strings.Replace(enginesTookLine(strings.Repeat("n", 32)), selfCommand(), "fugaro", 1)
	if len(line) > withheldLineMax || !strings.HasSuffix(line, "`fugaro engines set`") {
		t.Errorf("the line is %d characters or lost its fix: %q", len(line), line)
	}
	if got := enginesTookLine("a\x1b[31mb"); strings.Contains(got, "\x1b") {
		t.Errorf("the line prints an unvalidated name raw: %q", got)
	}
}

// TestEnginesNoTakeLineWithinTheCap: the cause's line at a 32-character engine
// name and a long model keeps its head and its fix, and a plan that replaces
// no engine gains no line.
func TestEnginesNoTakeLineWithinTheCap(t *testing.T) {
	name := strings.Repeat("n", 32)
	replace := projectpolicy.Change{Changed: "engines merged with this machine's entries; replaced on the node: " + name}
	m := &policyMigration{changes: []projectpolicy.Change{{Changed: "workflow_images merged with this machine's entries"}, replace}}
	m.noteNoTake("engines." + name + ".crafts.coder.model: no routing entry matches `" + strings.Repeat("v", 60) + "/a\x1b[31mb`: add one with `fugaro routing` (nothing written)\nmore")
	if len(m.changes) != 3 || m.changes[1].Changed != replace.Changed {
		t.Fatalf("the cause is not the line under the replace's: %+v", m.changes)
	}
	line := m.changes[2].Changed
	if len(line) > withheldLineMax || !strings.HasPrefix(line, "no published engine taken: engines."+name+".crafts") ||
		!strings.HasSuffix(line, "...: add one with `fugaro routing`") || strings.Contains(line, "\x1b") {
		t.Errorf("the line is %d characters, or lost its engine or its fix, or prints a raw byte: %q", len(line), line)
	}

	none := &policyMigration{changes: []projectpolicy.Change{{Changed: "engines merged with this machine's entries; added to the node: mine"}}}
	none.noteNoTake("a pool is held")
	if len(none.changes) != 1 {
		t.Errorf("a plan that replaces no engine names a cause: %+v", none.changes)
	}
}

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

func staleCoder(model, effort string) map[string]any {
	c := map[string]any{"model": model}
	if effort != "" {
		c["effort"] = effort
	}
	return map[string]any{"crafts": map[string]any{"coder": c}}
}

// TestUpdateStaleMachineTakesAnEngineThisFileLoads: a taken engine is judged
// before the apply, so the file the update writes is one the loader reads.
func TestUpdateStaleMachineTakesAnEngineThisFileLoads(t *testing.T) {
	const deep = "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n"
	// twice runs update two times; the second must write neither side.
	twice := func(t *testing.T, r *enginesMoveRig) string {
		t.Helper()
		all := r.update(t)
		file, was := string(readJoined(t, r.cfg)), nodeJSONOf(t, r.conv)
		again := r.update(t)
		if strings.Contains(again, "took the published one") {
			t.Errorf("a second update takes an engine again:\n%s", again)
		}
		if now := string(readJoined(t, r.cfg)); now != file {
			t.Errorf("a second update wrote this machine's file:\n%s\nwas:\n%s", now, file)
		}
		if now := nodeJSONOf(t, r.conv); now != was {
			t.Errorf("a second update wrote the node:\n%s\nwas:\n%s", now, was)
		}
		return all
	}

	t.Run("its parent comes with it", func(t *testing.T) {
		r := newEnginesMoveRig(t, deep)
		r.staleMachine(t, func(node map[string]any) {
			node["engines"] = map[string]any{"base": staleCoder("claude-sonnet-5-5", ""), "deep": map[string]any{"extends": "base"}}
		})

		all := twice(t, r)

		wantLines(t, all, enginesTookDeep, strings.Replace(enginesTookDeep, "deep", "base", 1))
		for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
			if engines["deep"].Extends != "base" || coderOf(engines, "base") != "claude-sonnet-5-5" {
				t.Errorf("%s holds %s, want deep extending the teammate's base", where, jsonText(engines))
			}
		}
	})

	t.Run("without an effort this machine's provider refuses", func(t *testing.T) {
		r := newEnginesMoveRig(t, deep)
		r.staleMachine(t, func(node map[string]any) {
			node["engines"] = map[string]any{"deep": staleCoder("deepseek/model-a", "high")}
		})

		all := twice(t, r)

		wantLines(t, all, enginesTookDeep)
		if c := r.local(t).Engines["deep"].Crafts["coder"]; c.Model != "deepseek/model-a" || c.Effort != "" {
			t.Errorf("this machine's file holds deep's coder as %+v, want the node's model and no effort", c)
		}
		if c := convergeNode(t, r.conv).Engines["deep"].Crafts["coder"]; c.Model != "deepseek/model-a" || c.Effort != "high" {
			t.Errorf("the node holds deep's coder as %+v, want it left at the teammate's effort", c)
		}
	})

	// The node's deep runs a model its own routing table does not route, so
	// the publish's check refuses the catalog a take would leave.
	for name, nodeHasMine := range map[string]bool{"an unrouted engine is not taken": false, "nor where nothing else is published": true} {
		t.Run(name, func(t *testing.T) {
			r := newEnginesMoveRig(t, enginesStaleLocalYAML)
			// Only the engine's model moves on the node the rig published.
			r.staleMachine(t, func(node map[string]any) {
				engines := node["engines"].(map[string]any)
				engines["deep"] = staleCoder("vendor/model-x", "")
				if !nodeHasMine {
					delete(engines, "mine")
				}
			})

			all := twice(t, r)

			wantNoTake(t, all, "deep", "engines.deep.crafts.coder.model: no routing entry matches `vendor/model-x`: add one with `fugaro routing`")
			if strings.Contains(all, "took the published one") {
				t.Errorf("the update took an engine the node cannot be published with:\n%s", all)
			}
			for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
				if coderOf(engines, "deep") != "claude-opus-5" || coderOf(engines, "mine") != "claude-opus-5" {
					t.Errorf("%s holds %s, want this machine's routed deep and mine:\n%s", where, jsonText(engines), all)
				}
			}
		})
	}

	// The loader refuses a listed model no OpenRouter provider of this file
	// serves, so the file could not be written with the node's deep.
	t.Run("a model list this file's providers do not serve is not taken", func(t *testing.T) {
		r := newEnginesMoveRig(t, deep)
		r.staleMachine(t, func(node map[string]any) {
			node["engines"].(map[string]any)["deep"] = map[string]any{"crafts": map[string]any{"coder": map[string]any{
				"model": "deepseek/model-a", "models": []string{"deepseek/model-a", "claude-opus-5"}}}}
		})

		all := twice(t, r)

		wantNoTake(t, all, "deep", "local config: engines.deep.crafts.coder.models[1]: no OpenRouter provider serves it: add it or drop it")
		if strings.Contains(all, "took the published one") {
			t.Errorf("the update took an engine this file cannot load:\n%s", all)
		}
		for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
			if c := engines["deep"].Crafts["coder"]; c.Model != "claude-opus-5" || len(c.Models) != 0 {
				t.Errorf("%s holds deep's coder as %+v, want this machine's claude-opus-5:\n%s", where, c, all)
			}
		}
	})

	t.Run("a tie the node holds is not taken", func(t *testing.T) {
		r := newEnginesMoveRig(t, "\nengines:\n  a:\n    strength: 1\n    crafts:\n      coder: {model: claude-opus-5}\n"+
			"  c:\n    strength: 2\n    crafts:\n      coder: {model: claude-opus-5}\n")
		r.staleMachine(t, func(node map[string]any) {
			tied := staleCoder("claude-opus-5", "")
			tied["strength"] = 3
			node["engines"] = map[string]any{"a": tied, "c": tied}
		})
		file := string(readJoined(t, r.cfg))

		all := twice(t, r)

		wantNoTake(t, all, "a, c", "local config: engines.c.strength: engines a and c share strength 3: give one another strength")
		if strings.Contains(all, "took the published one") {
			t.Errorf("the update took a tie this file cannot load:\n%s", all)
		}
		lc := r.local(t)
		if lc.Engines["a"].Strength == nil || *lc.Engines["a"].Strength != 1 || *lc.Engines["c"].Strength != 2 {
			t.Errorf("this machine's engines changed: %s\nthe file was:\n%s", jsonText(lc.Engines), file)
		}
		if got := jsonText(convergeNode(t, r.conv).Engines); got != jsonText(lc.Engines) {
			t.Errorf("the node holds %s, want this machine's %s", got, jsonText(lc.Engines))
		}
	})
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

// TestUpdateStaleMachineWithAHeldPoolKeepsItsOwnEngine: a held empty pool
// leaves the file behind the node on every update, so a take there would put
// the node's engine over each `engines set` the owner makes.
func TestUpdateStaleMachineWithAHeldPoolKeepsItsOwnEngine(t *testing.T) {
	r := newEnginesMoveRig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n"+
		"credentials:\n  - name: a\n    type: claude-oauth\npools:\n  - name: team\n    owner: o@example.com\n    members: [a]\n")
	// The node's pool is this file's own publish; then the file empties it.
	r.staleMachine(t, func(map[string]any) {})
	lc := r.local(t)
	if len(lc.Pools) != 1 || len(convergeNode(t, r.conv).CraftPools) != 1 {
		t.Fatalf("the rig published no pool: file %s", jsonText(lc.Pools))
	}
	lc.Pools[0].Members = nil
	data, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, data); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := execute(t, "engines", "set", "deep", "--craft", "coder=claude-sonnet-5-5"); err != nil {
		t.Fatalf("engines set: %v\n%s", err, out+errOut)
	}

	all := r.update(t)

	wantNoTake(t, all, "deep", "a pool is held")
	if strings.Contains(all, "took the published one") {
		t.Errorf("the update took the node's engine over the owner's edit:\n%s", all)
	}
	if r.local(t).PolicyGeneration != "an-older-generation" {
		t.Fatalf("the file records %q, so it is not the machine a held pool keeps behind:\n%s", r.local(t).PolicyGeneration, all)
	}
	for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
		if got := coderOf(engines, "deep"); got != "claude-sonnet-5-5" {
			t.Errorf("%s runs deep's coder on %q, want the owner's claude-sonnet-5-5:\n%s", where, got, all)
		}
	}
}

// TestUpdateStaleMachineTakesNoEngineWhileGradesWait: the grades' engines are
// chosen from this file's engines before a take, and the publish that carries
// them writes the whole catalog, so a take beside it would be undone.
func TestUpdateStaleMachineTakesNoEngineWhileGradesWait(t *testing.T) {
	r := newEnginesMoveRig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n")
	r.staleMachine(t, func(node map[string]any) {
		node["engines"].(map[string]any)["deep"] = staleCoder("claude-sonnet-5-5", "")
		delete(node, "repo_images")
		node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"acme/app": "universal"})
	})
	r.appendLocal(t, imageMapConfigYAML+"model_grades:\n  strong: {model: claude-opus-5}\n")

	all := r.update(t)

	wantNoTake(t, all, "deep", "grades wait to migrate")
	if strings.Contains(all, "took the published one") {
		t.Errorf("the update took an engine beside the grades' publish:\n%s", all)
	}
	node, lc := convergeNode(t, r.conv).Engines, r.local(t).Engines
	if coderOf(node, "deep") != coderOf(lc, "deep") || len(node) < 2 {
		t.Errorf("the node holds %s and this machine's file %s, want one deep and the grade's engine:\n%s", jsonText(node), jsonText(lc), all)
	}
	file, was := string(readJoined(t, r.cfg)), nodeJSONOf(t, r.conv)
	r.update(t)
	if now := string(readJoined(t, r.cfg)); now != file {
		t.Errorf("a second update wrote this machine's file:\n%s\nwas:\n%s", now, file)
	}
	if now := nodeJSONOf(t, r.conv); now != was {
		t.Errorf("a second update wrote the node:\n%s\nwas:\n%s", now, was)
	}
}

// TestUpdateRefusedCallerRecordsNoGenerationOverATake: a caller the roles
// refuse writes the release's migration and takes nothing. Were the node's
// generation recorded too, the file would stop being behind with its own deep
// in it, and an admin's next update would publish that over the teammate's.
func TestUpdateRefusedCallerRecordsNoGenerationOverATake(t *testing.T) {
	f := newProjectFixture(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\npolicy_generation: an-older-generation\n")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"engines": map[string]any{"deep": staleCoder("claude-sonnet-5-5", "")}}))
	local := func() *localcfg.Config {
		t.Helper()
		lc, err := localcfg.Load(f.path)
		if err != nil {
			t.Fatal(err)
		}
		return lc
	}
	h := policyGateRig(t, f, policyGateOperator)
	h.s.noMerge = true

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a refused caller failed the stage: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, so the refused caller's plan wrote no migration:\n%s", got, out)
	}
	lc := local()
	if strings.Contains(out, "took the published one") || coderOf(lc.Engines, "deep") != "claude-opus-5" {
		t.Errorf("a refused caller's file took the node's engine (deep on %q):\n%s", coderOf(lc.Engines, "deep"), out)
	}
	if lc.PolicyGeneration != "an-older-generation" {
		t.Errorf("a refused caller's file records the generation %q, want it left behind", lc.PolicyGeneration)
	}

	userPairAs(t, policyGateAdmin)
	admin := newMigrationRig(t, f, &initOptions{})
	admin.s.noMerge = true
	out, err = admin.apply(t, true)
	if err != nil {
		t.Fatalf("the admin's update: %v\n%s", err, out)
	}
	for where, engines := range map[string]config.Engines{"the node": publishedPolicy(t, f).Engines, "this machine's file": local().Engines} {
		if got := coderOf(engines, "deep"); got != "claude-sonnet-5-5" {
			t.Errorf("after the admin's update %s runs deep's coder on %q, want the teammate's claude-sonnet-5-5:\n%s", where, got, out)
		}
	}
	// The fixture's own accounts keep its plan open, so only the engine is asked.
	again := newMigrationRig(t, f, &initOptions{})
	again.s.noMerge = true
	out, err = again.apply(t, true)
	if err != nil {
		t.Fatalf("a further update: %v\n%s", err, out)
	}
	if strings.Contains(out, "took the published one") || strings.Contains(out, "replaced on the node") ||
		coderOf(publishedPolicy(t, f).Engines, "deep") != "claude-sonnet-5-5" || coderOf(local().Engines, "deep") != "claude-sonnet-5-5" {
		t.Errorf("a further update moved deep again:\n%s", out)
	}
}

// TestUpdateStaleMachineTakesNoEngineARefusedReseedLeaves: a member the
// re-seed leaves to the hand (base_branch, which the node dropped) beside a
// differing engine. Nothing records the generation, so a take would be made
// again on every update, over each `engines set`.
func TestUpdateStaleMachineTakesNoEngineARefusedReseedLeaves(t *testing.T) {
	rig := func(t *testing.T) *enginesMoveRig {
		r := newEnginesMoveRig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\nbase_branch: develop\n")
		r.staleMachine(t, func(node map[string]any) {
			delete(node, "base_branch")
			node["engines"].(map[string]any)["deep"] = map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "claude-sonnet-5-5"}}}
		})
		return r
	}

	t.Run("at a terminal", func(t *testing.T) {
		r := rig(t)
		for _, want := range []string{"claude-opus-5", "claude-haiku-5-5"} {
			out, errOut, err := executeStdin(t, "aurora\n", "update")
			if err == nil || !strings.Contains(err.Error(), "base_branch cannot be re-seeded") {
				t.Fatalf("update: %v, want the re-seed's refusal\n%s", err, out+errOut)
			}
			// The refusal above is the cause: no replace prints to carry another.
			wantNoTakeUnsaid(t, out+errOut)
			if strings.Contains(out+errOut, "took the published one") {
				t.Errorf("a refused update took the node's engine:\n%s", out+errOut)
			}
			if got := coderOf(r.local(t).Engines, "deep"); got != want {
				t.Errorf("after a refused update the file runs deep's coder on %q, want its own %s", got, want)
			}
			if out, errOut, err := execute(t, "engines", "set", "deep", "--craft", "coder=claude-haiku-5-5"); err != nil {
				t.Fatalf("engines set: %v\n%s", err, out+errOut)
			}
		}
	})

	t.Run("no terminal", func(t *testing.T) {
		r := rig(t)
		noTerminalCron(t)
		file := string(readJoined(t, r.cfg))

		out, errOut, err := executeStdin(t, "", "update")

		all := out + errOut
		wantLines(t, all, "a widening needs a terminal")
		wantNoTakeUnsaid(t, all)
		if strings.Contains(all, "took the published one") || strings.Contains(all, "cannot be re-seeded") {
			t.Errorf("the cut update took an engine or stopped at the re-seed (%v):\n%s", err, all)
		}
		if now := string(readJoined(t, r.cfg)); now != file {
			t.Errorf("the cut update wrote this machine's file:\n%s\nwas:\n%s", now, file)
		}
	})
}

// TestUpdateStaleMachineTakesNoEngineUnderJSON: a typed --json refuses the
// confirmation a take's re-seed asks, so with a take every such update stopped
// at the policy stage. Without one the replace is a widening and the plan is cut.
func TestUpdateStaleMachineTakesNoEngineUnderJSON(t *testing.T) {
	r := newEnginesMoveRig(t, "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n")
	r.staleMachine(t, func(node map[string]any) {
		node["engines"].(map[string]any)["deep"] = staleCoder("claude-sonnet-5-5", "")
		node["budget"].(map[string]any)["per_run_usd"] = 3
	})
	noTerminalCron(t)
	file := string(readJoined(t, r.cfg))

	out, errOut, err := executeStdin(t, "", "update", "--json")

	all := out + errOut
	if !strings.Contains(all, "a widening needs a terminal") {
		t.Errorf("the update does not cut the plan (%v):\n%s", err, all)
	}
	wantNoTakeUnsaid(t, all)
	if strings.Contains(all, "needs a real terminal") || strings.Contains(all, "took the published one") {
		t.Errorf("the update stopped at a confirmation or took an engine (%v):\n%s", err, all)
	}
	if now := string(readJoined(t, r.cfg)); now != file {
		t.Errorf("the cut update wrote this machine's file:\n%s\nwas:\n%s", now, file)
	}
}

// TestUpdateTakesNoEngineWhenTheNodeWriteFails: the file is written after the
// node, so a write that loses to another publish leaves the file as it was and
// still behind, and the next update takes.
func TestUpdateTakesNoEngineWhenTheNodeWriteFails(t *testing.T) {
	fakeTerminal(t)
	f := newProjectFixture(t, "engines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\npolicy_generation: an-older-generation\n")
	node := func(model string) map[string]any {
		return v3Node(map[string]any{"engines": map[string]any{"deep": staleCoder(model, "")}})
	}
	f.db.Set(projectpolicy.PathShared(), node("claude-sonnet-5-5"))
	h := newMigrationRig(t, f, &initOptions{})
	h.s.noMerge = true
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	if len(h.s.m.tookEngines) == 0 {
		t.Fatal("the plan carries no take")
	}
	file := string(readJoined(t, f.path))
	f.db.Set(projectpolicy.PathShared(), node("claude-haiku-5-5"))

	out, err := h.apply(t, true)

	if err == nil || !strings.Contains(err.Error(), "changed since this") {
		t.Fatalf("the write over a node that moved: %v\n%s", err, out)
	}
	if strings.Contains(out, "took the published one") {
		t.Errorf("a failed node write took an engine:\n%s", out)
	}
	if now := string(readJoined(t, f.path)); now != file {
		t.Errorf("a failed node write left this machine's file changed:\n%s\nwas:\n%s", now, file)
	}

	again := newMigrationRig(t, f, &initOptions{})
	again.s.noMerge = true
	if out, err = again.apply(t, true); err != nil {
		t.Fatalf("the next update: %v\n%s", err, out)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := coderOf(lc.Engines, "deep"); got != "claude-haiku-5-5" || lc.PolicyGeneration == "an-older-generation" {
		t.Errorf("after the next update the file runs deep's coder on %q at generation %q, want the node's claude-haiku-5-5 and its generation:\n%s", got, lc.PolicyGeneration, out)
	}
}
