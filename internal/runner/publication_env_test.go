package runner_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

const (
	pubVar = "FUGARO_PUBLICATION_LIB_API_VERSION"
	pubVer = "1.2.3+rc.1_a"
)

var pubInputs = []task.PublicationInput{{Name: "lib-api", Version: pubVer, Run: "20260926-221530-a1b2"}}

// TestPublicationEnvReachesEveryTarget: the agent, build, each test shard,
// lint and fix all see an upstream publication's version.
func TestPublicationEnvReachesEveryTarget(t *testing.T) {
	dir := t.TempDir()
	dump := func(n string) string { return "env > " + filepath.Join(dir, n) }
	cfg := testutil.FixtureFiles(t)["fugaro.yaml"]
	for _, r := range [][2]string{
		{"version: 1\n", "version: 2\n"},
		{"  review_rounds: 2\n", "  recipe: gated\n  review_rounds: 1\n"},
		{"      build: sh build.sh\n", "      build: [" + yamlQuote(dump("build")) + "]\n      lint: [" +
			yamlQuote(dump("lint")+"; test -f fixed") + "]\n      fix: [" + yamlQuote(dump("fix")) + "]\n"},
		{"      test: sh test.sh\n", "      test:\n        - name: cli\n          run: [" + yamlQuote(dump("cli")+"; sh test.sh") +
			"]\n        - name: sync\n          run: [" + yamlQuote(dump("sync")+"; sh test.sh") + "]\n"},
	} {
		next := strings.Replace(cfg, r[0], r[1], 1)
		if next == cfg {
			t.Fatalf("the fixture has no %q line", r[0])
		}
		cfg = next
	}
	const gated = "version: 1\nname: gated\nsteps:\n  - check: { command: lint, autofix: true }\n  - review: {}\n"
	h := newHarnessFiles(t, cfg, &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main",
		Workflow: "app", Task: "Add a feature", PublicationInputs: pubInputs}, gateFiles("gated", gated))
	var agentSaw, prompt string
	rec, err := h.run(t,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			agentSaw, prompt = envValue(req.Env, pubVar), req.AppendSystemPrompt
			shell(t, req, "touch fixed")
			if _, err := verify.Run(ctx, verify.Options{StateDir: envValue(req.Env, "FUGARO_STATE_DIR"), Kind: verify.KindBuild, Env: req.Env, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
				t.Fatal(err)
			}
			return implement("feature")(t, ctx, req)
		},
		review("ship", 0))
	mustReady(t, rec, err)
	if agentSaw != pubVer {
		t.Errorf("agent: %s = %q", pubVar, agentSaw)
	}
	for _, n := range []string{"build", "lint", "fix", "cli", "sync"} {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Errorf("%s never ran: %v", n, err)
		} else if !strings.Contains(string(b), pubVar+"="+pubVer+"\n") {
			t.Errorf("%s: %s is not set", n, pubVar)
		}
	}
	if !strings.Contains(prompt, "`lib-api` as version "+pubVer) || !strings.Contains(prompt, "$"+pubVar) {
		t.Errorf("TestPublicationPromptLine: prompt has no line for the input:\n%s", prompt)
	}
}
