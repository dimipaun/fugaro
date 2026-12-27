package cli

//fugaro:labels update

import (
	"strings"
	"testing"
)

// A managed project's update in an agent's session pins the release images
// (issue 7127).
func TestUpdateInAnAgentSessionPinsTheImages(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	r.managedRuns(t, initProjectName, initProject)
	t.Setenv("CLAUDECODE", "1")

	// The exit is not asserted: this fixture's old policy node stays the
	// owner's to migrate.
	out, errOut, _ := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if !strings.Contains(s, "base images pinned by digest") {
		t.Errorf("the images step did not pin in an agent session\n%s", s)
	}
}
