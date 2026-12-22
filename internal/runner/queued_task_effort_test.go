//fugaro:labels core

package runner_test

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// A task queued under the release before carries review_levels.l2.effort; it
// still bootstraps and runs, the effort honoured nowhere.
func TestQueuedTaskWithLevelEffortRuns(t *testing.T) {
	spec := &task.Spec{
		Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Add a feature",
		ReviewLevels: &config.ReviewLevels{L2: &config.LevelSetting{Effort: "high"}},
	}
	h := newHarnessFiles(t, modeCfg(t, "pro", 1, ""), spec, nil)
	rec, err := h.run(t, commitHandBack(handBackPR), review("ship", 0))
	if err != nil {
		t.Fatalf("a queued task with a level effort is refused: %v", err)
	}
	if rec.Status == runstore.StatusInfraError {
		t.Fatalf("status = %s (reason %q)", rec.Status, rec.Reason)
	}
}
