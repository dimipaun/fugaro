package runner

// The project's own follow-up trust (A3, R1): the node is read where the
// configuration is resolved (resolveConfig, and readBaseConfig through it), and
// a read that fails stops the run there rather than leaving it on the
// repository's file alone.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestProjectFollowupStopsOnNodeReadError: projectFollowup propagates the
// policy read's failure and resolveConfig hands it back, so a run whose node
// cannot be read never continues on the file's list.
func TestProjectFollowupStopsOnNodeReadError(t *testing.T) {
	data := []byte(testutil.FixtureFiles(t)["fugaro.yaml"])
	r := resolvedRun(t, data, true)
	r.projPolicy = policyRead{done: true, err: errors.New("reading the project policy: boom")}
	if _, err := r.resolveConfig(context.Background(), data); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("resolveConfig = %v, want the node read's failure", err)
	}
}
