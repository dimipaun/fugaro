package projectpolicy

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestPolicyRefusesCraftSkills: a craft's skill list is the project layer's and
// the repository's (docs/craft-skills, R1), so the published node never carries
// one: the writer's strict read refuses the member, and a reader that predates
// the key drops it — the two answers the pair Decode and DecodeStrict documents.
func TestPolicyRefusesCraftSkills(t *testing.T) {
	for name, tc := range map[string]struct{ members, at string }{
		"a craft":                {`"crafts": {"coder": {"skills": ["edge-review"]}}`, "crafts"},
		"a craft beside a model": {`"crafts": {"coder": {"model": "claude-opus-5-5", "skills": ["edge-review"]}}`, "crafts"},
		"an engine's craft":      {`"engines": {"deep": {"crafts": {"coder": {"skills": ["edge-review"]}}}}`, "engines"},
	} {
		t.Run(name, func(t *testing.T) {
			raw := effortNode(tc.members)
			if _, _, err := DecodeStrict(raw); err == nil || !strings.Contains(err.Error(), "skills") {
				t.Errorf("DecodeStrict = %v, want the member refused", err)
			}
			p, found, err := Decode(raw)
			if err != nil || !found || p == nil {
				t.Fatalf("Decode = (%v, %v, %v), want the node read with the member dropped", p, found, err)
			}
			if p.Crafts != nil && p.Crafts.Coder.Skills != "" {
				t.Errorf("crafts = %+v, want no skill list", p.Crafts)
			}
			for en, e := range p.Engines {
				if c, ok := e.Crafts["coder"]; ok && c.Skills != "" {
					t.Errorf("engines.%s.crafts.coder = %+v, want no skill list", en, c)
				}
			}
		})
	}
}

// TestPolicyWithNoCraftWritesNoSkills: a node whose craft writes only a list is
// a node that sets no craft — config.Craft carries no skill list on the wire
// (json:"-"), so the lenient read answers an empty block and a publisher that
// round trips it writes no member at all.
func TestPolicyWithNoCraftWritesNoSkills(t *testing.T) {
	p, found, err := Decode(effortNode(`"crafts": {"coder": {"skills": ["edge-review"]}}`))
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Crafts != nil {
		t.Errorf("crafts = %+v, want nil: the node sets no craft", p.Crafts)
	}
	if b, err := json.Marshal(p); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(b), "skills") {
		t.Errorf("a policy decoded from the node re-marshals with a skill list: %s", b)
	}
}
