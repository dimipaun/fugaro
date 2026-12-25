package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

func TestDocsEnginesOneHome(t *testing.T) {
	multi := flattenDoc(readDoc(t, "docs/multi-model.md"))
	start := strings.Index(multi, "## Engines")
	if start < 0 {
		t.Fatal("docs/multi-model.md has no Engines section")
	}
	section := multi[start:]
	// The leading space keeps a `###` subsection from ending the section.
	if end := strings.Index(section[len("## Engines"):], " ## "); end >= 0 {
		section = section[:len("## Engines")+end]
	}
	for _, want := range []string{
		"writes `engines.NAME` in the local project config (`~/.config/fugaro/projects/<project>.yaml`)",
		"In a coding agent's session `engines set`, `rm` and `use` are refused and write nothing.",
		"`fugaro update` moves engines an earlier release wrote to the repos file into the local config; in a coding agent's session it moves none.",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("docs/multi-model.md's Engines section lacks %q", want)
		}
	}
	if strings.Contains(section, "defaults.engines") {
		t.Error("docs/multi-model.md's Engines section still names defaults.engines")
	}

	readme := flattenDoc(readDoc(t, "docs/engines/README.md"))
	if want := "Amendment (2026-12-25, [engines-one-home](../engines-one-home/README.md)"; !strings.Contains(readme, want) {
		t.Errorf("docs/engines/README.md lacks %q", want)
	}

	wire := flattenDoc(readDoc(t, "docs/engines/wire.md"))
	if want := "The catalog is the local config's (`engines`)"; !strings.Contains(wire, want) {
		t.Errorf("docs/engines/wire.md lacks %q", want)
	}
	for _, gone := range []string{"defaults.engines", "project layer's"} {
		if strings.Contains(wire, gone) {
			t.Errorf("docs/engines/wire.md still says %q", gone)
		}
	}
}
