package cli

//fugaro:labels followup

import (
	"context"
	"io"
	"testing"

	"github.com/dimipaun/fugaro/internal/task"
)

// TestResumeNoPRRetryReadsNoPullRequest: a --retry of a resume with no pull
// request has no chain on a pull request to re-read; asking for pull request 0
// would scan the repository's runs instead. A nil environment fails the test
// if anything is read.
func TestResumeNoPRRetryReadsNoPullRequest(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20260927-110000-a001", Repo: "acme/app", Ref: "main",
		Branch: "fugaro/20260927-080000-a000", PreviousRun: "20260927-080000-a000", Resumes: "20260927-080000-a000"}
	if err := recheckFollowUp(context.Background(), nil, "acme-app", spec, io.Discard); err != nil {
		t.Fatalf("recheckFollowUp = %v; want nil for a resume with no pull request", err)
	}
}
