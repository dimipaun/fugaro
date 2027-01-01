package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// updateHoldReason marks a hold an update set, and `project hold` refuses it. The
// update lease lets one update run at a time, so a hold with it that an update with
// the lease finds is a dead one's. Without the lease it may be a live one's.
const updateHoldReason = "fugaro update"

// updateHoldFor bounds how long a killed update's hold can block a team.
const updateHoldFor = time.Hour

// updateHoldTimeout bounds each side of the hold, so that a database that does
// not answer never stalls the update.
const updateHoldTimeout = 15 * time.Second

// holdNewRuns puts the project's new runs on hold while this update's stages
// apply. lift ends that hold and no other, also after ctx was cancelled; it is
// never nil. Nothing here fails the update.
func (e *initEngine) holdNewRuns(ctx context.Context) (lift func()) {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || o.planOnly || o.printVars ||
		e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return func() {}
	}
	unheld := func(err error) func() {
		r.warn(safetext.Clip("new runs are not on hold during this update: "+oneLine(err.Error()), maxHoldLine))
		return func() {}
	}
	// The client outlives a cancelled run: the lift needs it.
	base := context.WithoutCancel(ctx)
	db, err := newBudgetClient(base, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return unheld(err)
	}
	sctx, cancel := context.WithTimeout(ctx, updateHoldTimeout)
	defer cancel()
	if err := requireOwnBudgetDB(sctx, e.lc, db, "nothing was held"); err != nil {
		return unheld(err)
	}
	me, err := e.lc.Me(sctx)
	if err != nil {
		return unheld(err)
	}
	now := budgetNow()
	h := budget.Hold{On: true, By: me, At: now.UnixMilli(), Reason: updateHoldReason, Until: now.Add(updateHoldFor).UnixMilli()}
	// A value above the hold's node is a hold that the write below would erase.
	all, err := budget.ReadGlobalHold(sctx, db)
	if err != nil {
		return unheld(err)
	}
	var dead *budget.Hold
	if g := all.Global; g != nil && g.InForce(now) {
		if g.Reason != updateHoldReason || r.lease == nil {
			return func() {}
		}
		dead = g
	}
	set, err := budget.SetHoldUnlessHeld(sctx, db, budget.PathHoldGlobal, h, dead, now)
	if err != nil {
		// The write may have landed with its answer lost.
		lctx, cancel := context.WithTimeout(base, updateHoldTimeout)
		defer cancel()
		_, _ = budget.LiftOwnHold(lctx, db, budget.PathHoldGlobal, h, budgetNow())
		return unheld(holdWriteErr(e.lc, err))
	}
	if !set {
		return func() {}
	}
	fmt.Fprintln(r.screen(), "new runs are on hold while this update applies; runs in progress finish")
	return func() {
		lctx, cancel := context.WithTimeout(base, updateHoldTimeout)
		defer cancel()
		if _, err := budget.LiftOwnHold(lctx, db, budget.PathHoldGlobal, h, budgetNow()); err != nil {
			r.warn("the hold on new runs was not lifted: " + holdLiftCommand(""))
		}
	}
}
