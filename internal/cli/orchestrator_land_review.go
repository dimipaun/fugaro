// The daemon's signed review (D4980): the review run of a pull request the
// landing gates send to one, and the check of what that run signed.

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// LandReview is orchestrator.LandHost's: ask's review, once verified.
func (l *orchestratorLand) LandReview(ctx context.Context, ask orchestrator.ReviewAsk) (orchestrator.LandReview, error) {
	slug, err := l.slugOf(ctx, ask.Repo)
	if err != nil {
		return orchestrator.LandReview{}, fmt.Errorf("%w: %w", orchestrator.ErrReviewUnread, err)
	}
	art, err := verifyDaemonReview(ctx, l.lc, l.identity, l.bucket, ask.RunID, slug, ask.PR, ask.HeadSHA, ask.Base, string(ask.TaskDigest))
	switch {
	case errors.Is(err, runner.ErrReviewVerifyUnavailable):
		err = fmt.Errorf("%w: %w", orchestrator.ErrReviewUnread, err)
	case errors.Is(err, runner.ErrReviewMoved):
		err = fmt.Errorf("%w: %w", orchestrator.ErrReviewMoved, err)
	}
	if err != nil {
		return orchestrator.LandReview{}, err
	}
	return orchestrator.LandReview{RunID: art.ReviewRun, HeadSHA: art.HeadSHA, Base: art.Base, Verdict: art.Verdict}, nil
}

// reviewTask is the task of a review of o's one pull request, which publishes
// nothing, for the landing step and the ladder alike. Its errors are sorted: what
// the setup or the recipe says is refused, the rest is busy.
func (l *orchestratorLauncher) reviewTask(ctx context.Context, o *runOptions, slug string) (*task.Spec, error) {
	if err := errors.Join(checkReviewService(l.env), checkReviewJobAdmitted()); err != nil {
		return nil, followUpRefused(err)
	}
	rr, err := resolveLaunchRecipe(ctx, l.env, l.env.repoProvider(o.repo, checkoutOf(ctx, o.repo)()), o.repo, reviewOnlyRecipe, time.Now())
	if err != nil {
		return nil, ladderPlanErr(err)
	}
	if rr.Recipe.Mode != recipe.ModeReview {
		return nil, followUpRefused(userErr("the recipe %s is shadowed by one that is not a review; rename that one", reviewOnlyRecipe))
	}
	_, ts, err := reviewSpec(ctx, l.env, o, rr, "", 0, l.stderr)
	if err != nil {
		return nil, ladderPlanErr(err)
	}
	ts.Mode = recipe.ModeReview
	if err := ts.Validate(); err != nil {
		return nil, followUpRefused(userErr("%v", err))
	}
	if err := checkReviewLaunch(ctx, l.env, o.repo, slug, o.pr[0], ts, l.stderr); err != nil {
		return nil, followUpBusy(err)
	}
	return ts, nil
}

// storeReview stores the task of the landing step's review and starts nothing.
func (l *orchestratorLauncher) storeReview(ctx context.Context, spec orchestrator.Spec, runID string) (orchestrator.StoredTask, error) {
	var none orchestrator.StoredTask
	slug, err := l.env.repoSlug(ctx, spec.Repo, checkoutOf(ctx, spec.Repo))
	if err != nil {
		return none, err
	}
	if err := l.pausedOn(ctx, slug, spec, runID); err != nil {
		return none, err
	}
	// With no title of its own it is named for its pull request.
	o := &runOptions{repo: spec.Repo, pr: []int{spec.PR}, runID: runID, planTask: spec.PlanTask}
	ts, err := l.reviewTask(ctx, o, slug)
	if err != nil {
		return none, err
	}
	ts.ContextRepos = spec.Context
	s, err := l.gateAndStore(ctx, o, slug, ts)
	if err != nil {
		return none, ladderStartErr(err)
	}
	return taskStored(ctx, s, ts)
}

// pausedOn refuses a review beside a run that suspended itself on the pull
// request, which checkReviewLaunch reads as ended.
func (l *orchestratorLauncher) pausedOn(ctx context.Context, slug string, spec orchestrator.Spec, runID string) error {
	var busy busyFollowUp
	if _, err := resolvePR(ctx, l.env, spec.Repo, slug, spec.PR, runID, false, io.Discard); errors.As(err, &busy) {
		return followUpBusy(busy)
	}
	return nil
}
