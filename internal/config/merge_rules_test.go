package config

import (
	"strings"
	"testing"
)

// A file written for 0.54.0 or before still loads, as if the block were not there.
func TestRetiredMergeBlockIsIgnored(t *testing.T) {
	resolvers := map[string]func([]byte, *ProjectRepos) (*Config, *Resolution, []Problem){
		"any ref": Resolve, "default branch": ResolveDefaultBranch,
	}
	for name, resolve := range resolvers {
		_, want, ps := resolve([]byte(minimalYAML), nil)
		if len(ps) > 0 {
			t.Fatal(ps)
		}
		for _, block := range []string{"merge:\n  rules: [Docs may merge.]\n  tests: run\n  method: squash\n", "merge:\n  method: ff\n  other: 1\n", "merge:\n"} {
			_, res, ps := resolve([]byte(minimalYAML+block), nil)
			if len(ps) > 0 {
				t.Errorf("%s: %q refused: %v", name, block, ps)
				continue
			}
			if res.ConfigSHA256 != want.ConfigSHA256 {
				t.Errorf("%s: %q changed the config", name, block)
			}
			if len(res.IgnoredKeys) != 1 || res.IgnoredKeys[0].Path != "merge" || !strings.Contains(res.IgnoredKeys[0].Why, "landing_policy") {
				t.Errorf("%s: %q: notes = %+v", name, block, res.IgnoredKeys)
			}
		}
		if _, _, ps := resolve([]byte(minimalYAML+"merge: {}\nmerges: {}\n"), nil); len(ps) == 0 {
			t.Errorf("%s: an unknown key beside it was not refused", name)
		}
	}
	// The project layer's arm decodes the merged tree.
	l, ps := ParseProjectRepos([]byte("version: 1\nproject: aurora\ngcp_project: aurora-fugaro\n"), ReposAnchor{Project: "aurora", GCPProject: "aurora-fugaro"})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if _, res, ps := Resolve([]byte(minimalYAML+"gcp_project: aurora-fugaro\nmerge:\n  tests: run\n"), l); len(ps) > 0 || len(res.IgnoredKeys) != 1 {
		t.Errorf("with a project layer: %v, %+v", ps, res)
	}
	if c, ok := RepoOf([]byte(minimalYAML + "merge:\n  tests: run\n")); !ok || c == nil {
		t.Error("RepoOf refused the file")
	}
	if _, ok := AgentOf([]byte(minimalYAML + "merge:\n  tests: run\n")); !ok {
		t.Error("AgentOf refused the file")
	}
}
