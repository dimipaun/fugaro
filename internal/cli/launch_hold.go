package cli

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// launchHoldBy is LaunchHeld.By of a hold. The daemon reports it, so it is one string.
const launchHoldBy = "a hold on new runs"

// maxHoldLine is the longest line a held launch prints.
const maxHoldLine = 140

func launchOnHold(err error) error {
	return userErr("%w", &orchestrator.LaunchHeld{By: launchHoldBy, Err: err, CycleGoesOn: true, NewRuns: true})
}

// isLaunchHold reports whether a hold on new runs is what refused err.
func isLaunchHold(err error) bool {
	var held *orchestrator.LaunchHeld
	return errors.As(err, &held) && held.By == launchHoldBy
}

// launchHolds is every hold of lc's project, none where it has no database.
func launchHolds(ctx context.Context, lc *localcfg.Config) (budget.AllHolds, error) {
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return budget.AllHolds{}, nil
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return budget.AllHolds{}, err
	}
	return budget.ReadAllHolds(ctx, db)
}

// holdClock is one read of the holds, for the limits that time on hold does not
// count towards. The zero one is of a project never on hold.
type holdClock struct {
	holds budget.AllHolds
	err   error
}

// clearSince is budget.Holds.ClearSince for slug, "" being a repository this
// machine cannot place, which has the project's hold alone. Unread holds answer
// now, so that no limit runs out on an unknown.
func (h holdClock) clearSince(slug string, now time.Time) time.Time {
	switch {
	case h.err != nil:
		return now
	case slug == "":
		return budget.Holds{Global: h.holds.Global}.ClearSince(now)
	}
	return h.holds.For(slug).ClearSince(now)
}

// heldByService is the same refusal when only the service saw the hold.
func heldByService() error { return launchOnHold(errors.New(identitywire.LaunchHeldMessage)) }

type holdClearKey struct{}

// withHoldClear marks slug's hold as already read for the one launch ctx is
// given to; a second launch must not be given it.
func withHoldClear(ctx context.Context, slug string) context.Context {
	return context.WithValue(ctx, holdClearKey{}, slug)
}

// holdGate refuses a launch of slug while a hold is in force. It reads no
// --no-budget-check.
func (e *cloudEnv) holdGate(ctx context.Context, slug string) error {
	repo, _ := diagnoseRepoName(e.lc, slug)
	return e.holdGateOf(ctx, slug, repo)
}

// holdGateOf is holdGate for a caller that knows the repository's name, which
// this machine's config may not list.
func (e *cloudEnv) holdGateOf(ctx context.Context, slug, repo string) error {
	if clear, ok := ctx.Value(holdClearKey{}).(string); ok && clear == slug {
		return nil
	}
	if e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return nil // budgetBackendOn refuses it, with the fix
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return err
	}
	holds, err := budget.ReadHolds(ctx, db, slug)
	if err != nil {
		line := safetext.Clip("whether new runs are on hold could not be read: "+oneLine(err.Error()), maxHoldLine)
		return orchestrator.TagDep(orchestrator.DepDatabase, remote(redactedError{err, line}))
	}
	now := budgetNow()
	h, scope := holds.InForce(now)
	if h == nil {
		return nil
	}
	what := "new runs"
	if scope == "repo" {
		what += " of " + cmp.Or(safetext.Strip(repo), "this repository")
	}
	line := strings.TrimSuffix(what+" are on hold: "+h.Text(now), ": ")
	return launchOnHold(errors.New(safetext.Clip(line, maxHoldLine)))
}

// holdGateNewRun is holdGateOf for a caller whose run may have launched already:
// that one is reported, not refused.
func (e *cloudEnv) holdGateNewRun(ctx context.Context, slug string, spec *task.Spec) error {
	err := e.holdGateOf(ctx, slug, spec.Repo)
	if err == nil {
		return nil
	}
	if l, lerr := existingLaunch(ctx, e, runstore.Open(e.bucket.Bucket, slug, spec.RunID), spec); lerr == nil && l != nil {
		return nil
	}
	return err
}
