package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorFollowUpLauncher is the daemon's follow-up launch: the item
// launcher's own path, on the chain `fugaro run --pr` resolves.
type orchestratorFollowUpLauncher struct{ base *orchestratorLauncher }

var (
	_ orchestrator.FollowUpLauncher = (*orchestratorFollowUpLauncher)(nil)
	_ orchestrator.FollowUpPreparer = (*orchestratorFollowUpLauncher)(nil)
)

func (f *orchestratorFollowUpLauncher) LaunchFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) error {
	if req.Spec.JustStored {
		// Its task was stored a moment ago, over every check below.
		_, err := f.base.attempt(ctx, req.Spec, req.RunID, true)
		return followUpAttemptErr(err)
	}
	_, err := f.follow(ctx, req, true)
	return err
}

// PrepareFollowUp is every step of LaunchFollowUp but the start.
func (f *orchestratorFollowUpLauncher) PrepareFollowUp(ctx context.Context, req orchestrator.FollowUpRequest) (orchestrator.StoredTask, error) {
	return f.follow(ctx, req, false)
}

func (f *orchestratorFollowUpLauncher) follow(ctx context.Context, req orchestrator.FollowUpRequest, start bool) (named orchestrator.StoredTask, err error) {
	if req.Spec.PR <= 0 {
		return named, followUpRefused(userErr("the follow-up of item %s names no pull request", oneLine(req.Spec.ItemID)))
	}
	ctx = withServiceReadCache(withoutCheckout(ctx))
	l, err := f.base.forLaunch(ctx)
	if err != nil {
		// Held, not busy: a config nobody could read must not block the item at 24h.
		return named, err
	}
	slug, err := l.env.repoSlug(ctx, req.Spec.Repo, checkoutOf(ctx, req.Spec.Repo))
	if err != nil {
		// Busy, so a repository gone from the local config reaches the 24h block.
		return named, followUpBusy(err)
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
		return named, followUpBusy(remote(err))
	}
	// Asked before resolvePR, which would refuse a started run for the branch
	// lock it holds itself.
	if started, err := followUpStarted(ctx, l.env, s, slug, &task.Spec{RunID: req.RunID, PlanTask: req.Spec.PlanTask}, stored); err != nil {
		return named, followUpBusy(err)
	} else if started {
		return named, nil
	}
	if req.Spec.TaskDigest != "" {
		// Before the chain, where a replacement nothing started is the newer run.
		if err := refuseMarked(ctx, s, req.RunID); err != nil {
			return named, followUpAttemptErr(err)
		}
	}
	if ctx, err = l.clearHold(ctx, req.Spec.Repo, req.Spec.PlanTask, req.RunID); err != nil {
		return named, followUpBusy(err)
	}
	l.chain, err = resolvePR(ctx, l.env, req.Spec.Repo, slug, req.Spec.PR, req.RunID, false, l.stderr)
	if err != nil {
		var ee *ExitError
		var busy busyFollowUp
		if !errors.As(err, &busy) && errors.As(err, &ee) && ee.Code == ExitUserError {
			return named, followUpRefused(err)
		}
		return named, followUpBusy(err)
	}
	info, err := l.hostPR(ctx, req.Spec.Repo, req.Spec.PR)
	if err != nil {
		return named, err
	}
	// The chain's branch is the runs' own word, and its run is whose brief a
	// review of this pull request is held to.
	if info.SourceBranch != l.chain.Branch {
		return named, followUpRefused(userErr("PR #%d is on branch %s, not the one its runs recorded: continue it by hand", req.Spec.PR, oneLine(info.SourceBranch)))
	}
	if req.Retry {
		if err := l.checkUntouched(ctx, slug, req, info.HeadSHA); err != nil {
			return named, err
		}
	}
	// createTask keeps the stored task, so one whose chain has moved would be
	// refused as "a different task" on every re-issue.
	if stored != nil && (stored.Branch != l.chain.Branch || stored.PR != req.Spec.PR || stored.PreviousRun != l.chain.Previous.RunID) {
		return named, followUpRefused(staleRunID{userErr("PR #%d was updated since run %s was stored", req.Spec.PR, task.ShortRun(req.RunID))})
	}
	if stored != nil && stored.PreviousRunNewest && !l.chain.PreviousNewest {
		// A newer run stays newer, while a doubt of the listing passes by itself.
		if newest := l.chain.newest(); newest.RunID != l.chain.Previous.RunID {
			return named, followUpRefused(staleRunID{userErr("run %s on PR #%d is newer than the one run %s follows", task.ShortRun(newest.RunID), req.Spec.PR, task.ShortRun(req.RunID))})
		}
		return named, followUpBusy(userErr("a run on PR #%d may be newer than the one run %s follows", req.Spec.PR, task.ShortRun(req.RunID)))
	}
	if req.Spec.TaskDigest != "" && (stored == nil || stored.Ref != l.chain.Ref || stored.BaseBranch != specBaseBranch(l.chain.Ref)) {
		return named, followUpRefused(staleRunID{userErr("PR #%d is on another base since run %s was stored", req.Spec.PR, task.ShortRun(req.RunID))})
	}
	named, err = l.attempt(ctx, req.Spec, req.RunID, start)
	return named, followUpAttemptErr(err)
}

// followUpAttemptErr sorts what an attempt came to. A failed launch is asked
// again, and blocked after 24h, rather than failing every cycle for ever.
func followUpAttemptErr(err error) error {
	if errors.Is(err, errDifferentTask) {
		err = staleRunID{err}
	}
	// A stale task is the daemon's to replace, so its 24h limit does not end it.
	if err != nil && !errors.Is(err, orchestrator.ErrFollowUpRefused) && !errors.Is(err, orchestrator.ErrStaleTask) {
		return followUpBusy(err)
	}
	return err
}

// hostLag is how long after a run ended its host may still answer the head from
// before the run's push. A refusal is final, so a mismatch waits it out.
const hostLag = 5 * time.Minute

// hostPR is the pull request as its host has it. What it cannot read is busy.
func (l *orchestratorLauncher) hostPR(ctx context.Context, repo string, pr int) (gitprov.PRInfo, error) {
	if l.pullRequest == nil {
		return gitprov.PRInfo{}, followUpBusy(userErr("this daemon has no host to read PR #%d from", pr))
	}
	info, err := l.pullRequest(ctx, repo, pr)
	switch {
	case err != nil:
		return info, followUpBusy(shortErr{fmt.Sprintf("PR #%d could not be read", pr), err})
	case info.SourceBranch == "":
		return info, followUpBusy(userErr("the host named no branch for PR #%d", pr))
	}
	return info, nil
}

// checkUntouched refuses a retry on a pull request that moved on: the newest run
// that worked on it is not the item's, or its head is neither one a run pushed
// nor the one the approval's first attempt started from. What it cannot read is
// busy, never a launch over a person's commit.
func (l *orchestratorLauncher) checkUntouched(ctx context.Context, slug string, req orchestrator.FollowUpRequest, head string) error {
	pr := req.Spec.PR
	busy := func(format string, a ...any) error { return followUpBusy(userErr(format, a...)) }
	for _, row := range l.chain.Runs {
		if row.Status == runview.StatusUnlaunched || cancelledUnstarted(row) {
			continue
		}
		spec, err := readTask(ctx, l.env, slug, row.RunID)
		if err != nil {
			return followUpBusy(shortErr{fmt.Sprintf("the task of run %s on PR #%d could not be read", task.ShortRun(row.RunID), pr), err})
		}
		if spec.Mode == recipe.ModeReview || spec.Mode == recipe.ModeEvaluate {
			continue
		}
		own, err := ownRun(ctx, l.env, slug, row.RunID, req.Own)
		if err != nil {
			return followUpBusy(shortErr{fmt.Sprintf("the task run %s on PR #%d resumes could not be read", task.ShortRun(row.RunID), pr), err})
		}
		// The state names the item's last ladder run alone. Two nodes may each hold
		// an item of this ID, but a run logged for either on this pull request is
		// this daemon's and nobody else's.
		if !own && l.ladderRuns != nil {
			logged, err := l.ladderRuns(ctx, req.Item.ID)
			if err == nil {
				own, err = ownRun(ctx, l.env, slug, row.RunID, logged)
			}
			if err != nil {
				return followUpBusy(shortErr{"the ladder's log could not be read", err})
			}
		}
		if !own {
			return followUpRefused(userErr("run %s on PR #%d is not this item's; continue it with fugaro run --pr %d", task.ShortRun(row.RunID), pr, pr))
		}
		break
	}
	lagging := false
	if head == "" {
		return busy("the host named no head for PR #%d", pr)
	}
	atHead := func(sha string) bool { return gitprov.SameCommit(sha, head) }
	for _, row := range l.chain.Runs {
		rec, err := readRunRecord(ctx, runstore.Open(l.env.bucket.Bucket, slug, row.RunID))
		// A run that pushed nothing it knows of counts only for a push that landed
		// after it stopped looking.
		if !row.Pushed && (errors.Is(err, runstore.ErrNotFound) || err == nil && !slices.ContainsFunc(rec.CutPushes(), atHead)) {
			continue
		}
		if err != nil {
			return followUpBusy(shortErr{fmt.Sprintf("the record of run %s on PR #%d could not be read", task.ShortRun(row.RunID), pr), err})
		}
		if row.RunID == l.chain.Previous.RunID {
			lagging = rec.FinishedAt != nil && time.Since(*rec.FinishedAt) < hostLag
		}
		heads := append(rec.CutPushes(), rec.PushedHead, rec.PushingHead)
		if row.Pushed && rec.PushedHead == "" && rec.PushingHead == "" {
			return busy("run %s on PR #%d recorded no head", task.ShortRun(row.RunID), pr)
		}
		// A push cut short may not have landed: the head is then the start.
		if row.Pushed && rec.PushedHead == "" && rec.FollowUp != nil {
			heads = append(heads, rec.FollowUp.StartSHA)
		}
		if !slices.ContainsFunc(heads, atHead) {
			if approved, err := l.firstStartedFrom(ctx, slug, req.First, head); err != nil {
				return followUpBusy(shortErr{fmt.Sprintf("the record of run %s on PR #%d could not be read", task.ShortRun(req.First), pr), err})
			} else if approved {
				return nil
			}
			if lagging {
				return busy("PR #%d is not yet at the head run %s pushed", pr, task.ShortRun(l.chain.Previous.RunID))
			}
			return followUpRefused(userErr("PR #%d has commits no run pushed; continue it with fugaro run --pr %d", pr, pr))
		}
		if !rebased(row, rec) {
			spec, err := readTask(ctx, l.env, slug, row.RunID)
			if err != nil {
				return followUpBusy(shortErr{fmt.Sprintf("the task of run %s on PR #%d could not be read", task.ShortRun(row.RunID), pr), err})
			}
			if len(spec.ReleaseBump) == 0 {
				return nil
			}
		}
		// A rebase and a release bump put whatever they found under a head of their
		// own, so what one started from is judged as the pull request's head is. A
		// resume needs no such look: it runs only on the commit its pause left.
		if rec.FollowUp == nil || rec.FollowUp.StartSHA == "" {
			return busy("run %s on PR #%d recorded no start", task.ShortRun(row.RunID), pr)
		}
		head = rec.FollowUp.StartSHA
	}
	return busy("the run that pushed what PR #%d stood on before has no record left", pr)
}

// firstStartedFrom reports whether run first, which pushed nothing, started from
// head. A rebase's start does not count: nobody approved what it found.
func (l *orchestratorLauncher) firstStartedFrom(ctx context.Context, slug, first, head string) (bool, error) {
	i := slices.IndexFunc(l.chain.Runs, func(row runview.Row) bool { return row.RunID == first })
	if i < 0 || l.chain.Runs[i].Pushed {
		return false, nil
	}
	rec, err := readRunRecord(ctx, runstore.Open(l.env.bucket.Bucket, slug, first))
	if errors.Is(err, runstore.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return rec.FollowUp != nil && !rebased(l.chain.Runs[i], rec) && gitprov.SameCommit(rec.FollowUp.StartSHA, head), nil
}

// ownRun reports whether run id is one of own, or picks up the pause of one: a
// resumed run has an ID no intent names.
func ownRun(ctx context.Context, env *cloudEnv, slug, id string, own []string) (bool, error) {
	for seen := map[string]bool{}; id != "" && !seen[id]; {
		if slices.Contains(own, id) {
			return true, nil
		}
		seen[id] = true
		spec, err := readTask(ctx, env, slug, id)
		if err != nil {
			return false, err
		}
		id = spec.Resumes
	}
	return false, nil
}

// rebased reports whether a run only rebased the branch, under whatever name its
// recipe has.
func rebased(row runview.Row, rec *runstore.Record) bool {
	return row.Recipe == orchestrator.RecipeRebase || rec.Plan != nil &&
		slices.ContainsFunc(rec.Plan.Steps, func(s runstore.PlanStepRecord) bool { return s.Kind == string(recipe.StepRebase) })
}

// shortErr reads as one line of ours, because it can end as an item's note, and
// keeps the error it stands for, which the breakers sort by.
type shortErr struct {
	what string
	err  error
}

func (e shortErr) Error() string { return e.what + ": " + safetext.Clip(oneLine(e.err.Error()), 40) }
func (e shortErr) Unwrap() error { return e.err }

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
