package e2e

import (
	"os"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
)

// TestMain turns the fence off for the runners these tests run in-process: a
// hermetic test cannot count on a kernel that gives unprivileged user
// namespaces (runner/isolation.go).
func TestMain(m *testing.M) {
	runner.IsolationOff = true
	os.Exit(m.Run())
}
