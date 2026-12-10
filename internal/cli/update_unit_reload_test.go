package cli

//fugaro:labels update

import (
	"os"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/initflow"
)

// TestUpdateUnitReloadsOnlyWhenTheTemplateIsOlder is the acceptance matrix of
// T7's ruling as it stands under D2700: `fugaro update` reaches the service
// manager exactly once and only for an installed unit whose template is older
// than this release's, through the one installer and reloader
// `fugaro orchestrator install` calls — and it reaches it not at all when the
// unit is current, when the run has no person to write one, or when the run is
// a coding agent's session.
//
// The four rows are each pinned more fully in their own test
// (TestUpdateRerendersAnInstalledUnitWhenTheTemplateChanged,
// TestUpdateLeavesACurrentUnitAlone, TestUpdateWithoutTerminalWritesNoUnit,
// TestUpdateInAgentSessionWritesNoUnit); this one asserts the one invariant
// that ties them together — "and only then" — so no future change reloads a
// daemon the release has no reason to touch.
//
// The one divergence from the brief is deliberate and is D2700's: a machine
// with no unit and a person at the terminal does NOT do nothing. The owner
// ruled on 2026-11-16 that `update` installs the login unit a machine is
// missing (docs/orchestrator-graph-estimates/reconciliation.md, D2700, which
// supersedes T7's "never installs" half); the install is pinned by
// TestUpdateInstallsMissingUnit and this test keeps it out of the way.
func TestUpdateUnitReloadsOnlyWhenTheTemplateIsOlder(t *testing.T) {
	t.Run("an older template is rewritten and reloaded", func(t *testing.T) {
		unitHome(t)
		f := fakeUnitService(t)
		typed(t)
		releaseUpdate(t)
		e, _ := updateUnitEngine(t, &initOptions{})
		path := unitFileAt(t, previousTemplate, time.Now())
		res, _ := runUnitStage(t, e, newUpdateUnitStage(e))
		if got := stateOf(res, initflow.Unit); got != initflow.Changed {
			t.Fatalf("the step is %s, want changed:\n%+v", got, res.Stages)
		}
		u := currentUnit(t)
		if data, err := os.ReadFile(path); err != nil || string(data) != u.Text {
			t.Errorf("the older template was not rewritten from this release's template (err %v):\n%s", err, data)
		}
		if len(f.reloads) != 1 || f.reloads[0].Path != path || f.reloads[0].Text != u.Text {
			t.Errorf("the service manager was handed %v, want exactly one reload of the rewritten unit", f.reloads)
		}
	})

	t.Run("a current unit is untouched", func(t *testing.T) {
		unitHome(t)
		f := fakeUnitService(t)
		typed(t)
		releaseUpdate(t)
		e, _ := updateUnitEngine(t, &initOptions{})
		at := time.Now().Add(-time.Hour).Truncate(time.Second)
		path := unitFileAt(t, currentUnit(t).Text, at)
		res, _ := runUnitStage(t, e, newUpdateUnitStage(e))
		if got := stateOf(res, initflow.Unit); got != initflow.Done {
			t.Fatalf("the step is %s, want done: a current unit has nothing to do", got)
		}
		if len(f.reloads) != 0 {
			t.Errorf("a current unit reached the service manager: %v", f.reloads)
		}
		if st, err := os.Stat(path); err != nil || !st.ModTime().Equal(at) {
			t.Errorf("a current unit was rewritten (stat %v, err %v)", st, err)
		}
	})

	t.Run("no unit and nobody at the terminal reaches no service manager", func(t *testing.T) {
		unitHome(t)
		f := fakeUnitService(t)
		noTerminal(t)
		releaseUpdate(t)
		e, _ := updateUnitEngine(t, &initOptions{})
		res, out := runUnitStage(t, e, newUpdateUnitStage(e))
		if got := stateOf(res, initflow.Unit); got != initflow.Skipped {
			t.Fatalf("the step is %s, want skipped with no unit and nobody at the terminal", got)
		}
		if _, err := os.Stat(currentUnit(t).Path); !os.IsNotExist(err) {
			t.Errorf("a run nobody was at wrote a unit (stat: %v)", err)
		}
		if len(f.reloads) != 0 {
			t.Errorf("a run nobody was at reached the service manager: %v", f.reloads)
		}
		if askedSomething(out) {
			t.Errorf("the step asked a question:\n%s", out)
		}
	})

	t.Run("an agent session skips with its own cause", func(t *testing.T) {
		unitHome(t)
		f := fakeUnitService(t)
		typed(t)
		releaseUpdate(t)
		e, _ := updateUnitEngine(t, &initOptions{})
		t.Setenv("CLAUDECODE", "1")
		path := unitFileAt(t, previousTemplate, time.Now())
		res, _ := runUnitStage(t, e, newUpdateUnitStage(e))
		if got := stateOf(res, initflow.Unit); got == initflow.Changed {
			t.Fatalf("an agent's session applied the write:\n%+v", res.Stages)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != previousTemplate {
			t.Errorf("an agent's session wrote the unit (err %v):\n%s", err, data)
		}
		if len(f.reloads) != 0 {
			t.Errorf("an agent's session reached the service manager: %v", f.reloads)
		}
	})
}
