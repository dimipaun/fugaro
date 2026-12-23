package config

import (
	"slices"
	"strings"
	"testing"
)

func TestRepoCraftMaxOutputIsIgnored(t *testing.T) {
	doc := []byte(liftFileHead + "agent: {crafts: {coder: {max_output_tokens: 1000}}}\n" + liftFileWorkflows)
	for name, run := range map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){"Resolve": Resolve, "ResolveDefaultBranch": ResolveDefaultBranch} {
		t.Run(name, func(t *testing.T) {
			cfg, res, ps := run(doc, mustLayer(t, liftLayerHead))
			if len(ps) > 0 {
				t.Fatalf("the key is refused: %v", ps)
			}
			if got := cfg.Agent.Crafts.Coder.MaxOutputTokens; got != 0 {
				t.Errorf("a run carries %d", got)
			}
			wantMaxOutputNotes(t, res, "agent.crafts.coder.max_output_tokens")
		})
	}
}

func TestLayerCraftMaxOutputIsIgnored(t *testing.T) {
	layer := mustLayer(t, liftLayerHead+"defaults: {agent: {crafts: {review: {max_output_tokens: 999999}}}}\n")
	if got := layer.Defaults.Agent.Crafts.Review.MaxOutputTokens; got != 0 {
		t.Errorf("the parsed layer keeps %d", got)
	}
	cfg, res, ps := Resolve([]byte(liftFileHead+liftFileWorkflows), layer)
	if len(ps) > 0 || cfg.Agent.Crafts.Review.MaxOutputTokens != 0 {
		t.Fatalf("ps %v, value %d", ps, cfg.Agent.Crafts.Review.MaxOutputTokens)
	}
	wantMaxOutputNotes(t, res, "defaults.agent.crafts.review.max_output_tokens")
}

func TestLayerEngineCraftMaxOutputIsIgnored(t *testing.T) {
	layer := mustLayer(t, liftLayerHead+"defaults: {engines: {e: {crafts: {coder: {model: claude-opus-5-5, max_output_tokens: 1}, review: {max_output_tokens: 2}, merge-judge: {effort: low, max_output_tokens: 3}}}}}\n")
	crafts := layer.Defaults.Engines["e"].Crafts
	if len(crafts) != 1 || crafts["coder"].MaxOutputTokens != 0 {
		t.Errorf("the parsed layer keeps %+v", crafts)
	}
	_, res, ps := Resolve([]byte(liftFileHead+liftFileWorkflows), layer)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	wantMaxOutputNotes(t, res, "defaults.engines.e.crafts.coder.max_output_tokens",
		"defaults.engines.e.crafts.merge-judge.max_output_tokens", "defaults.engines.e.crafts.review.max_output_tokens")
}

func wantMaxOutputNotes(t *testing.T, res *Resolution, want ...string) {
	t.Helper()
	var got []string
	for _, n := range res.IgnoredKeys {
		if strings.HasSuffix(n.Path, ".max_output_tokens") {
			got = append(got, n.Path)
			if len(n.Why) > 140 || !strings.Contains(n.Why, "in the local config") {
				t.Errorf("note %q", n.Why)
			}
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("notes = %v, want %v", got, want)
	}
}
