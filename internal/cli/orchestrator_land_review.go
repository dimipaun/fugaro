// The daemon's signed review (D4980): the review run of a pull request the
// landing gates send to one, and the check of what that run signed.

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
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
	var issues []string
	for _, is := range art.Issues {
		issues = append(issues, judgedText(fmt.Sprintf("%s, %s: %s %s", is.Severity, is.File, is.Summary, is.Fix)))
	}
	return orchestrator.LandReview{RunID: art.ReviewRun, HeadSHA: art.HeadSHA, Base: art.Base, Verdict: art.Verdict,
		Clean: !slices.ContainsFunc(art.Issues, func(is runner.ReviewIssue) bool { return is.Severity != "minor" }), Issues: issues}, nil
}

// reviewTask is the task of a review of o's one pull request, which publishes
// nothing, for the landing step. Its errors are sorted: what
// the setup or the recipe says is refused, the rest is busy.
func (l *orchestratorLauncher) reviewTask(ctx context.Context, o *runOptions, slug string) (*task.Spec, error) {
	if err := errors.Join(checkReviewService(l.env), checkReviewJobAdmitted()); err != nil {
		return nil, followUpRefused(err)
	}
	rr, err := resolveLaunchRecipe(ctx, l.env, l.env.repoProvider(o.repo, checkoutOf(ctx, o.repo)()), o.repo, reviewOnlyRecipe, time.Now())
	if err != nil {
		return nil, reviewPlanErr(err)
	}
	if rr.Recipe.Mode != recipe.ModeReview {
		return nil, followUpRefused(userErr("the recipe %s is shadowed by one that is not a review; rename that one", reviewOnlyRecipe))
	}
	_, ts, err := reviewSpec(ctx, l.env, o, rr, "", 0, l.stderr)
	if err != nil {
		return nil, reviewPlanErr(err)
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
	if o.reviewOf, o.ref, err = l.recordedReviewSpec(ctx, spec, slug); err != nil {
		return none, reviewPlanErr(err)
	}
	ts, err := l.reviewTask(ctx, o, slug)
	if err != nil {
		return none, err
	}
	// For a file that names no base: the run holds its ref to the resolved one.
	ts.BaseBranch = specBaseBranch(ts.Ref)
	ts.ContextRepos = spec.Context
	s, err := l.gateAndStore(ctx, o, slug, ts)
	if err != nil {
		return none, reviewStartErr(err)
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

// taskRewritten is a stored task that is not the one the daemon wrote.
type taskRewritten struct{ error }

func (e taskRewritten) Unwrap() error { return e.error }

// recordedRun is what the daemon's state says of one run.
type recordedRun struct {
	orchestrator.Intent
	repo string
	node int
}

// sameItem is false for two nodes' items of one ID: each node has its own.
func (r recordedRun) sameItem(o recordedRun) bool {
	return r.node == o.node && orchestrator.IntentItem(r.ID) == orchestrator.IntentItem(o.ID)
}

// recordedRuns is every run the daemon's nodes name that works on a pull request.
func (l *orchestratorLauncher) recordedRuns(ctx context.Context) (map[string]recordedRun, error) {
	runs := map[string]recordedRun{}
	for n, node := range l.nodes {
		s, _, err := node.Load(ctx)
		if err != nil {
			return nil, remote(err)
		}
		for _, it := range s.Intents {
			if it.Judges() || it.Kind == orchestrator.IntentLand || it.Outcome == orchestrator.OutcomeAbandoned {
				continue
			}
			w, _ := s.Item(orchestrator.IntentItem(it.ID))
			runs[it.RunID] = recordedRun{it, w.Repo, n}
		}
	}
	return runs, nil
}

// recordedTask is the stored task of a run, held to the digest its intent names:
// any run of the repository may have written another there.
func (l *orchestratorLauncher) recordedTask(ctx context.Context, slug string, it recordedRun) (*task.Spec, error) {
	ts, digest, err := runstore.Open(l.env.bucket.Bucket, slug, it.RunID).ReadTaskDigest(ctx)
	switch {
	case err != nil && !errors.Is(err, runstore.ErrNotFound) && !corruptObject(err):
		return nil, remote(err)
	case err != nil || digest != string(it.TaskDigest):
		return nil, taskRewritten{userErr("the task of run %s is gone or was changed after its launch: review the pull request by hand", task.ShortRun(it.RunID))}
	}
	return ts, nil
}

// recordedReviewSpec is what the landing step's review judges against: the tasks
// of the pull request's runs as the daemon wrote them. Which runs those are is
// read from the daemon's state and from those tasks, never from a run's record. The
// branch is the base that the daemon recorded for the run that opened it.
func (l *orchestratorLauncher) recordedReviewSpec(ctx context.Context, spec orchestrator.Spec, slug string) (*task.ReviewSpec, string, error) {
	runs, err := l.recordedRuns(ctx)
	if err != nil {
		return nil, "", err
	}
	read := func(id string) (*task.Spec, error) {
		it, ok := runs[id]
		switch {
		case !ok:
			return nil, userErr("the orchestrator did not start run %s of the pull request: review it by hand", task.ShortRun(id))
		case it.TaskDigest == "":
			return nil, userErr("run %s is from before Fugaro recorded its task: review the pull request by hand", task.ShortRun(id))
		}
		return l.recordedTask(ctx, slug, it)
	}
	last, err := read(spec.Reviews)
	if err != nil {
		return nil, "", err
	}
	root, rootID := last, spec.Reviews
	if runs[spec.Reviews].PR != 0 {
		rootID, _ = task.BranchRunID(last.Branch)
		if root, err = read(rootID); err != nil {
			return nil, "", err
		}
		// The branch came from a run's record when the follow-up was launched.
		if !runs[rootID].sameItem(runs[spec.Reviews]) {
			return nil, "", userErr("run %s is another item's: review the pull request by hand", task.ShortRun(rootID))
		}
	}
	for id, it := range runs {
		// One that states a kind and no digest was refused before it started.
		unstarted := it.Kind != "" && it.TaskDigest == ""
		if it.PR != spec.PR || !strings.EqualFold(it.repo, spec.Repo) || unstarted {
			continue
		}
		if _, err := read(id); err != nil {
			return nil, "", err
		}
	}
	rs := runReviewSpec(rootID, root)
	// A later run of the same brief has nothing more to say; one that adds to it has.
	if said := clipReviewSpecText(redact.Text(last.PersonText(), nil)); rs.Source == task.ReviewSpecRun && said != rs.Text {
		rs.Followup = said
	}
	return rs, runs[rootID].Base, nil
}

// reviewPlanErr sorts an error met while a run is planned: what the setup or the
// item says is refused at once, a hold or an outage is busy.
func reviewPlanErr(err error) error {
	var held *orchestrator.LaunchHeld
	err = holdForPool(err)
	if ExitCode(err) == ExitUserError && !errors.As(err, &held) && !errors.Is(err, errDifferentTask) {
		return followUpRefused(err)
	}
	return reviewStartErr(err)
}

// reviewStartErr sorts an error met while a run is started. Only what is known
// to last is refused: a start's user errors include a spent budget and a pull
// request a run is going on.
func reviewStartErr(err error) error {
	var item *orchestrator.ItemRefused
	switch {
	case errors.Is(err, errDifferentTask):
		return followUpRefused(err)
	case errors.As(err, &item):
		return followUpRefused(item)
	}
	return followUpBusy(holdForPool(tagLaunchError(err)))
}
