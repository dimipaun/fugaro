package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The engines catalog (docs/engines/spec.md, D4120) and the project's pick of
// one (D4124) are the local config's keys (D5090, internal/localcfg's own
// test). What is pinned here is the node's spelling of the pick and that the
// project layer, which carried both from 0.44.0 to 0.48.0, drops them.

const enginesHead = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"

// TestEngineReposEscapeTheirKeysOnTheNode: engine.repos reaches the
// published node with every repository name escaped for an RTDB key, and reads
// back as the name a person wrote. A repository name carries a "/", which RTDB
// refuses in a key — it rejects the write of the whole node with a 400 and
// stores nothing — so a project that picks an engine for one repository could
// otherwise not publish its catalog at all.
func TestEngineReposEscapeTheirKeysOnTheNode(t *testing.T) {
	pick := LayerEngine{Repos: EngineRepos{"acme/app": "large", "a.b#c": "small"}}
	raw, err := json.Marshal(pick)
	if err != nil {
		t.Fatal(err)
	}
	// The escaped keys are the literal budget.Key (internal/budget/model.go)
	// produces, and projectpolicy's escKey with it: internal/cli's
	// TestPublishEnginesCarriesThem pins the three copies equal, which is what
	// keeps a repository one spelling across the node, the paths and the rules.
	var wire map[string]map[string]string
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"acme%2Fapp": "large", "a%2Eb%23c": "small"}
	if !reflect.DeepEqual(wire["repos"], want) {
		t.Errorf("the node's repos member = %v, want %v: a key RTDB accepts", wire["repos"], want)
	}
	var back LayerEngine
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Repos, pick.Repos) {
		t.Errorf("the node read back as %v, want %v", back.Repos, pick.Repos)
	}
	// A node written by hand with the name as a person spells it is read as
	// that, and a project that picks no repository writes no member.
	var hand LayerEngine
	if err := json.Unmarshal([]byte(`{"repos":{"acme/app":"large"}}`), &hand); err != nil {
		t.Fatal(err)
	}
	if got := hand.Repos["acme/app"]; got != "large" {
		t.Errorf("a hand-written node read %q for acme/app, want large", got)
	}
	if b, err := json.Marshal(LayerEngine{}); err != nil || strings.Contains(string(b), "repos") {
		t.Errorf("an empty pick marshalled to %s (%v), want no repos member", b, err)
	}
	// A key that is not one this package wrote is reported rather than read as
	// the bytes it holds: the reader would otherwise silently miss the
	// repository the operator picked an engine for.
	var bad LayerEngine
	if err := json.Unmarshal([]byte(`{"repos":{"acme%2":"large"}}`), &bad); err == nil {
		t.Error("a key ending in a truncated escape was read, want the error")
	}
}

// TestLayerDropsRetiredEngineBlocks: an engine's one home is the local config
// (D5090), so the repos file's two blocks are cut before the decode with one
// note each (D5097), and a block that breaks a catalog rule refuses nothing —
// a file 0.44.0 to 0.48.0 wrote still loads.
func TestLayerDropsRetiredEngineBlocks(t *testing.T) {
	for name, body := range map[string]string{
		"valid": "  engines:\n    fast:\n      crafts: {coder: {model: vendor/model-a, effort: high}}\n" +
			"  engine:\n    default: fast\n",
		"broken": "  engines:\n    Bad Name:\n      extends: nobody\n      crafts: {wizard: {model: vendor/model-a, access: main}}\n" +
			"  engine:\n    default: missing\n    unknown_key: [1]\n",
		"not a mapping": "  engines: 7\n  engine: [a]\n",
		"null":          "  engines:\n  engine: ~\n",
		"flow":          "  engines: {fast: {crafts: {coder: {model: vendor/model-a}}}}\n  engine: {default: fast}\n",
		"alone":         "alone",
	} {
		t.Run(name, func(t *testing.T) {
			text, rigor := enginesHead+"defaults:\n  rigor:\n    default: pro\n"+body, "pro"
			if body == "alone" {
				text, rigor = enginesHead+"defaults:\n  engines: {}\n  engine:\n    default: fast\n", ""
			}
			l, ps := ParseProjectRepos([]byte(text+"default_template: p\ntemplates:\n  p:\n    description: after the blocks\n"), testAnchor)
			if len(ps) > 0 {
				t.Fatalf("the layer is refused for a retired block: %v", ps)
			}
			if string(l.Defaults.Rigor.Default) != rigor || l.Templates["p"].Description != "after the blocks" {
				t.Errorf("rigor %q, templates %+v: the rest of the file is not read", l.Defaults.Rigor.Default, l.Templates)
			}
			_, res, ps := Resolve([]byte(liftFileHead+liftFileWorkflows), l)
			if len(ps) > 0 {
				t.Fatalf("Resolve: %v", ps)
			}
			var got []string
			for _, n := range res.IgnoredKeys {
				got = append(got, n.Path+" | "+n.Why)
				if len(n.Why) > 140 {
					t.Errorf("note over 140 characters: %q", n.Why)
				}
			}
			want := []string{
				"defaults.engines | defaults.engines is ignored: define engines with `fugaro engines set`",
				"defaults.engine | defaults.engine is ignored: pick an engine with `fugaro engines use`",
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("notes = %q, want %q", got, want)
			}
		})
	}
}

// TestLayerDropsRetiredEngineBlocksAsWritten: cutting the blocks leaves the
// rest of the file's values as written. yaml re-emits a folded scalar with a
// more-indented line as another value, and a template command that read differently with the
// blocks than without is an executable change nobody made, which stops
// `fugaro update`.
func TestLayerDropsRetiredEngineBlocksAsWritten(t *testing.T) {
	const templates = "default_template: p\ntemplates:\n  p:\n    commands:\n      build: >\n        mvn install\n          -DskipTests\n      test: mvn test\n"
	const blocks = "defaults:\n  engines:\n    fast:\n      crafts: {coder: {model: vendor/model-a}}\n  engine:\n    default: fast\n"
	with, without := mustLayer(t, enginesHead+blocks+templates), mustLayer(t, enginesHead+templates)
	if got, want := with.Templates["p"].Commands.Build, without.Templates["p"].Commands.Build; got != want {
		t.Errorf("build = %q with the retired blocks, %q without", got, want)
	}
	if !reflect.DeepEqual(with.Templates, without.Templates) {
		t.Errorf("templates = %+v with the retired blocks, %+v without", with.Templates, without.Templates)
	}
}

// TestLayerDropsRetiredEngineBlocksReadBack: a splice that reports no error can
// still leave a block's tail behind (a trailing comment, the end of a wrapped
// quoted scalar), which the sibling above then swallows. The cut is read back,
// so each file parses to the layer the same file without the blocks does.
func TestLayerDropsRetiredEngineBlocksReadBack(t *testing.T) {
	const tail = "default_template: p\ntemplates:\n  p:\n    description: after\n"
	focus := func(style string) string {
		return "defaults:\n  agent:\n    levels:\n      l3:\n        focus: " + style + "\n          races and money\n"
	}
	const comment = "  engines:\n    large:\n      crafts:\n        coder:\n          model: vendor/model-a\n          # swap after the trial\n"
	const wrapped = "  engines: {fast: {extends: base, description: \"cheap\n                    pair\"}}\n"
	for name, tc := range map[string]struct{ with, without string }{
		"a trailing comment under a literal": {focus("|-") + comment, focus("|-")},
		"a trailing comment under a folded":  {focus(">-") + comment, focus(">-")},
		"a wrapped quoted scalar":            {"defaults:\n  rigor:\n    default: pro\n" + wrapped, "defaults:\n  rigor:\n    default: pro\n"},
		"a wrapped quoted scalar, alone":     {"defaults:\n" + wrapped, "defaults: {}\n"},
		// The tail the splice leaves is live YAML yaml.v3 panics on when it is
		// decoded into `any`: a merge of a mapping with a list key.
		"a residue that cannot be decoded": {"defaults:\n  engines: {fast: {description: \"cheap\n      1: x\n      <<: {[a]: b}\n      c: d\"}}\n", "defaults: {}\n"},
		// The first cut's residue merges a second `engine` that only becomes
		// live once the stated one is cut.
		"a residue the second cut would meet": {"defaults:\n  engines: {fast: {description: \"cheap\n  <<: {engine: {1: x, <<: {[a]: b}}}\n  # \"}}\n  engine: {default: fast}\n", "defaults: {}\n"},
		// The splice path itself: the list item below is one the re-render
		// cannot write back, so only spliced bytes parse.
		"a file only the splice can keep": {"preflight:\n  - |1\n     echo hi\ndefaults:\n  rigor:\n    default: pro\n  engines:\n    fast:\n      crafts: {coder: {model: vendor/model-a}}\n  engine:\n    default: fast\n", "preflight:\n  - |1\n     echo hi\ndefaults:\n  rigor:\n    default: pro\n"},
	} {
		t.Run(name, func(t *testing.T) {
			with, ps := ParseProjectRepos([]byte(enginesHead+tc.with+tail), testAnchor)
			if len(ps) > 0 {
				t.Fatalf("the layer is refused for a retired block: %v", ps)
			}
			without := mustLayer(t, enginesHead+tc.without+tail)
			if !reflect.DeepEqual(with.Defaults, without.Defaults) {
				t.Errorf("defaults = %+v with the block, %+v without", with.Defaults, without.Defaults)
			}
			if !reflect.DeepEqual(with.Templates, without.Templates) {
				t.Errorf("templates = %+v with the block, %+v without", with.Templates, without.Templates)
			}
			// A leaf of the tree is a node carrying its own line, so the two
			// are compared as the text they marshal to.
			got, _ := yaml.Marshal(with.tree)
			want, _ := yaml.Marshal(without.tree)
			if string(got) != string(want) {
				t.Errorf("tree =\n%s\nwith the block, want\n%s", got, want)
			}
		})
	}
}
