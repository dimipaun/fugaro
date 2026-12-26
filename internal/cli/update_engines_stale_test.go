package cli

//fugaro:labels project,update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
)

const enginesStaleLocalYAML = "\nengines:\n  deep:\n    crafts:\n      coder: {model: claude-opus-5}\n  mine:\n    crafts:\n      coder: {model: claude-opus-5}\n"

const enginesTookDeep = "engine deep: took the published one; change it with `fugaro engines set`"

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

	t.Run("an agent's session", func(t *testing.T) {
		r := newEnginesMoveRig(t, enginesStaleLocalYAML)
		r.staleEngines(t)
		file := string(readJoined(t, r.cfg))
		t.Setenv("CLAUDECODE", "1")

		out, errOut, _ := executeStdin(t, "", "update")

		if strings.Contains(out+errOut, "took the published one") {
			t.Errorf("an agent's session took the node's engine:\n%s", out+errOut)
		}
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

		wantLines(t, all, "replaced on the node: b")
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
