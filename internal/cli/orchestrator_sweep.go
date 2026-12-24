package cli

import (
	"context"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/docker"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// unrecordedRunLimit bounds a run whose record names no deadline: the default
// timeouts.total.
const unrecordedRunLimit = 3 * time.Hour

// runDeadline is when a run's own time limit ends, and zero for a run nothing
// shows started. The run's container writes the record, so a deadline past the
// longest run allowed is cut to that. A paused run gets its limit again from
// the time it resumes.
func runDeadline(l *runstore.Launch, rec *runstore.Record, pause *runstore.PauseNode) time.Time {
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
		start = time.UnixMilli(pause.ResumeAt)
	}
	return start.Add(limit)
}

// launchedExecutions finds the execution of a run whose launch was cut before
// its record was written.
type launchedExecutions struct{ env *cloudEnv }

func (f launchedExecutions) RunGoing(ctx context.Context, w orchestrator.WorkItem, runID string) (bool, error) {
	slug, err := f.env.repoSlug(w.Repo, checkoutOf(withoutCheckout(ctx), w.Repo))
	if err != nil {
		return false, err
	}
	horizon, err := activeHorizon(ctx, f.env)
	if err != nil {
		return false, err
	}
	backends := []backend.Backend{f.env.be}
	if f.env.lc.LocalRuns.MaxJobs > 0 {
		backends = append(backends, f.env.dockerBackend(docker.Options{}))
	}
	for _, be := range backends {
		active, err := be.List(ctx, backend.ListFilter{ActiveOnly: true, Since: time.Now().Add(-horizon)})
		if err != nil {
			return false, err
		}
		for _, x := range active {
			if gcp.CheckRunExecution(x, slug, runID) == nil {
				return true, nil
			}
		}
	}
	return false, nil
}
