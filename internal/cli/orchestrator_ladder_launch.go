package cli

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorLadderLauncher is the escalation ladder's launcher: a rebase or
// an escalate is the daemon's own follow-up, a review is `fugaro review`'s path.
type orchestratorLadderLauncher struct{ base *orchestratorLauncher }

var _ orchestrator.LadderLauncher = (*orchestratorLadderLauncher)(nil)

func (l *orchestratorLadderLauncher) LaunchLadder(ctx context.Context, req orchestrator.LadderRequest) error {
	w := req.Item
	switch req.Recipe {
	case orchestrator.RecipeRebase, orchestrator.RecipeEscalate, reviewOnlyRecipe:
	default:
		return followUpRefused(userErr("the ladder cannot launch recipe %s for item %s", oneLine(req.Recipe), oneLine(w.ID)))
	}
	env := l.base.env
	ctx = withServiceReadCache(withoutCheckout(ctx))
	slug, err := env.repoSlug(w.Repo, checkoutOf(ctx, w.Repo))
	if err != nil {
		return followUpBusy(err)
	}
	// Asked before anything that could refuse a run that already went.
	s := runstore.Open(env.bucket.Bucket, slug, req.RunID)
	if prior, err := existingLaunch(ctx, env, s, &task.Spec{RunID: req.RunID, PlanTask: w.PlanTask}); err != nil {
		return followUpBusy(err)
	} else if prior != nil {
		return nil
	}
	pr, err := ladderPR(ctx, env, slug, w)
	if err != nil {
		return followUpBusy(remote(err))
	}
	if pr == 0 {
		return followUpRefused(userErr("no run of item %s names a pull request", oneLine(w.ID)))
	}
	// An @item: entry and publications_from are pinned from the node's other
	// items, which a request does not carry.
	if len(w.PublicationsFrom) > 0 {
		return followUpRefused(userErr("item %s takes publications_from, which the ladder cannot pin", oneLine(w.ID)))
	}
	pins, err := l.pins(ctx, w)
	if err != nil {
		return err
	}
	if req.Recipe == reviewOnlyRecipe {
		return l.review(ctx, req, slug, pr, pins)
	}
	spec := orchestrator.SpecOf(w)
	spec.Recipe, spec.PR, spec.Context = req.Recipe, pr, pins
	base := *l.base
	base.engine = req.Engine
	err = (&orchestratorFollowUpLauncher{base: &base}).LaunchFollowUp(ctx, orchestrator.FollowUpRequest{Item: w, RunID: req.RunID, Spec: spec})
	// The ladder has no 24h block for a wait, so what is refused for the item
	// itself must not read as one.
	var item *orchestrator.ItemRefused
	if errors.As(err, &item) {
		return followUpRefused(item)
	}
	return err
}

// pins is the item's context as a task holds it: a ref pinned to its commit.
func (l *orchestratorLadderLauncher) pins(ctx context.Context, w orchestrator.WorkItem) ([]string, error) {
	var out []string
	for _, entry := range w.Context {
		repo, ref, id, err := orchestrator.ContextEntry(entry)
		if err != nil {
			return nil, followUpRefused(err)
		}
		if id != "" {
			return nil, followUpRefused(userErr("item %s reads another item's head, which the ladder cannot pin", oneLine(w.ID)))
		}
		if ref != "" && task.ContextEntryProblem(repo+"@"+ref) != "" {
			if ref, err = l.base.PinRef(ctx, w.Repo, repo, ref); err != nil {
				if ExitCode(err) == ExitUserError {
					return nil, followUpRefused(err)
				}
				return nil, followUpBusy(err)
			}
		}
		if ref != "" {
			repo += "@" + ref
		}
		out = append(out, repo)
	}
	return out, nil
}

// review launches one review of the pull request, in the review job.
func (l *orchestratorLadderLauncher) review(ctx context.Context, req orchestrator.LadderRequest, slug string, pr int, pins []string) error {
	env, warn, w := l.base.env, l.base.stderr, req.Item
	if len(w.Publish) > 0 {
		return followUpRefused(userErr("item %s declares publications, which a review run cannot carry", oneLine(w.ID)))
	}
	if err := errors.Join(checkReviewService(env), checkReviewJobAdmitted()); err != nil {
		return followUpRefused(err)
	}
	rr, err := resolveLaunchRecipe(ctx, env, env.repoProvider(w.Repo, checkoutOf(ctx, w.Repo)()), w.Repo, reviewOnlyRecipe, time.Now())
	if err != nil {
		return followUpBusy(err)
	}
	if rr.Recipe.Mode != recipe.ModeReview {
		return followUpRefused(userErr("the recipe %s is shadowed by one that is not a review; rename that one", reviewOnlyRecipe))
	}
	o := &runOptions{repo: w.Repo, pr: []int{pr}, runID: req.RunID, title: launchTitle(w.Title), planTask: w.PlanTask, contextRepos: pins}
	_, spec, err := reviewSpec(ctx, env, o, rr, "", 0, warn)
	if err != nil {
		return followUpBusy(err)
	}
	spec.Mode = recipe.ModeReview
	if err := spec.Validate(); err != nil {
		return followUpRefused(userErr("%v", err))
	}
	if err := checkReviewLaunch(ctx, env, w.Repo, slug, pr, spec, warn); err != nil {
		return followUpBusy(err)
	}
	if _, err := finishLaunch(ctx, env, o, slug, spec, false, false, warn, false); err != nil {
		return followUpBusy(err)
	}
	return nil
}

// ladderPR is the pull request of the item's newest run that names one, or 0.
func ladderPR(ctx context.Context, env *cloudEnv, slug string, w orchestrator.WorkItem) (int, error) {
	ids := []string{w.RunID}
	if w.Escalation != nil {
		ids = append(ids, w.Escalation.RunID)
	}
	// A run id starts with its mint time.
	slices.Sort(ids)
	slices.Reverse(ids)
	for _, id := range ids {
		if id == "" {
			continue
		}
		rec, err := runstore.Open(env.bucket.Bucket, slug, id).ReadRecord(ctx)
		if errors.Is(err, runstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if rec.PR != nil && rec.PR.Number > 0 {
			return rec.PR.Number, nil
		}
	}
	return 0, nil
}
