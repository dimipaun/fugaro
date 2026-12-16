package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

// TestDocsRunFanOut pins that the parallelism skill names the fan-out launch
// and that the flag's own help names every flag the launch refuses.
func TestDocsRunFanOut(t *testing.T) {
	skill := readDoc(t, "plugin/skills/parallelism/SKILL.md")
	for _, want := range []string{"fugaro run --fan-out --repo-glob", "pinned once"} {
		if !strings.Contains(skill, want) {
			t.Errorf("the parallelism skill does not say %q", want)
		}
	}
	help := newRunCmd().Flag("fan-out").Usage
	for _, name := range fanOutExcludes {
		if !strings.Contains(help, "--"+name) {
			t.Errorf("--fan-out's help does not name the refused --%s", name)
		}
	}
}
