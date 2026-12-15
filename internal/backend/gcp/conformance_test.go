package gcp

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/backendtest"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestGCPBackendPassesConformance runs the shared suite against this
// backend on the existing Cloud Run and Logging fakes: "a contributor's
// pull request is passes backendtest" (design m11-setup-and-skills.md §7).
func TestGCPBackendPassesConformance(t *testing.T) {
	// The suite's spec names the deployed job itself (backendtest.Job, J5d-a):
	// nothing derives a per-repository job name any more, so the fake is seeded
	// with the job the launch names. The suite's Timeouts subtest still reads
	// the repository's workflow job's task timeout (Backend.TaskTimeout, a read
	// the job model's launcher no longer makes), so that job is seeded too.
	backendtest.Run(t, func(t *testing.T) backend.Backend {
		b, fr, _ := newTestBackend(t)
		fr.AddJob(backendtest.Job, "4", "8Gi")
		fr.AddJob(testutil.JobNamed(backendtest.Slug, backendtest.Workflow), "4", "8Gi")
		return b
	})
}
