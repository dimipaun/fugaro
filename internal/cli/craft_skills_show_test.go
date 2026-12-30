package cli

//fugaro:labels craft

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
)

// craftSkillsLayer is testProjectLayer with a skill list on two crafts of its
// agent block: the project layer and the repository are the key's two writers,
// and the layer's list is the one a repository's is joined onto (R2).
const craftSkillsLayer = `version: 1
project: aurora
gcp_project: proj-1234
defaults:
  git: { provider: github }
  agent:
    model: claude-sonnet-5-5
    models: { reviewer: claude-opus-5, background: claude-haiku-4-5 }
    crafts:
      coder: { skills: [project-skill] }
      review: { skills: [project-review-skill] }
templates:
  svc:
    commands: { build: sh build.sh, test: sh test.sh }
default_template: svc
`

// TestConfigShowPrintsJoinedCraftSkills is F13 for the config show half: R1's
// decode lifts the lists out of the crafts into Agent.CraftSkills, whose yaml
// tag prints nothing, so config show puts them back under
// agent.crafts.<craft>.skills and prints the joined list both writers make.
func TestConfigShowPrintsJoinedCraftSkills(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, craftSkillsLayer)
	layerCheckout(t, f, minimalAnchored+"agent:\n  crafts:\n    coder: {skills: [repo-skill]}\n")

	out, _, err := execute(t, "config", "show", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc configShowDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	values := map[string]any{}
	for _, v := range doc.Values {
		values[v.Path] = v.Value
	}
	for path, want := range map[string][]string{
		"agent.crafts.coder.skills":  {"project-skill", "repo-skill"},
		"agent.crafts.review.skills": {"project-review-skill"},
	} {
		list, ok := values[path].([]any)
		if !ok {
			t.Fatalf("%s: missing from config show entirely, or not a list: %v", path, values[path])
		}
		var names []string
		for _, n := range list {
			names = append(names, n.(string))
		}
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Errorf("%s = %v, want %v", path, names, want)
		}
	}

	text, _, err := execute(t, "config", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"agent.crafts.coder.skills", "project-skill", "repo-skill", "project-review-skill"} {
		if !strings.Contains(text, want) {
			t.Errorf("the table does not print %q:\n%s", want, text)
		}
	}
}

// TestTroubleshootPrintsCraftSkills is F13 for the bundle half: the resolution
// document the bundle writes carries the joined lists on the crafts, exactly as
// config show prints them.
func TestTroubleshootPrintsCraftSkills(t *testing.T) {
	layer, ps := config.ParseProjectRepos([]byte(craftSkillsLayer), config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if len(ps) > 0 {
		t.Fatalf("the layer has problems: %v", ps)
	}
	cfg, _, ps := config.Resolve([]byte(minimalAnchored+"agent:\n  crafts:\n    coder: {skills: [repo-skill]}\n"), layer)
	if len(ps) > 0 {
		t.Fatalf("the checkout has problems: %v", ps)
	}
	out, err := troubleshootResolution{cfg: cfg, layer: layer}.text()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Resolved struct {
			Agent struct {
				Crafts map[string]struct {
					Skills []string `yaml:"skills"`
				} `yaml:"crafts"`
			} `yaml:"agent"`
		} `yaml:"resolved"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	crafts := doc.Resolved.Agent.Crafts
	if got := strings.Join(crafts["coder"].Skills, ","); got != "project-skill,repo-skill" {
		t.Errorf("the resolution prints the coder's skills as %q, want the two joined", got)
	}
	if got := strings.Join(crafts["review"].Skills, ","); got != "project-review-skill" {
		t.Errorf("the resolution prints the review's skills as %q, want the layer's own", got)
	}
}
