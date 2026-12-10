package cli

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// orchestratorSizeCheckID is doctor's one line about a state node close to its
// size cap. It is the early warning the node itself cannot give: a node over
// MaxStateBytes refuses the write that would grow it (Apply's fence), and a
// node whose live work fills it is one a compaction cannot bring back under, so
// a person has to see it coming while there is still room to act.
const orchestratorSizeCheckID = "orchestrator-state-size"

// orchestratorSizeWarnPercent is the fraction of MaxStateBytes above which the
// line is printed: 90% leaves a little room before the write that would cross
// the cap, and it is the same threshold `fugaro update` reports.
const orchestratorSizeWarnPercent = 90

// doctorOrchestratorSize reports the project's orchestrator state node when it
// stands above 90% of its size cap, and nothing when it is below: a node with
// room is not a finding, and doctor never prints a line a reader has nothing to
// do about.
//
// It only reads, through the same reader the front door uses (ReadShard), so it
// cannot change the node even by mistake; the one thing it names for a reader is
// `fugaro orchestrator state --sizes`, which prints the same node's bytes per
// section and its biggest entries, and the compaction the daemon runs by itself
// is what clears the state in the ordinary case.
func doctorOrchestratorSize(ctx context.Context, db orchestrator.Reader, id string) doctorCheck {
	s, err := orchestrator.ReadShard(ctx, db, id, orchestrator.RoleOrchestrator, orchestrator.ShardState)
	if err != nil {
		return doctorCheck{ID: orchestratorSizeCheckID, Severity: "info", unread: true,
			Problem: fmt.Sprintf("the orchestrator state node of %s could not be read: %s", safetext.Field(id), safetext.FieldErr(err)),
			Fix:     "read it by hand with `fugaro orchestrator state --sizes`"}
	}
	bytes := orchestrator.StateBytes(s)
	if bytes*100 <= orchestrator.MaxStateBytes*orchestratorSizeWarnPercent {
		return doctorCheck{ID: orchestratorSizeCheckID, OK: true, Severity: "info"}
	}
	return doctorCheck{ID: orchestratorSizeCheckID, Severity: "info",
		Problem: orchestratorSizeProblem(bytes),
		Fix:     orchestratorSizeFix}
}

// orchestratorSizeFix is the one command both commands name for a node close to
// its cap: it prints the node's bytes per section and its biggest entries, which
// is where the room has to come from. It is short so that the sentence and the
// fix fit one line under the 140 characters a warning may take (doctor prints
// the two together when they fit, and `fugaro update` always does).
const orchestratorSizeFix = "run `fugaro orchestrator state --sizes`"

// orchestratorSizeProblem is the one line `fugaro update` prints for a node
// above the threshold (doctor prints the same sentence with its own fix). It is
// short on purpose: with the fix beside it the line stays under the 140
// characters a warning may take.
func orchestratorSizeProblem(bytes int) string {
	return fmt.Sprintf("the orchestrator state node is %d bytes, %d%% of its %d-byte cap",
		bytes, bytes*100/orchestrator.MaxStateBytes, orchestrator.MaxStateBytes)
}
