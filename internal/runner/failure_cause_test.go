package runner_test

import (
	"context"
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
