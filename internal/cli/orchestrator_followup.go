package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorFollowUpLauncher is the daemon's follow-up launch: the item
// launcher's own path, on the chain `fugaro run --pr` resolves.
type orchestratorFollowUpLauncher struct{ base *orchestratorLauncher }

var _ orchestrator.FollowUpLauncher = (*orchestratorFollowUpLauncher)(nil)

func (f *orchestratorFollowUpLauncher) LaunchFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) (err error) {
	if req.Spec.PR <= 0 {
		return followUpRefused(userErr("the follow-up of item %s names no pull request", oneLine(req.Spec.ItemID)))
	}
	l := *f.base
	ctx = withServiceReadCache(withoutCheckout(ctx))
	slug, err := l.env.repoSlug(req.Spec.Repo, checkoutOf(ctx, req.Spec.Repo))
	if err != nil {
		// Busy, so a repository gone from the local config reaches the 24h block.
		return followUpBusy(err)
	}
	defer func() {
		if held := l.refusedOverCutLaunch(ctx, req.Spec.Repo, req.RunID, err); held != nil {
			err = followUpBusy(held)
		}
	}()
	s := runstore.Open(l.env.bucket.Bucket, slug, req.RunID)
	stored, err := s.ReadTask(ctx)
	switch {
	case errors.Is(err, runstore.ErrNotFound):
		stored = nil
	case err != nil:
		return followUpBusy(remote(err))
	}
	// Asked before resolvePR, which would refuse a started run for the branch
	// lock it holds itself.
	if started, err := followUpStarted(ctx, l.env, s, slug, &task.Spec{RunID: req.RunID, PlanTask: req.Spec.PlanTask}, stored); err != nil {
		return followUpBusy(err)
	} else if started {
		return nil
	}
	l.chain, err = resolvePR(ctx, l.env, req.Spec.Repo, slug, req.Spec.PR, req.RunID, false, l.stderr)
	if err != nil {
		var ee *ExitError
		var busy busyFollowUp
		if !errors.As(err, &busy) && errors.As(err, &ee) && ee.Code == ExitUserError {
			return followUpRefused(err)
		}
		return followUpBusy(err)
	}
	// createTask keeps the stored task, so one whose chain has moved would be
	// refused as "a different task" on every re-issue.
	if stored != nil && (stored.Branch != l.chain.Branch || stored.PR != req.Spec.PR || stored.PreviousRun != l.chain.Previous.RunID) {
		return followUpRefused(staleRunID{userErr("PR #%d was updated since run %s was stored", req.Spec.PR, task.ShortRun(req.RunID))})
	}
	if stored != nil && stored.PreviousRunNewest && !l.chain.PreviousNewest {
		// A newer run stays newer, while a doubt of the listing passes by itself.
		if newest := l.chain.Runs[0]; newest.RunID != l.chain.Previous.RunID {
			return followUpRefused(staleRunID{userErr("run %s on PR #%d is newer than the one run %s follows", task.ShortRun(newest.RunID), req.Spec.PR, task.ShortRun(req.RunID))})
		}
		return followUpBusy(userErr("a run on PR #%d may be newer than the one run %s follows", req.Spec.PR, task.ShortRun(req.RunID)))
	}
	// A failed launch is asked again, and blocked after 24h, rather than
	// failing every cycle for ever.
	_, err = l.Launch(ctx, req.Spec, req.RunID)
	if errors.Is(err, errDifferentTask) {
		err = staleRunID{err}
	}
	if err != nil && !errors.Is(err, orchestrator.ErrFollowUpRefused) {
		return followUpBusy(err)
	}
	return err
}

// followUpStarted reports whether run already launched, or holds the lock of
// the branch its stored task names. run carries what a backfilled launch.json
// records.
func followUpStarted(ctx context.Context, env *cloudEnv, s *runstore.Store, slug string, run *task.Spec, stored *task.Spec) (bool, error) {
	prior, err := existingLaunch(ctx, env, s, run)
	if err != nil || prior != nil || stored == nil {
		return prior != nil, err
	}
	data, _, err := env.bucket.Read(ctx, lock.Key(slug, stored.Branch))
	if err != nil {
		if errors.Is(err, blobx.ErrNotExist) {
			return false, nil
		}
		return false, remote(err)
	}
	var h lock.Holder
	return json.Unmarshal(data, &h) == nil && h.RunID == run.RunID, nil
}

func followUpRefused(err error) error {
	return fmt.Errorf("%w: %w", orchestrator.ErrFollowUpRefused, err)
}

// staleRunID marks a refusal over the task a run ID already holds, for a run
// that never started. It reads and exits as the error it wraps.
type staleRunID struct{ error }

func (s staleRunID) Unwrap() error        { return s.error }
func (s staleRunID) Is(target error) bool { return target == orchestrator.ErrStaleRunID }

// busyFollowUp marks a refusal of resolvePR's that passes by itself, or that a
// read could not settle. It reads and exits as the error it wraps.
type busyFollowUp struct{ error }

func (b busyFollowUp) Unwrap() error { return b.error }

func followUpBusy(err error) error {
	return fmt.Errorf("%w: %w", orchestrator.ErrFollowUpBusy, err)
}

// followUpFields puts the chain and the release bump into the item's task, with
// the refusals `fugaro run --pr` makes over the recipe.
func followUpFields(ts *task.Spec, spec orchestrator.Spec, c *prChain) error {
	ts.Branch, ts.PR, ts.PreviousRun = c.Branch, spec.PR, c.Previous.RunID
	ts.PreviousRunNewest = c.PreviousNewest
	ts.BaseBranch = specBaseBranch(c.Ref)
	for _, b := range spec.ReleaseBump {
		ts.ReleaseBump = append(ts.ReleaseBump, task.ReleaseBump{Name: b.Name})
	}
	var name string
	if ts.Recipe != nil {
		name = ts.Recipe.Name
	}
	if c.PrevReport {
		return followUpRefused(refuseReportFollowUp(name))
	}
	if ts.Recipe != nil && ts.Recipe.YAML != "" {
		rcp, err := parseRecipeAt([]byte(ts.Recipe.YAML), name, "the recipe "+name)
		if err == nil {
			err = errors.Join(refuseFollowUpReviewMode(rcp, name), refuseFollowUpArtifactMode(rcp, name), refuseFollowUpReportMode(rcp, name))
		}
		if err != nil {
			return followUpRefused(err)
		}
	}
	if err := ts.Validate(); err != nil {
		return userErr("%v", err)
	}
	return nil
}
