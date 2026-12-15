package cli

import (
	"cmp"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// resumeTask is the task of the run that continues a paused one, shared by the
// hand resume and the daemon's so the two cannot come apart. The branch and the
// pull request come from the paused run's record, the only reader of both; a
// pause with no pull request leaves pr unset and the run opens it at its first
// push.
func resumeTask(ts *task.Spec, rec *runstore.Record, pausedID, runID string) task.Spec {
	next := *ts
	next.RunID = runID
	next.Branch = cmp.Or(rec.Branch, ts.Branch, "fugaro/"+pausedID)
	next.PR = 0
	if rec.PR != nil && rec.PR.Number > 0 {
		next.PR = rec.PR.Number
	}
	next.PreviousRun = pausedID
	next.Resumes = pausedID
	return next
}
