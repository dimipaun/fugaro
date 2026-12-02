package agent

import (
	"slices"
	"testing"
)

func TestAFencedSessionIsToldItIsSandboxed(t *testing.T) {
	env := []string{"A=1"}
	if got := fencedEnv(env, []string{"unshare"}); !slices.Contains(got, "IS_SANDBOX=1") || !slices.Contains(got, "A=1") {
		t.Errorf("fenced env = %v, want A=1 and IS_SANDBOX=1: Claude Code refuses to run as the fence's root otherwise", got)
	}
	if len(env) != 1 {
		t.Errorf("the caller's env was changed: %v", env)
	}
	if got := fencedEnv(env, nil); slices.Contains(got, "IS_SANDBOX=1") {
		t.Errorf("unfenced env = %v, want no IS_SANDBOX: only a fence makes the child root", got)
	}
}
