package config

import (
	"slices"
	"strings"
	"testing"
)

// skillsLayerText is the project layer that states one craft's skills, the
// repository's own file (repoWithSkills) being the other writer of the key.
func skillsLayerText(craft string, names ...string) string {
	return "version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  agent:\n    crafts:\n      " +
		craft + ": {skills: [" + strings.Join(names, ", ") + "]}\n"
}

func skillsLayer(t *testing.T, craft string, names ...string) *ProjectRepos {
	t.Helper()
	return mustLayer(t, skillsLayerText(craft, names...))
}

// repoWithSkills is liftFileHead plus the same file's own list, so it resolves
// with no project layer and over one.
func repoWithSkills(craft string, names ...string) []byte {
	return []byte(liftFileHead + liftFileWorkflows + "agent:\n  crafts:\n    " +
		craft + ": {skills: [" + strings.Join(names, ", ") + "]}\n")
}

// bareRepo is liftFileHead's file with no list at all, the other end of the
// hash comparison.
var bareRepo = []byte(liftFileHead + liftFileWorkflows)

// TestCraftSkillsJoin: the project layer's list and the repository's are
// joined, the project's first, each name kept once; one side or neither is a
// joined list too; and a repository's empty list adds nothing without clearing
// the project's (R2).
func TestCraftSkillsJoin(t *testing.T) {
	for name, tc := range map[string]struct {
		layer, repo []string
		emptyRepo   bool
		want        []string
	}{
		"both sides":   {layer: []string{"a", "b"}, repo: []string{"c"}, want: []string{"a", "b", "c"}},
		"project only": {layer: []string{"a"}, want: []string{"a"}},
		"repo only":    {repo: []string{"c"}, want: []string{"c"}},
		"neither":      {want: nil},
		"a repeat":     {layer: []string{"a", "b"}, repo: []string{"b", "c"}, want: []string{"a", "b", "c"}},
		"repo empty":   {layer: []string{"a", "b"}, emptyRepo: true, want: []string{"a", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			var l *ProjectRepos
			if len(tc.layer) > 0 {
				l = skillsLayer(t, "coder", tc.layer...)
			}
			repo := bareRepo
			switch {
			case tc.emptyRepo:
				repo = repoWithSkills("coder")
			case len(tc.repo) > 0:
				repo = repoWithSkills("coder", tc.repo...)
			}
			cfg, _, ps := Resolve(repo, l)
			if len(ps) > 0 {
				t.Fatalf("problems: %v", ps)
			}
			if got := cfg.Agent.CraftSkills["coder"]; !slices.Equal(got, tc.want) {
				t.Errorf("coder skills = %v, want %v", got, tc.want)
			}
			if len(tc.want) == 0 && len(cfg.Agent.CraftSkills) != 0 {
				t.Errorf("craft skills = %v, want none", cfg.Agent.CraftSkills)
			}
		})
	}
}

// TestCraftSkillsNotInherited: the key is lifted out of the craft, so a craft
// that writes only its skills is Craft{} — it takes none of them and no
// inheritance rule carries them (R1). Both arms are run: with a project layer
// the config comes out of decodeTree, the second decode the lift has to reach.
func TestCraftSkillsNotInherited(t *testing.T) {
	for name, l := range map[string]*ProjectRepos{
		"no layer":                  nil,
		"a layer with its own list": skillsLayer(t, CraftReview, "project-review-skill"),
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _, ps := Resolve(repoWithSkills("coder", "edge-review"), l)
			if len(ps) > 0 {
				t.Fatalf("problems: %v", ps)
			}
			if got := cfg.Agent.Crafts.Coder; got != (Craft{}) {
				t.Errorf("the coder craft is %+v, want nothing", got)
			}
			if got := cfg.Agent.Crafts.Review; got != (Craft{}) {
				t.Errorf("the review craft is %+v, want nothing", got)
			}
			if got := cfg.Agent.Crafts.Inherited(CraftReview); got != (Craft{}) {
				t.Errorf("a review craft inherits %+v, want nothing", got)
			}
			if !slices.Equal(cfg.Agent.CraftSkills["coder"], []string{"edge-review"}) {
				t.Errorf("coder skills = %v", cfg.Agent.CraftSkills["coder"])
			}
		})
	}
}

// TestCraftSkillsRefused: R2's four refusals — a name that is not a skill
// name, more than ten in one file, more than ten once the two files are joined,
// and a list at all on the two crafts that make one narrow call.
func TestCraftSkillsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		repo, layer *ProjectRepos
		file        []byte
		wantAt      string
		want        string
	}{
		"a bad name": {
			file:   repoWithSkills("coder", "edge review!"),
			wantAt: "agent.crafts.coder.skills[0]", want: "must match",
		},
		"eleven in one file": {
			file:   repoWithSkills("coder", "s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9", "s10", "s11"),
			wantAt: "agent.crafts.coder.skills", want: "at most 10",
		},
		"eleven joined": {
			file:   repoWithSkills("coder", "r1", "r2", "r3", "r4", "r5", "r6"),
			layer:  skillsLayer(t, "coder", "p1", "p2", "p3", "p4", "p5", "p6"),
			wantAt: "agent.crafts.coder.skills", want: "joined",
		},
		"the merge judge": {
			file:   repoWithSkills("merge-judge", "edge-review"),
			wantAt: "agent.crafts.merge-judge.skills", want: craftSkillNotRead,
		},
		"the test selector": {
			file:   repoWithSkills("test-selector", "edge-review"),
			wantAt: "agent.crafts.test-selector.skills", want: craftSkillNotRead,
		},
		"the merge judge, empty": {
			file:   repoWithSkills("merge-judge"),
			wantAt: "agent.crafts.merge-judge.skills", want: craftSkillNotRead,
		},
		"the test selector, empty, under a layer": {
			file:   repoWithSkills("test-selector"),
			layer:  skillsLayer(t, CraftCoder, "project-skill"),
			wantAt: "agent.crafts.test-selector.skills", want: craftSkillNotRead,
		},
		// A project layer applies to every run of a layer-registered
		// repository, and it is the arm that decodes through decodeTree: a
		// lift missing there leaves the repository's list on the craft, where
		// nothing judges it and these three resolve.
		"a bad name under a layer": {
			file:   repoWithSkills("coder", "edge review!"),
			layer:  skillsLayer(t, CraftReview, "project-review-skill"),
			wantAt: "agent.crafts.coder.skills[0]", want: "must match",
		},
		"the merge judge under a layer": {
			file:   repoWithSkills("merge-judge", "edge-review"),
			layer:  skillsLayer(t, CraftCoder, "project-skill"),
			wantAt: "agent.crafts.merge-judge.skills", want: craftSkillNotRead,
		},
		"the test selector under a layer": {
			file:   repoWithSkills("test-selector", "edge-review"),
			layer:  skillsLayer(t, CraftCoder, "project-skill"),
			wantAt: "agent.crafts.test-selector.skills", want: craftSkillNotRead,
		},
	} {
		t.Run(name, func(t *testing.T) {
			file := tc.file
			if file == nil {
				file = bareRepo
			}
			_, _, ps := Resolve(file, tc.layer)
			if len(ps) != 1 || ps[0].Path != tc.wantAt || !strings.Contains(ps[0].Message, tc.want) {
				t.Fatalf("problems = %v, want one at %s naming %q", ps, tc.wantAt, tc.want)
			}
		})
	}
}

// TestCraftSkillsRefusedInTheLayer: the two crafts that make one narrow call
// have no scope row, so their list is refused in R2's words rather than as a
// key the project layer does not know.
func TestCraftSkillsRefusedInTheLayer(t *testing.T) {
	for _, craft := range []string{CraftMergeJudge, CraftTestSelector} {
		for _, names := range [][]string{{"edge-review"}, nil} {
			_, ps := ParseProjectRepos([]byte(skillsLayerText(craft, names...)), testAnchor)
			if len(ps) != 1 || ps[0].Path != "defaults.agent.crafts."+craft+".skills" || !strings.Contains(ps[0].Message, craftSkillNotRead) {
				t.Errorf("%s %v: problems = %v, want one at defaults.agent.crafts.%s.skills naming R2's sentence", craft, names, ps, craft)
			}
		}
	}
}

// TestCraftSkillsLeaveTheCraftEmpty: a file that writes only a list resolves to
// an empty crafts block, so every reader that takes a craft unequal to Craft{}
// as one that sets a model or an access sees nothing. The layer arm is the one
// a run of a layer-registered repository takes, and its config is the decodeTree
// one — the project's own list leaves its craft there too.
func TestCraftSkillsLeaveTheCraftEmpty(t *testing.T) {
	for name, l := range map[string]*ProjectRepos{
		"no layer":                  nil,
		"a layer with its own list": skillsLayer(t, CraftReview, "project-review-skill"),
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _, ps := Resolve(repoWithSkills(CraftSeniorReview, "edge-review"), l)
			if len(ps) > 0 {
				t.Fatalf("problems: %v", ps)
			}
			for _, cn := range CraftNames {
				if got := cfg.Agent.Crafts.Of(cn); got != (Craft{}) {
					t.Errorf("%s = %+v, want nothing", cn, got)
				}
			}
			if !slices.Equal(cfg.Agent.CraftSkills[CraftSeniorReview], []string{"edge-review"}) {
				t.Errorf("senior-review skills = %v", cfg.Agent.CraftSkills[CraftSeniorReview])
			}
			if l != nil && !slices.Equal(cfg.Agent.CraftSkills[CraftReview], []string{"project-review-skill"}) {
				t.Errorf("review skills = %v, want the layer's own", cfg.Agent.CraftSkills[CraftReview])
			}
		})
	}
}

// TestCraftSkillsHashUnchangedWithNone: a file that writes no list resolves to
// the same configuration hash as one that writes an empty list, so an
// installation's cache is not invalidated by a key that decides nothing.
func TestCraftSkillsHashUnchangedWithNone(t *testing.T) {
	plain, _, ps := Resolve(bareRepo, nil)
	if len(ps) > 0 {
		t.Fatalf("problems: %v", ps)
	}
	empty, _, ps := Resolve(repoWithSkills("coder"), nil)
	if len(ps) > 0 {
		t.Fatalf("problems: %v", ps)
	}
	if plain.SHA256() != empty.SHA256() {
		t.Errorf("an empty list changed the hash: %s and %s", plain.SHA256(), empty.SHA256())
	}
}

// TestSkillsRoundTrip: the list marshals back as the YAML sequence it was
// written as, for the readers that print the joined list where a person looks
// for it (F13).
func TestSkillsRoundTrip(t *testing.T) {
	if got := NewSkillList("a", "b").Names(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("names = %v", got)
	}
	if got := NewSkillList("a", "a").Names(); !slices.Equal(got, []string{"a"}) {
		t.Errorf("a repeat was not kept once: %v", got)
	}
	if got := NewSkillList().Names(); got != nil {
		t.Errorf("an empty list names %v, want none", got)
	}
}

// The names go into prompts and a pull request's text as they are, so the
// layer's are judged like a repository's.
func TestCraftSkillsLayerNamesJudged(t *testing.T) {
	for name, tc := range map[string]struct {
		names  []string
		wantAt string
		want   string
	}{
		"a bad name": {[]string{"edge review!"}, "defaults.agent.crafts.coder.skills[0]", "must match"},
		"eleven":     {[]string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9", "s10", "s11"}, "defaults.agent.crafts.coder.skills", "at most 10"},
	} {
		t.Run(name, func(t *testing.T) {
			_, ps := ParseProjectRepos([]byte(skillsLayerText(CraftCoder, tc.names...)), testAnchor)
			if len(ps) != 1 || ps[0].Path != tc.wantAt || !strings.Contains(ps[0].Message, tc.want) {
				t.Fatalf("problems = %v, want one at %s naming %q", ps, tc.wantAt, tc.want)
			}
		})
	}
	if got := skillsLayer(t, CraftCoder, "go-style").Defaults.Agent.Crafts; got != (Crafts{}) {
		t.Errorf("the layer's crafts = %+v, want the list moved off them", got)
	}
}
