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

// A local run hardens the runner's git in a job image only, and leaves a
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
		if _, err := execRun(context.Background(), runner.Deps{Local: true}); err != nil || hardened != inImage {
			t.Errorf("in a job image %v: hardened %v, err %v", inImage, hardened, err)
		}
	}
}

// A cloud run hardens whatever its image holds: a custom base image may carry
// no mark.
func TestExecRunHardensWithoutTheImageMark(t *testing.T) {
	run, mark := runnerRun, jobImageMark
	restore := gitops.Harden()
	restore()
	t.Cleanup(func() { runnerRun, jobImageMark = run, mark; restore() })
	var hardened bool
	runnerRun = func(context.Context, runner.Deps) (*runstore.Record, error) {
		hardened = gitops.Hardened()
		return nil, nil
	}
	jobImageMark = filepath.Join(t.TempDir(), "base.json")
	if _, err := execRun(context.Background(), runner.Deps{}); err != nil || !hardened {
		t.Errorf("a cloud run with no image mark: hardened %v, err %v", hardened, err)
	}
}
