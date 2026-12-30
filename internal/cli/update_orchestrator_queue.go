package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// settleQueuePerson writes the signed-in Google email as this machine's `user`
// when nothing else says whose orchestrator queue is theirs (#7437). It never
// fails an update: what it could not settle is a warning.
func (e *initEngine) settleQueuePerson(ctx context.Context) {
	r := e.r
	if r.o.doorName() != updateDoor.name || e.lc == nil || e.path == "" || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	if _, err := queuePerson(ctx, e.lc); err == nil {
		return
	}
	file := localcfg.LocalHalfPath(e.path)
	fail := func(err error) {
		r.warn(fmt.Sprintf("no user was written to %s: %s", file, safetext.FieldErr(err)))
	}
	// Refreshing the credentials has no limit of its own.
	actx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	email, err := authenticatedUser(actx, e.lc)
	if err != nil {
		fail(err)
		return
	}
	// The file and not the run's copy, which may be older than an edit of it, and
	// after the slow call, so that an edit made meanwhile is kept.
	cur, err := localcfg.ReadConfigFile(e.path)
	if err != nil {
		fail(err)
		return
	}
	if held, err := localcfg.ParseJoined(cur); err != nil {
		fail(err)
		return
	} else if held.User != "" {
		e.lc.User = held.User
		return
	}
	if r.o.planOnly {
		e.lc.User = email
		fmt.Fprintf(r.w, "user: %s would be written to %s, to name your orchestrator queue\n", email, file)
		return
	}
	out, err := yamledit.SetScalar(cur, []string{"user"}, email)
	if err == nil {
		_, err = backupConfigFile(e.path, time.Now())
	}
	if err == nil {
		err = localcfg.WriteConfigFile(e.path, out)
	}
	if err != nil {
		fail(err)
		return
	}
	e.reloadOld()
	e.lc.User = email
	fmt.Fprintf(r.w, "user: %s is now in %s: your Google login names your orchestrator queue\n", email, file)
}

// moveOrchestratorQueue moves the project's one queue of an earlier release
// into the queue of the person running the update (#7364), or finishes a move
// somebody else's update began (MoveTarget). Approvals and runs in flight go
// with their items. It never fails an update: what could not move
// stays whole, and the next update tries again.
func (e *initEngine) moveOrchestratorQueue(ctx context.Context) {
	r := e.r
	if e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	fail := func(err error) {
		r.warn(fmt.Sprintf("the old orchestrator queue was not moved: %s", safetext.FieldErr(err)))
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
	target := orchestrator.MoveTarget(ctx, db, e.lc.Name, id, orchestrator.RoleOrchestrator)
	items, kept, err := orchestrator.MoveQueue(ctx, db, e.lc.Name, target, orchestrator.RoleOrchestrator, r.o.planOnly)
	if err != nil {
		fail(err)
	}
	if len(kept) > 0 {
		whose := "your"
		if target != id {
			whose = target + "'s"
		}
		r.warn(fmt.Sprintf("%d item(s) were in both orchestrator queues, and %s copy was kept: %s", len(kept), safetext.Field(whose), safetext.OneLine(strings.Join(kept, ", "))))
	}
	if len(items) == 0 {
		return
	}
	verb := "moved"
	if r.o.planOnly {
		verb = "would move"
	}
	if target != id {
		fmt.Fprintf(r.w, "orchestrator: %s %d item(s) from the project's old queue to %s, where an earlier update was moving them\n", verb, len(items), safetext.Field(target))
		others := 0
		for _, w := range items {
			if w.Approved == nil {
				continue
			}
			if theirs, err := orchestrator.PersonalOrchestratorID(e.lc.Name, w.Approved.By); err != nil || theirs != target {
				others++
			}
		}
		if others > 0 {
			fmt.Fprintf(r.w, "orchestrator: %d of them wait: somebody else approved them, so that queue's owner must approve them again\n", others)
		}
		return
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
