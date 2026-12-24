package cli

//fugaro:labels settings

import (
	"strings"
	"testing"
)

// An empty test_selection still turns selection on, so unsetting its last key
// takes the block with it.
func TestSettingsUnsetPrunesTestSelection(t *testing.T) {
	settingsWriteHome(t)
	path := settingsWriteCheckout(t, settingsRepoYAML(""))
	const loop, ci = "workflows.web.test_selection.loop_budget", "workflows.web.test_selection.full_ci.workflow"
	run := func(args ...string) string {
		t.Helper()
		if out, _, err := execute(t, append(args, "--layer", "repo")...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return readFileString(t, path)
	}
	run("settings", "set", loop, "5m")
	run("settings", "set", ci, "ci")
	got := run("settings", "unset", ci)
	if strings.Contains(got, "full_ci") || !strings.Contains(got, "loop_budget") {
		t.Errorf("unsetting the workflow:\n%s", got)
	}
	if got = run("settings", "unset", loop); strings.Contains(got, "test_selection") {
		t.Errorf("unsetting the last key left selection on:\n%s", got)
	}
}
