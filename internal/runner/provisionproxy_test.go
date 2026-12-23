package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/runner"
)

// Bootstrap starts a local run's provisioning proxy, and a run it cannot be
// started on stops there, before any command.
func TestBootstrapStartsProvisionProxy(t *testing.T) {
	b := jobHarness(t, nil)
	runner.SetProvisionUnstartable(t)
	b.deps.Local = false
	b.deps.Env = append(b.deps.Env, backend.LocalExecutionEnv+"="+runner.TestLocalExecution, backend.DeployedJobEnv+"=fugaro-p-standard-base-cd48e4276865")
	b.deps.Execution = runner.TestLocalExecution
	if _, err := b.run(t); err == nil || !strings.Contains(err.Error(), "starting the provisioning proxy") {
		t.Errorf("run = %v, want the proxy's refusal", err)
	}
}
