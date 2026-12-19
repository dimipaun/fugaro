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
// step line in its log, a step that changed something on the screen too, and
// the summary block comes after the last of them.
func TestTailStepsPrintLines(t *testing.T) {
	r := newConvergeRig(t, v7Node())
	// A run index whose summary the history job has written, so the index's own
	// step has nothing to rebuild and the tail steps are the run's whole tail.
	r.fs.SetDatabase("us-east5")
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, map[string]any{"version": int64(runindex.Version), "complete": true})

	out := screenOf(convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"}))
	lines := reportLines(out)
	header := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "fugaro update ") {
			header = i
		}
	}
	if header < 0 {
		t.Fatalf("the run printed no summary block:\n%s", out)
	}
	for _, l := range lines[header:] {
		if stepName(l) == "" && isClosingLine(l) {
			t.Errorf("the run printed the closing line %q under the summary:\n%s", l, out)
		}
	}
	for i, l := range lines {
		for _, name := range tailStepNames {
			if namesStage(strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(l), markDone), " "), name) && i > header {
				t.Errorf("the tail step line %q prints under the summary block:\n%s", l, out)
			}
		}
	}
	// The log holds every tail step, the quiet ones too.
	_, log := onlyLog(t, "update")
	logged := reportLines(log)
	for _, name := range tailStepNames {
		if tailStepLineIndex(logged, name) < 0 {
			t.Errorf("the log does not hold the tail step %q as a step line:\n%s", name, log)
		}
	}
}
