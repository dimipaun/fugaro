package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorLadderLauncher is the escalation ladder's launcher: a rebase or
// an escalate is the daemon's own follow-up, a review is `fugaro review`'s path,
// and the merge judge is a fresh launch read through merge.
type orchestratorLadderLauncher struct {
	base  *orchestratorLauncher
	merge orchestratorLadderMerge
}

var _ orchestrator.LadderLauncher = (*orchestratorLadderLauncher)(nil)

func (l *orchestratorLadderLauncher) LaunchLadder(ctx context.Context, req orchestrator.LadderRequest) error {
	w := req.Item
	switch req.Recipe {
	case orchestrator.RecipeRebase, orchestrator.RecipeEscalate, reviewOnlyRecipe, orchestrator.RecipeMergeJudge:
	default:
		return followUpRefused(userErr("the ladder cannot launch recipe %s for item %s", oneLine(req.Recipe), oneLine(w.ID)))
	}
	ctx = withServiceReadCache(withoutCheckout(ctx))
	fresh, err := l.base.forLaunch(ctx)
	if err != nil {
		return followUpBusy(err)
	}
	l = &orchestratorLadderLauncher{base: fresh, merge: l.merge}
	env := fresh.env
	slug, err := env.repoSlug(ctx, w.Repo, checkoutOf(ctx, w.Repo))
	if err != nil {
		return followUpBusy(err)
	}
	// Asked before anything that could refuse a run that already went.
	s := runstore.Open(env.bucket.Bucket, slug, req.RunID)
	planTask := w.PlanTask
	if req.Recipe == orchestrator.RecipeMergeJudge {
		planTask = ""
	}
	if prior, err := existingLaunch(ctx, env, s, &task.Spec{RunID: req.RunID, PlanTask: planTask}); err != nil {
		return followUpBusy(err)
	} else if prior != nil {
		return nil
	}
	if ctx, err = fresh.clearHold(ctx, w.Repo, planTask, req.RunID); err != nil {
		return followUpBusy(err)
	}
	if req.Recipe == orchestrator.RecipeMergeJudge {
		return l.judge(ctx, req, slug)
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
	follow := orchestrator.FollowUpRequest{Item: w, RunID: req.RunID, Spec: spec}
	if req.Recipe == orchestrator.RecipeEscalate {
		follow.Retry = true
		if follow.Own, err = l.ownRuns(ctx, w); err != nil {
			return followUpBusy(err)
		}
	}
	err = (&orchestratorFollowUpLauncher{base: &base}).LaunchFollowUp(ctx, follow)
	// The ladder has no 24h block for a wait, so what is refused for the item
	// itself must not read as one.
	var item *orchestrator.ItemRefused
	if errors.As(err, &item) {
		return followUpRefused(item)
	}
	return err
}

// ownRuns is every run the state records for w, from the node that carries it:
// two may hold an item of one ID, and the run tells them apart.
func (l *orchestratorLadderLauncher) ownRuns(ctx context.Context, w orchestrator.WorkItem) ([]string, error) {
	var state orchestrator.State
	for _, node := range l.base.nodes {
		s, _, err := node.Load(ctx)
		if err != nil {
			return nil, err
		}
		if it, ok := s.Item(w.ID); ok && it.RunID == w.RunID {
			state = s
			break
		}
	}
	own := itemRunIDs(state, w)
	if w.Escalation != nil {
		own = append(own, w.Escalation.RunID)
	}
	return own, nil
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

// ladderPlanErr sorts an error met while a run is planned: what the setup or the
// item says is refused at once, a hold or an outage is busy.
func ladderPlanErr(err error) error {
	var held *orchestrator.LaunchHeld
	err = holdForPool(err)
	if ExitCode(err) == ExitUserError && !errors.As(err, &held) && !errors.Is(err, errDifferentTask) {
		return followUpRefused(err)
	}
	return ladderStartErr(err)
}

// ladderStartErr sorts an error met while a run is started. Only what is known
// to last is refused: a start's user errors include a spent budget and a pull
// request a run is going on.
func ladderStartErr(err error) error {
	var item *orchestrator.ItemRefused
	switch {
	case errors.Is(err, errDifferentTask):
		return followUpRefused(staleRunID{err})
	case errors.As(err, &item):
		return followUpRefused(item)
	}
	return followUpBusy(holdForPool(tagLaunchError(err)))
}

// review launches one review of the pull request, in the review job. It carries
// none of the item's publications, so it publishes nothing.
func (l *orchestratorLadderLauncher) review(ctx context.Context, req orchestrator.LadderRequest, slug string, pr int, pins []string) (err error) {
	env, warn, w := l.base.env, l.base.stderr, req.Item
	// Holds off the daemon's binary handover, as Launch does.
	l.base.started.begin()
	defer l.base.started.done()
	defer func() {
		if held := l.base.refusedOverCutLaunch(ctx, w.Repo, req.RunID, err); held != nil {
			err = followUpBusy(held)
		}
	}()
	if err := errors.Join(checkReviewService(env), checkReviewJobAdmitted()); err != nil {
		return followUpRefused(err)
	}
	rr, err := resolveLaunchRecipe(ctx, env, env.repoProvider(w.Repo, checkoutOf(ctx, w.Repo)()), w.Repo, reviewOnlyRecipe, time.Now())
	if err != nil {
		return ladderPlanErr(err)
	}
	if rr.Recipe.Mode != recipe.ModeReview {
		return followUpRefused(userErr("the recipe %s is shadowed by one that is not a review; rename that one", reviewOnlyRecipe))
	}
	o := &runOptions{repo: w.Repo, pr: []int{pr}, runID: req.RunID, title: launchTitle(w.Title), planTask: w.PlanTask, contextRepos: pins}
	_, spec, err := reviewSpec(ctx, env, o, rr, "", 0, warn)
	if err != nil {
		return ladderPlanErr(err)
	}
	spec.Mode = recipe.ModeReview
	if err := spec.Validate(); err != nil {
		return followUpRefused(userErr("%v", err))
	}
	if err := checkReviewLaunch(ctx, env, w.Repo, slug, pr, spec, warn); err != nil {
		return followUpBusy(err)
	}
	if _, err := finishLaunch(ctx, env, o, slug, spec, false, false, warn, false); err != nil {
		return ladderStartErr(err)
	}
	return nil
}

// judge launches rung 3's judge: a fresh mode: evaluate run whose verdict is
// signed for the pull request, with the head's brief under its prefix before it
// starts. The item's context, publications and plan task are left out, because
// the judge reads its brief alone.
func (l *orchestratorLadderLauncher) judge(ctx context.Context, req orchestrator.LadderRequest, slug string) (err error) {
	base, w := *l.base, req.Item
	// Holds off the daemon's binary handover, as Launch does.
	base.started.begin()
	defer base.started.done()
	repo, _, pr, err := l.merge.ladderPR(ctx, w)
	switch {
	case err != nil && !errors.Is(err, runstore.ErrNotFound):
		return followUpBusy(remote(err))
	case pr == 0:
		return followUpRefused(userErr("no run of item %s names a pull request", oneLine(w.ID)))
	}
	brief, err := l.brief(ctx, w, repo, pr, req.HeadSHA)
	if err != nil {
		return err
	}
	defer func() {
		if held := base.refusedOverCutLaunch(ctx, w.Repo, req.RunID, err); held != nil {
			err = followUpBusy(held)
		}
	}()
	base.judgePR = pr
	spec := orchestrator.Spec{ItemID: w.ID, Repo: w.Repo, Recipe: req.Recipe, Title: w.Title}
	_, ts, err := base.prepare(ctx, spec, fmt.Sprintf("Judge pull request #%d at %s.", pr, req.HeadSHA), req.RunID)
	if err != nil {
		return ladderStartErr(err)
	}
	store := runstore.Open(base.env.bucket.Bucket, slug, req.RunID)
	if err := store.PutFile(ctx, runstore.MergeJudgeInputName, brief, "application/json"); err != nil {
		return followUpBusy(remote(err))
	}
	if _, err := launchRun(ctx, base.env, slug, ts, time.Now()); err != nil {
		return ladderStartErr(err)
	}
	return nil
}

// brief is the judge's brief at head, from the same reads and builder MergeAt
// compares the signed digest with.
func (l *orchestratorLadderLauncher) brief(ctx context.Context, w orchestrator.WorkItem, repo string, pr int, head string) ([]byte, error) {
	prov, err := l.merge.provider(ctx, repo)
	if err != nil {
		return nil, followUpBusy(err)
	}
	info, err := prov.PullRequest(ctx, pr)
	if err != nil {
		return nil, followUpBusy(err)
	}
	if info.State != gitprov.PROpen {
		return nil, followUpRefused(userErr("PR #%d is not open", pr))
	}
	if err := gitprov.CheckExpectedHead(info.HeadSHA, head); err != nil {
		return nil, followUpBusy(err)
	}
	reader, ok := prov.(gitprov.PRChangesReader)
	if !ok {
		return nil, followUpRefused(userErr("the host of %s lists no changed files, so there is nothing to judge", oneLine(repo)))
	}
	changes, err := reader.PRChanges(ctx, pr, head)
	if err != nil {
		return nil, followUpBusy(err)
	}
	review, err := l.merge.reviewAt(ctx, w, pr, head)
	if err != nil {
		return nil, followUpBusy(err)
	}
	if !review.Scored {
		return nil, followUpRefused(userErr("PR #%d has no verified review at %s", pr, head))
	}
	rules, err := l.merge.rulesOf(ctx, repo)
	if err != nil {
		return nil, followUpBusy(err)
	}
	if len(rules.Rules) == 0 {
		return nil, followUpRefused(userErr("%s has no merge rules: add merge.rules to its fugaro.yaml", oneLine(repo)))
	}
	data, err := mergeBrief(rules.Rules, pr, head, changes, review.Brief)
	if err != nil {
		return nil, followUpRefused(err)
	}
	return data, nil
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
