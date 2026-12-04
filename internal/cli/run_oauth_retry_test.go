package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestRunRetryRefusesDisallowedStoredAccount is review finding A (round 2):
// retrySpec read a stored task.json and returned its OAuthToken as is,
// never calling claudeAccountAllowed — bucket data nobody vouches for. A
// stored task naming an account the local config doesn't (or no longer)
// allow for this repository must still be refused on --retry, even though
// the variant job is deployed and would otherwise launch successfully.
func TestRunRetryRefusesDisallowedStoredAccount(t *testing.T) {
	f := newCloudFixture(t)
	// No claude_accounts configured at all: acme-personal is not allowed
	// for acme/app. The variant job is deployed anyway, so the bug this
	// pins would have let the retry actually launch.
	variant := gcp.WorkflowVariant("web", "acme-personal")
	f.run.AddJob(gcp.JobName(appSlug, variant), "4", "8Gi")
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec := &task.Spec{Version: 1, RunID: "20261013-100000-d1d1", Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "x", RequestedBy: "someone@example.com", OAuthToken: "acme-personal"}
	if err := runstore.Open(b, appSlug, spec.RunID).CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "run", "--retry", spec.RunID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "acme-personal") || !strings.Contains(err.Error(), "claude_accounts") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestFollowUpRepeatRunIDRefusesDisallowedStoredAccount is review finding
// A's second path: storedFollowUp (a repeated --run-id of a follow-up
// stored but never launched) returned its stored OAuthToken unchecked too.
// Must refuse before resolvePR or any build-record read.
func TestFollowUpRepeatRunIDRefusesDisallowedStoredAccount(t *testing.T) {
	f := newCloudFixture(t)
	// No claude_accounts configured at all: acme-personal is not allowed.
	variant := gcp.WorkflowVariant("web", "acme-personal")
	f.run.AddJob(gcp.JobName(appSlug, variant), "4", "8Gi")
	root := firstRunSpec(rootID)
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	writeRecord(t, f, rootID, rec)
	fu := followUpSpec(fuID, rootID, rootID, 7)
	fu.OAuthToken = "acme-personal"
	seedSpec(t, f, fu, false)

	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "acme-personal") || !strings.Contains(err.Error(), "claude_accounts") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}
