package cli

import (
	"fmt"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// orchestratorLadderSeams is rungs 0 to 2 of the escalation ladder, and the zero
// value, which walks nothing, unless escalation.enabled is on. Beyond stays nil:
// rung 3 is not wired.
func orchestratorLadderSeams(d *orchestratorDaemon) orchestrator.LadderSeams {
	if !d.lc.EscalationEnabled() {
		return orchestrator.LadderSeams{}
	}
	if orchestratorIdentityOf(d.lc).none() {
		fmt.Fprintf(d.warn, "orchestrator %s: escalation.enabled is on, but with no orchestrator identity no ladder runs: run `fugaro update`\n", safetext.Field(d.id))
		return orchestrator.LadderSeams{}
	}
	reader := orchestratorLadderReader{orchestratorTriageSeams(d).Read.(*orchestratorTriage)}
	return d.breakers.Ladder(orchestrator.LadderSeams{
		Thresholds: d.lc.EscalationThresholds(),
		Read:       reader,
		Launch:     &orchestratorLadderLauncher{base: d.launcher, merge: orchestratorLadderMerge{reader}},
		Comment:    reader,
		Engines:    reader,
		Log:        &orchestratorDecideLog{db: d.db, id: d.id},
	})
}
