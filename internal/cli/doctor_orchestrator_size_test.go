package cli

//fugaro:labels doctor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// orchestratorSizeNode is a state node whose own bytes stand above 90% of
// MaxStateBytes: a long list of items, which is the section a person has to
// look at, marshalled as the node's document.
func orchestratorSizeNode(t *testing.T, bytes int) orchestrator.State {
	t.Helper()
	s := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           3,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		Goal:          "keep the repository's pull requests moving without a person watching",
		Facts:         map[string]orchestrator.Fact{},
	}
	brief := strings.Repeat("a long brief ", 20)
	for i := 0; len(mustJSON(t, s)) < bytes; i++ {
		s.WorkItems = append(s.WorkItems, orchestrator.WorkItem{
			ID: "wi-" + twoDigits(i), Title: "work", Repo: "owner/repo", Recipe: "standard",
			RigorTier: "medium", Brief: brief, Phase: orchestrator.PhaseFailed,
		})
	}
	return s
}

func twoDigits(i int) string {
	return string(rune('a'+i/10)) + string(rune('a'+i%10))
}

// TestDoctorNamesAStateNodeCloseToItsCap: doctor's one line is printed for a
// node above 90% of its cap, in the class the default view shows, and it names
// `fugaro orchestrator state --sizes` — the command that says which section
// holds the bytes. A node with room is nothing to report, and a node that could
// not be read is an unknown rather than a pass.
func TestDoctorNamesAStateNodeCloseToItsCap(t *testing.T) {
	ctx := context.Background()
	path, err := orchestrator.PathState(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}

	full := orchestratorSizeNode(t, orchestrator.MaxStateBytes*92/100)
	store := &fakeOrchestratorStore{docs: map[string]string{path: mustJSON(t, full)}, at: time.Now()}
	c := doctorOrchestratorSize(ctx, store, orchestratorTestID)
	if c.OK || c.Severity != "info" {
		t.Fatalf("a node at 92%% of its cap: %+v, want an info line", c)
	}
	if got := doctorClassOf(c); got != doctorClassActionable {
		t.Errorf("the check is classed %q, want %q: the default view has to print it", got, doctorClassActionable)
	}
	if !strings.Contains(c.Fix, "fugaro orchestrator state --sizes") {
		t.Errorf("the fix is %q, want it to name `fugaro orchestrator state --sizes`", c.Fix)
	}
	if head := doctorSeverityWord(c) + " " + c.ID + ": " + doctorShortProblem(c); len([]rune(head)) >= 140 {
		t.Errorf("the sentence doctor prints is %d characters, over the 140 a warning may take: %q", len([]rune(head)), head)
	}
	// Doctor prints the sentence and the fix on one line when they fit, and
	// `fugaro update` always does: both stay under the 140 characters a warning
	// may take.
	if line := doctorSeverityWord(c) + " " + c.ID + ": " + doctorShortProblem(c) + " " + doctorShortFix(c); len([]rune(line)) >= 140 {
		t.Errorf("the line doctor prints is %d characters, over the 140 a warning may take: %q", len([]rune(line)), line)
	}
	if line := orchestratorSizeProblem(orchestrator.StateBytes(full)) + ": " + orchestratorSizeFix; len([]rune(line)) >= 140 {
		t.Errorf("the line `fugaro update` prints is %d characters, over the 140 a warning may take: %q", len([]rune(line)), line)
	}

	// A node with room: nothing to report.
	roomy := orchestratorSizeNode(t, orchestrator.MaxStateBytes*10/100)
	store = &fakeOrchestratorStore{docs: map[string]string{path: mustJSON(t, roomy)}, at: time.Now()}
	if c := doctorOrchestratorSize(ctx, store, orchestratorTestID); !c.OK {
		t.Errorf("a node at 10%% of its cap: %+v, want an ok check", c)
	}

	// A node that could not be read: an unknown, never an ok.
	store = &fakeOrchestratorStore{errs: map[string]error{path: errors.New("no answer")}, at: time.Now()}
	c = doctorOrchestratorSize(ctx, store, orchestratorTestID)
	if c.OK || !c.unread {
		t.Errorf("a node that could not be read: %+v, want an unread check", c)
	}
}
