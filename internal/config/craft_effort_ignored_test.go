package config

import (
	"slices"
	"strings"
	"testing"
)

// A craft's effort is the local config's alone (D4643): a layer's or a
// repository's is dropped with one note naming the local key, on every branch,
// and never refused.
func TestLayerAndRepoCraftEffortIgnored(t *testing.T) {
	withEffort := []byte(liftFileHead + "agent: {crafts: {coder: {effort: low}}}\n" + liftFileWorkflows)
	layer := mustLayer(t, liftLayerHead+"defaults: {agent: {crafts: {review: {effort: high}}}, engines: {e: {crafts: {coder: {model: claude-opus-5-5, effort: max}}}}}\n")
	if got := layer.Defaults.Agent.Crafts.Review.Effort; got != "" {
		t.Errorf("the parsed layer keeps effort %q", got)
	}
	if got := layer.Defaults.Engines["e"].Crafts["coder"].Effort; got != "" {
		t.Errorf("the parsed layer keeps an engine effort %q", got)
	}
	for name, run := range map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){"Resolve": Resolve, "ResolveDefaultBranch": ResolveDefaultBranch} {
		t.Run(name, func(t *testing.T) {
			cfg, res, ps := run(withEffort, layer)
			if len(ps) > 0 {
				t.Fatalf("an effort is refused: %v", ps)
			}
			if got := cfg.Agent.Crafts.Coder.Effort + cfg.Agent.Crafts.Review.Effort; got != "" {
				t.Errorf("a run carries effort %q", got)
			}
			var paths []string
			for _, n := range res.IgnoredKeys {
				paths = append(paths, n.Path)
				if len(n.Why) > 140 || !strings.Contains(n.Why, "in the local config") {
					t.Errorf("note %q", n.Why)
				}
			}
			want := []string{"agent.crafts.coder.effort", "defaults.agent.crafts.review.effort", "defaults.engines.e.crafts.coder.effort"}
			slices.Sort(paths)
			if !slices.Equal(paths, want) {
				t.Errorf("notes = %v, want %v", paths, want)
			}
		})
	}
}

func TestLiftedKeysNameNoEffort(t *testing.T) {
	for _, k := range LiftedKeys {
		if strings.HasSuffix(k.Key, ".effort") && strings.HasPrefix(k.Key, "agent.crafts.") {
			t.Errorf("%s is lifted", k.Key)
		}
	}
	for _, r := range Scopes {
		if strings.HasPrefix(r.Key, "agent.crafts.") && strings.HasSuffix(r.Key, ".effort") {
			t.Errorf("%s has a scope row", r.Key)
		}
	}
}
