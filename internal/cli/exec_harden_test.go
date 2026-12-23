package cli

//fugaro:labels core

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The default execRun hardens the runner's git in a job image, and leaves a
// person's own checkout alone outside one.
func TestExecRunHardensInAJobImage(t *testing.T) {
	run, mark := runnerRun, jobImageMark
	restore := gitops.Harden()
	restore()
	t.Cleanup(func() { runnerRun, jobImageMark = run, mark; restore() })
	var hardened bool
	runnerRun = func(context.Context, runner.Deps) (*runstore.Record, error) {
		hardened = gitops.Hardened()
		return nil, nil
	}
	dir := t.TempDir()
	for _, inImage := range []bool{false, true} {
		jobImageMark = filepath.Join(dir, "base.json")
		if inImage {
			if err := os.WriteFile(jobImageMark, []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := execRun(context.Background(), runner.Deps{}); err != nil || hardened != inImage {
			t.Errorf("in a job image %v: hardened %v, err %v", inImage, hardened, err)
		}
	}
}
