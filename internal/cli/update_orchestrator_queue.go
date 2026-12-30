package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// moveOrchestratorQueue moves the project's one queue of an earlier release
// into the queue of the person running the update (#7364). Approvals and runs
// in flight go with their items. It never fails an update: what could not move
// stays whole, and the next update tries again.
func (e *initEngine) moveOrchestratorQueue(ctx context.Context) {
	r := e.r
	if e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	fail := func(err error) {
		r.warn(fmt.Sprintf("the project's old orchestrator queue was not moved to yours: %s", safetext.FieldErr(err)))
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		fail(err)
		return
	}
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the orchestrator queue was not moved", selfCommand()+" update"); why != "" {
		r.warn(why)
		return
	}
	id, err := orchestratorID(ctx, e.lc)
	if err != nil {
		fail(err)
		return
	}
	items, kept, err := orchestrator.MoveQueue(ctx, db, e.lc.Name, id, orchestrator.RoleOrchestrator, r.o.planOnly)
	if err != nil {
		fail(err)
	}
	if len(kept) > 0 {
		r.warn(fmt.Sprintf("%d item(s) were in both orchestrator queues, and your copy was kept: %s", len(kept), safetext.OneLine(strings.Join(kept, ", "))))
	}
	if len(items) == 0 {
		return
	}
	verb := "moved"
	if r.o.planOnly {
		verb = "would move"
	}
	fmt.Fprintf(r.w, "orchestrator: %s %d item(s) from the project's old queue to yours (%s)\n", verb, len(items), safetext.Field(id))
	mine := []string{}
	if me, err := e.lc.Me(ctx); err == nil {
		mine = append(mine, me)
	}
	if me, err := queuePerson(ctx, e.lc); err == nil {
		mine = append(mine, me)
	}
	if me, err := authenticatedUser(ctx, e.lc); err == nil {
		mine = append(mine, me)
	}
	others := 0
	for _, w := range items {
		if w.Approved != nil && !slices.ContainsFunc(mine, func(me string) bool { return strings.EqualFold(me, w.Approved.By) }) {
			others++
		}
	}
	if others > 0 {
		fmt.Fprintf(r.w, "orchestrator: %d of them were approved by somebody else and wait: approve them again to run them\n", others)
	}
}
