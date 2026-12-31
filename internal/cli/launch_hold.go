package cli

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/identitywire"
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
	return userErr("%w", &orchestrator.LaunchHeld{By: launchHoldBy, Err: err, CycleGoesOn: true})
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
		line := safetext.Clip("nothing started: whether new runs are on hold could not be read: "+oneLine(err.Error()), maxHoldLine)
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
