package e2e

import (
	"fmt"
	"os"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestMain turns the fence off for the runners these tests run in-process: a
// hermetic test cannot count on a kernel that gives unprivileged user
// namespaces (runner/isolation.go). The fake commands are prepared here because
// a rig's launches mint their own identity with one (the fake gcloud,
// claim_test's fakeGcloud).
func TestMain(m *testing.M) {
	runner.IsolationOff = true
	cleanup, err := testutil.PrepareFakeCommands()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}
