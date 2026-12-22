package config

import (
	"strings"
	"testing"
)

// A repository's agent.levels.lN.effort decides nothing: it is dropped with one
// short note on every branch, never refused, which would end the default
// branch's runs.
func TestRepoLevelEffortIgnoredNotRefused(t *testing.T) {
	doc := []byte(liftFileHead + "agent: {levels: {l2: {effort: high}, l3: {effort: low, focus: auth}}}\n" + liftFileWorkflows)
	layer := mustLayer(t, liftLayerHead+"defaults: {agent: {levels: {l1: {effort: max}}}}\n")
	for name, run := range map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){"Resolve": Resolve, "ResolveDefaultBranch": ResolveDefaultBranch} {
		t.Run(name, func(t *testing.T) {
			cfg, res, ps := run(doc, layer)
			if len(ps) > 0 {
				t.Fatalf("a level effort is refused: %v", ps)
			}
			for _, l := range []*LevelSetting{cfg.Agent.Levels.L2, cfg.Agent.Levels.L3} {
				if l != nil && l.Effort != "" {
					t.Errorf("a run carries level effort %q", l.Effort)
				}
			}
			got := map[string]string{}
			for _, n := range res.IgnoredKeys {
				got[n.Path] = n.Why
				if len(n.Why) > 140 || !strings.Contains(n.Why, "local config") {
					t.Errorf("note %q", n.Why)
				}
			}
			if len(got) != 2 || !strings.Contains(got["agent.levels.l2.effort"], "rigor mode") || strings.Contains(got["agent.levels.l3.effort"], "rigor mode") {
				t.Errorf("notes = %v", got)
			}
		})
	}
}

// A level whose block holds only an effort says nothing: it follows the mode.
func TestEffortOnlyLevelFollowsMode(t *testing.T) {
	if writesLevel(&LevelSetting{Effort: "high"}) {
		t.Error("an effort-only block counts as a level setting")
	}
	if writesAKey(map[string]any{"effort": "high"}) {
		t.Error("an effort-only block turns an inherited none back on")
	}
}
