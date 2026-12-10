package cli

//fugaro:labels update

// update_tail_lines_test.go is NU6's door-level test (D3474): the tail steps of
// initEngine.outcome are steps of the run, and the screen says so.
//
// They run after the loop has ended and after its stage lines have all printed,
// so before NU6 they were the run's silent part: an update's whole account was
// the converge's stages and the closing line, and the twelve things the door
// does after them — the budget mode's raise, the roster's admins, the run
// index — happened off the screen. A person updating to find out what changed
// reads a step line for each of them now, and the closing line that counts the
// steps changed and unchanged waits for the last of them (D3474).

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runindex"
)

// The tail steps under their own names, for the tests that read one step's
// line without the rest of the list.
const (
	tailStepBudgetMode = "Raising the budget mode"
	tailStepSummary    = "Backfilling run summaries"
)

// tailStepNames are the tail steps of initEngine.outcome, in the order it runs
// them: the names the door gives them, and what a person reads on the screen.
var tailStepNames = []string{
	tailStepBudgetMode,
	"Naming the values a release behind left",
	"Retired routing keys",
	"Converging the creation fact",
	"Publishing the project's admins",
	"Copying workflow secrets",
	"Writing the installation's locations",
	"Recording the credentials service's first deploy",
	tailStepSummary,
	"Folding the checkout's backlog",
	"Rebuilding the run index",
	"Moving repository jobs",
	"Filing resolved issues",
}

// tailStepLineIndex is where in the account the run drew the named tail step,
// or -1 for a step it did not draw: a tail step is not a stage, so its line is
// the whole name it was given and then a detail, a colon or nothing.
func tailStepLineIndex(lines []string, name string) int {
	for i, l := range lines {
		for _, m := range stepMarks {
			if rest, ok := strings.CutPrefix(l, m+" "); ok && namesStage(rest, name) {
				return i
			}
		}
	}
	return -1
}

// tailStepLineOf is that line, or "" for a step the run did not draw.
func tailStepLineOf(lines []string, name string) string {
	if i := tailStepLineIndex(lines, name); i >= 0 {
		return lines[i]
	}
	return ""
}

// TestTailStepsPrintLines: an update draws every tail step of the converge as a
// step line, and the closing line comes after the last of them.
func TestTailStepsPrintLines(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	// A run index whose summary the history job has written, so the index's own
	// step has nothing to rebuild and the tail steps are the run's whole tail.
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	lines := reportLines(out)
	closing := -1
	for i, l := range lines {
		if isClosingLine(l) {
			closing = i
		}
	}
	if closing < 0 {
		t.Fatalf("the run printed no closing line:\n%s", out)
	}
	last := -1
	for _, name := range tailStepNames {
		i := tailStepLineIndex(lines, name)
		if i < 0 {
			t.Errorf("the run does not draw the tail step %q as a step line:\n%s", name, out)
			continue
		}
		if i > last {
			last = i
		}
	}
	if last < 0 {
		return
	}
	if last > closing {
		t.Errorf("the tail step %q prints under the closing line, so the run's last word came before its own steps:\n%s",
			lines[last], out)
	}
	// And the steps above the closing line are counted by it: a run that prints
	// steps and closes on a count of none of them is the reading D3474 is for.
	steps := 0
	for _, l := range lines[:closing] {
		if stepName(l) != "" {
			steps++
		}
	}
	if steps < len(tailStepNames) {
		t.Errorf("the closing line counts %d step(s) above it, want at least the %d tail steps:\n%s",
			steps, len(tailStepNames), out)
	}
}
