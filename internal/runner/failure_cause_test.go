package runner_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestStageTimeoutClass(t *testing.T) {
	cfg := strings.Replace(testutil.FixtureFiles(t)["fugaro.yaml"],
		"timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }",
		"timeouts: { total: 1m, stage: 1s, verify: 30s, finalize_reserve: 10s }", 1)
	rec, err := newHarness(t, cfg, nil).run(t, blockUntilDone)
	if err != nil {
		t.Fatal(err)
	}
	if rec.FailureClass != failure.StageTimeout {
		t.Fatalf("class = %q (%s), want %q", rec.FailureClass, rec.Reason, failure.StageTimeout)
	}
}

// A killed claude says nothing about the work: the run is the crash class, which
// a retry may clear, and the reason offers memory as a possibility only.
func TestKilledStageClass(t *testing.T) {
	rec, err := newHarness(t, "", nil).run(t, implement("feature"),
		func(*testing.T, context.Context, agent.Request) (agent.Result, error) {
			return agent.Result{ExitCode: 137}, fmt.Errorf("claude exited with code 137 without a result event: %w", agent.ErrKilled)
		})
	if err != nil {
		t.Fatal(err)
	}
	const want = "stage review failed: claude exited with code 137 without a result event: a signal killed it, possibly for memory"
	if rec.FailureClass != failure.Crash || rec.Reason != want {
		t.Fatalf("class = %q, reason = %q, want %q and %q", rec.FailureClass, rec.Reason, failure.Crash, want)
	}
}

func TestTimeBudgetClass(t *testing.T) {
	h := newHarness(t, "", nil)
	var skew time.Duration
	h.deps.Now = func() time.Time { return time.Now().Add(skew) }
	rec, err := h.run(t, func(*testing.T, context.Context, agent.Request) (agent.Result, error) {
		skew = time.Hour
		return agent.Result{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.FailureClass != failure.TimeBudgetExhausted {
		t.Fatalf("class = %q (%s), want %q", rec.FailureClass, rec.Reason, failure.TimeBudgetExhausted)
	}
}

func TestMissingTokenClass(t *testing.T) {
	h := oauthHarness(t, "", nil)
	h.deps.Env = filterEnv(h.deps.Env, "CLAUDE_CODE_OAUTH_TOKEN")
	rec, err := h.run(t)
	if err == nil || rec.FailureClass != failure.NoClaudeToken {
		t.Fatalf("err = %v, class = %q (%s), want %q", err, rec.FailureClass, rec.Reason, failure.NoClaudeToken)
	}
}
