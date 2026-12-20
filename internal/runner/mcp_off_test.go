package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
)

// TestEveryRunnerRequestStrictMCP: no coding stage starts an MCP server, the
// repository's own .mcp.json included (D4541). Implement, fix and the in-run
// review all carry --strict-mcp-config; the source scan below holds every
// other request (rebase, artifact plan, the judges) to the same two call
// sites.
func TestEveryRunnerRequestStrictMCP(t *testing.T) {
	h := newHarness(t, "", nil)
	fix := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo more >> feature.txt && git commit -qam 'Address review'")
		verifyTest(t, ctx, req)
		return agent.Result{}, nil
	}
	if _, err := h.run(t, implement("feature"), review("changes", 1), fix, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) != 4 {
		t.Fatalf("agent calls = %d, want 4", len(h.agent.calls))
	}
	for i, req := range h.agent.calls {
		if !req.StrictMCPConfig {
			t.Errorf("call %d (%.40q) carries no --strict-mcp-config", i+1, req.Prompt)
		}
	}
}

// TestRunnerAgentCallSitesAreStrict: every request the runner hands the agent
// passes stageOnce, which sets StrictMCPConfig, or the checkpoint stage, which
// sets it itself. A new call site fails here until it is one of them.
func TestRunnerAgentCallSitesAreStrict(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	call := regexp.MustCompile(`\.Agent\.Run\(`)
	want := map[string]int{"runner.go": 1, "checkpoint_stage.go": 1}
	got := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(call.FindAllIndex(data, -1)); n > 0 {
			got[f] = n
		}
	}
	for f, n := range got {
		if want[f] != n {
			t.Errorf("%s calls Agent.Run %d times; every call must pass stageOnce or set StrictMCPConfig", f, n)
		}
	}
	for f := range want {
		if got[f] == 0 {
			t.Errorf("%s no longer calls Agent.Run: update this test", f)
		}
	}
	ckpt, _ := os.ReadFile("checkpoint_stage.go")
	if !strings.Contains(string(ckpt), "StrictMCPConfig: true") {
		t.Error("the checkpoint stage's request no longer sets StrictMCPConfig")
	}
}
