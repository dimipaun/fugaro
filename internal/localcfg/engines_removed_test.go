package localcfg

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/configmerge"
)

// TestEnginesRemovedLoadsAndIsNotShared: the removed-engines record is a
// project key, so it travels in the project document, and the legacy shared
// config never carries it. The name stated in `engines` as well is the case
// D5164 rules on: the stated engine wins later, and the load refuses neither.
func TestEnginesRemovedLoadsAndIsNotShared(t *testing.T) {
	c, err := Parse([]byte(sample + `engines:
  careful:
    crafts:
      coder: {model: deepseek-v4-1}
engines_removed: {deep: true, careful: true}
`))
	if err != nil {
		t.Fatalf("a name both stated and listed must load: %v", err)
	}
	if len(c.EnginesRemoved) != 2 || !c.EnginesRemoved["deep"] || !c.EnginesRemoved["careful"] {
		t.Fatalf("engines_removed = %v, want the two names the file lists", c.EnginesRemoved)
	}
	if h, ok := KeyHome("engines_removed"); !ok || h != HomeProject {
		t.Errorf("KeyHome(engines_removed) = %q, %v; want the project file, so every machine reads the list", h, ok)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(out)
	if err != nil || !back.EnginesRemoved["deep"] || !back.EnginesRemoved["careful"] {
		t.Errorf("the saved file reads back as %v, %v:\n%s", back.EnginesRemoved, err, out)
	}
	for name, got := range map[string]*Config{"shared": c.Shared(), "merged": MergeShared(nil, c)} {
		if got.EnginesRemoved != nil {
			t.Errorf("%s: engines_removed = %v, want it dropped beside engines", name, got.EnginesRemoved)
		}
		out, err := got.Marshal()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(out), "engines_removed") {
			t.Errorf("%s: the published copy carries engines_removed:\n%s", name, out)
		}
	}
	if c.EnginesRemoved == nil {
		t.Error("Shared cleared the list of the config it was called on")
	}
}

// TestEnginesRemovedMergesByName: the record is a mapping and not a list
// (D5175), because a list merges whole and two machines that each removed an
// engine between publishes would conflict.
func TestEnginesRemovedMergesByName(t *testing.T) {
	base := sample + "engines_removed: {old: true}\n"
	ours := sample + "engines_removed: {old: true, deep: true}\n"
	theirs := sample + "engines_removed: {old: true, quick: true}\n"
	res, err := configmerge.Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("two removals of different engines conflict: %+v", res.Conflicts)
	}
	c, err := Parse(res.Merged)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"old", "deep", "quick"} {
		if !c.EnginesRemoved[name] {
			t.Errorf("the merged file lost %s: %v", name, c.EnginesRemoved)
		}
	}
}
