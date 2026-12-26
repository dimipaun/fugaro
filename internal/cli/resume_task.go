package cli

import (
	"cmp"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// resumeTask is the task of the run that continues a paused one, shared by the
// hand resume and the daemon's so the two cannot come apart. The branch comes
// from the launcher-written task alone, never the job-written record, which a
// run's own agent can rewrite; the pull request comes from the record, the only
// reader of it. A pause with no pull request leaves pr unset and the run opens
// it at its first push.
func resumeTask(ts *task.Spec, rec *runstore.Record, pausedID, runID string) task.Spec {
	next := *ts
	next.RunID = runID
	next.Branch = cmp.Or(ts.Branch, ts.RunBranch, "fugaro/"+pausedID)
	next.RunBranch = ""
	next.PR = 0
	if rec.PR != nil && rec.PR.Number > 0 {
		next.PR = rec.PR.Number
	}
	next.PreviousRun = pausedID
	next.PreviousRunNewest = false // the paused task's own, about another run
	next.Resumes = pausedID
	return next
}
