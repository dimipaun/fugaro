package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/docker"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// unrecordedRunLimit bounds a run whose record names no deadline: the default
// timeouts.total.
const unrecordedRunLimit = 3 * time.Hour

// runDeadline is when a run's own time limit ends, and zero for a run nothing
// shows started. The run's container writes the record, so a deadline past the
// longest run allowed is cut to that. A paused run gets its limit again from
// the time it resumes, or from clearSince where a hold kept it from resuming;
// a run in progress meets no hold.
func runDeadline(l *runstore.Launch, rec *runstore.Record, pause *runstore.PauseNode, clearSince time.Time) time.Time {
	var start time.Time
	switch {
	case l != nil:
		start = l.LaunchedAt
	case rec != nil:
		start = rec.StartedAt
	}
	if start.IsZero() {
		return start
	}
	limit := unrecordedRunLimit
	if rec != nil && rec.Deadline != nil && rec.Deadline.After(start) {
		limit = min(rec.Deadline.Sub(start), backend.MaxRunTime+backend.TaskTimeoutSlack)
	}
	if pause != nil {
		start = laterOf(time.UnixMilli(pause.ResumeAt), clearSince)
	}
	return start.Add(limit)
}

// launchedExecutions finds the execution of a run whose launch was cut before
// its record was written.
type launchedExecutions struct{ env *cloudEnv }

func (f launchedExecutions) RunGoing(ctx context.Context, runID string) (bool, error) {
	horizon, err := activeHorizon(ctx, f.env)
	if err != nil {
		return false, orchestrator.TagDep(orchestrator.DepCloudRun, err)
	}
	backends := []backend.Backend{f.env.be}
	if f.env.ranLocal || f.env.lc.LocalRuns.MaxJobs > 0 {
		backends = append(backends, f.env.dockerBackend(docker.Options{}))
	}
	for i, be := range backends {
		active, err := be.List(ctx, backend.ListFilter{ActiveOnly: true, Since: time.Now().Add(-horizon)})
		if err != nil {
			if i == 0 {
				err = orchestrator.TagDep(orchestrator.DepCloudRun, err)
			}
			return false, err
		}
		for _, x := range active {
			// By run ID alone: the item may name another repository by now.
			if strings.HasSuffix(x.Run, "/"+runID) {
				return true, nil
			}
		}
	}
	return false, nil
}

// heldByCutLaunch refuses a launch of runID while an earlier one of it is going
// with no launch record, or while the platform cannot say.
func heldByCutLaunch(ctx context.Context, env *cloudEnv, runID string) error {
	going, err := launchedExecutions{env: env}.RunGoing(ctx, runID)
	held := func(err error) error {
		return &orchestrator.LaunchHeld{By: "an earlier launch of it", Err: err, CycleGoesOn: true, AskPerson: true}
	}
	switch {
	case err != nil:
		return remote(held(fmt.Errorf("an earlier launch of run %s was cut, and whether it is still going could not be read: %w", task.ShortRun(runID), err)))
	case going:
		return userErr("%w", held(fmt.Errorf("an earlier launch of run %s is still going and has not reported yet: nothing was started", task.ShortRun(runID))))
	}
	return nil
}

// heldByClaimedLaunch is heldByCutLaunch for a caller about to close the
// attempt. A run with no claim never reached the platform.
func heldByClaimedLaunch(ctx context.Context, env *cloudEnv, s *runstore.Store, runID string) error {
	if _, err := s.ReadClaim(ctx); errors.Is(err, runstore.ErrNotFound) {
		return nil
	}
	return heldByCutLaunch(ctx, env, runID)
}

// refusedOverCutLaunch is heldByClaimedLaunch for a refusal that would close the
// attempt.
func (l *orchestratorLauncher) refusedOverCutLaunch(ctx context.Context, repo, runID string, refusal error) error {
	if !errors.As(refusal, new(*orchestrator.ItemRefused)) && !errors.Is(refusal, orchestrator.ErrFollowUpRefused) {
		return nil
	}
	slug, err := l.env.repoSlug(ctx, repo, checkoutOf(ctx, repo))
	if err != nil {
		return nil
	}
	return heldByClaimedLaunch(ctx, l.env, runstore.Open(l.env.bucket.Bucket, slug, runID), runID)
}
