package cli

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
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
	return errors.As(err, &held) && held.NewRuns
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

// scopedHold is one hold in force. slug and repo are a repository hold's; repo is
// "" where this machine's config does not list it.
type scopedHold struct {
	scope, slug, repo string
	hold              budget.Hold
}

// holdsInForce is every hold of a in force at now, the project's first.
func holdsInForce(lc *localcfg.Config, a budget.AllHolds, now time.Time) []scopedHold {
	var out []scopedHold
	if a.Global != nil && a.Global.InForce(now) {
		out = append(out, scopedHold{scope: "project", hold: *a.Global})
	}
	for _, k := range slices.Sorted(maps.Keys(a.Repos)) {
		if h := a.Repos[k]; h.InForce(now) {
			slug, err := budget.Unkey(k)
			if err != nil {
				slug = k
			}
			repo, _ := diagnoseRepoName(lc, slug)
			out = append(out, scopedHold{"repo", slug, repo, h})
		}
	}
	return out
}

// line says the hold in one line a person reads.
func (h scopedHold) line(now time.Time) string {
	what := "new runs"
	if h.scope == "repo" {
		what += " of " + cmp.Or(safetext.Strip(h.repo), safetext.Strip(h.slug), "this repository")
	}
	return safetext.Clip(strings.TrimSuffix(what+" are on hold: "+h.hold.Text(now), ": "), maxHoldLine)
}

// holdLiftFor is the command that lifts the hold of slug's repository, or the
// project's when slug is "". One this machine's config does not list is lifted
// from its own checkout, and where says which (a slug has 63 characters at most).
func holdLiftFor(lc *localcfg.Config, slug string) (command, where string) {
	if slug == "" {
		return holdLiftCommand(""), ""
	}
	if repo, ok := diagnoseRepoName(lc, slug); ok {
		return holdLiftCommand(repo), ""
	}
	return holdLiftCommand("") + " --repo", "in a checkout of " + safetext.Clip(safetext.Strip(slug), 63)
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
	return launchOnHold(errors.New(scopedHold{scope: scope, repo: repo, hold: *h}.line(now)))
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
