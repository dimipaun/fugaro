package batch

import (
	"context"
	"errors"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// projectJob is the shared project job these tests launch a workflow on.
func projectJob() string { return testutil.ProjectJobNamed("standard", "github", "team-a") }

// TestALaunchThatNamesNoJobIsRefused: a run stands in for a deployed job, and
// nothing derives one from a repository. Nothing is created.
func TestALaunchThatNamesNoJobIsRefused(t *testing.T) {
	b, bf, _, _ := newTestBackend(t, nil)
	s := spec()
	s.Job = ""
	if _, err := b.Launch(context.Background(), s); !errors.Is(err, backend.ErrRejected) {
		t.Fatalf("Launch of a spec that names no deployed job = %v, want ErrRejected", err)
	}
	if got := bf.Creates(); len(got) != 0 {
		t.Fatalf("a launch refused for want of a job created one: %v", got)
	}
}

// TestDeleteRemovesTheLaunchedJob: the answer names the job and its id, the
// name is the one known before the create, and a job already gone is no error.
func TestDeleteRemovesTheLaunchedJob(t *testing.T) {
	ctx := context.Background()
	b, bf, _, _ := newTestBackend(t, nil)
	ref, err := b.Launch(ctx, spec())
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID == "" || ref.Name != b.JobName(spec()) {
		t.Errorf("Launch answers %+v, want an id and the name %s", ref, b.JobName(spec()))
	}
	for range 2 {
		if err := b.Delete(ctx, ref.Name); err != nil {
			t.Fatalf("Delete: %v", err)
		}
	}
	if got := bf.Deletes(); len(got) != 1 {
		t.Errorf("deleted %v, want the one job", got)
	}
	// A failed delete leaves a VM that may run, so it is never swallowed.
	if _, err := b.Launch(ctx, spec()); err != nil {
		t.Fatal(err)
	}
	bf.FailDeleteWith = 403
	if err := b.Delete(ctx, ref.Name); err == nil {
		t.Error("a refused delete is reported as done")
	}
}
