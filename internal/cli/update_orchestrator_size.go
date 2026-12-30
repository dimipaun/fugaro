package cli

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// reportOrchestratorSize is `fugaro update`'s one line about a state node close
// to its size cap, the same condition doctor reports
// (doctor_orchestrator_size.go): a node above 90% of MaxStateBytes is the state
// the daemon stalls in, and the person it will stall for is the one running the
// update.
//
// It is a tail step of the update door's and may not fail an update (the HARD
// RULE, as in update_budget_mode.go): a project with no budget backend, a
// database that could not be opened or is not this installation's, and a node
// that could not be read are all silence, and the ordinary state it reports is
// one the daemon's own compaction clears without a person.
func (e *initEngine) reportOrchestratorSize(ctx context.Context) {
	r := e.r
	if e.c == nil || e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return
	}
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the orchestrator state node was not read", selfCommand()+" update"); why != "" {
		return
	}
	id, err := orchestratorID(ctx, e.lc)
	if err != nil {
		return
	}
	s, err := orchestrator.ReadShard(ctx, db, id, orchestrator.RoleOrchestrator, orchestrator.ShardState)
	if err != nil {
		return
	}
	if bytes := orchestrator.StateBytes(s); bytes*100 > orchestrator.MaxStateBytes*orchestratorSizeWarnPercent {
		r.warn(fmt.Sprintf("%s: %s", orchestratorSizeProblem(bytes), orchestratorSizeFix))
	}
}
