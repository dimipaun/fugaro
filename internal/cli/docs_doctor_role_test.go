package cli

//fugaro:labels doctor,update,access

import (
	"strings"
	"testing"
)

func TestDocsDoctorByRole(t *testing.T) {
	for path, wants := range map[string][]string{
		"docs/how-to/teammates.md": {
			"asked only for their own work",
			"is listed under `Ask an admin`",
			"`fugaro doctor --all` shows everything.",
			"`fugaro update` updates this machine only",
			"If the role cannot be read, both commands behave as for an admin.",
		},
		"website/content/cli-reference.md": {
			"asked only for their own work",
			"update changes this machine only",
		},
		"plugin/skills/update/SKILL.md": {
			"this run updates this machine only",
			"makes no cloud write",
			"Exit 0 is not a completed upgrade: tell them the project was not updated and that an admin runs `fugaro update` for it.",
		},
	} {
		doc := readDoc(t, path)
		for _, want := range wants {
			if !strings.Contains(doc, want) {
				t.Errorf("%s never says %q", path, want)
			}
		}
	}
}
