package cli

//fugaro:labels run

import (
	"context"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestRetryOfAnAccountRunLaunches: --retry of a stored task naming an account
// the local config does not allow launches on the routing table: the recorded
// name chooses nothing, so a retry never fails on its history.
//
// Mutation (run, restore): hold a recorded name to the allow-list again in
// claudeAccountChoice — the retry is refused naming claude_accounts.
func TestRetryOfAnAccountRunLaunches(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec := &task.Spec{Version: 1, RunID: "20261013-100000-d1d1", Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "x", Title: "x", RequestedBy: "someone@example.com", OAuthToken: "acme-personal"}
	if err := runstore.Open(b, appSlug, spec.RunID).CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "run", "--retry", spec.RunID); err != nil {
		t.Fatalf("a retry of a task recorded on a named account: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want one", n)
	}
}
