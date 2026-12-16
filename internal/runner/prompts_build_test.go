package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
)

const buildRule = "- Build and test only through `fugaro verify build` and `fugaro verify test`. They run this repository's configured commands and record the results."

func TestPromptNoBuild(t *testing.T) {
	got := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s"}, "", "")
	const want = "- Test only through `fugaro verify test`; this workflow has no build. It runs this repository's configured command and records the result."
	if !strings.Contains(got, want) {
		t.Errorf("a no-build brief lacks the rule:\n%s", got)
	}
	if strings.Contains(got, "fugaro verify build") || strings.Contains(got, "fugaro verify lint") {
		t.Errorf("a no-build brief names a command that is not there:\n%s", got)
	}
}

func TestPromptNoBuildWithLint(t *testing.T) {
	got := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", LintConfigured: true}, "", "")
	const want = "- Test and lint only through `fugaro verify test` and `fugaro verify lint`; this workflow has no build. They run this repository's configured commands and record the results."
	if !strings.Contains(got, want) {
		t.Errorf("a no-build lint brief lacks the rule:\n%s", got)
	}
	if strings.Contains(got, "fugaro verify build") {
		t.Errorf("a no-build brief names verify build:\n%s", got)
	}
}

func TestPromptBuildUnchanged(t *testing.T) {
	got := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", BuildConfigured: true}, "", "")
	if !strings.Contains(got, buildRule+" If a test failure") {
		t.Errorf("the build rule changed:\n%s", got)
	}
	if strings.Contains(got, "no build") {
		t.Errorf("a brief with a build says there is none:\n%s", got)
	}
	lint := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", BuildConfigured: true, LintConfigured: true}, "", "")
	if !strings.Contains(lint, "- Build, test and lint only through `fugaro verify build`, `fugaro verify test` and `fugaro verify lint`. They run") {
		t.Errorf("the lint rule changed:\n%s", lint)
	}
}

func TestPromptBuildReachesRun(t *testing.T) {
	h := newHarness(t, gwConfig(t, ""), nil)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if sys := h.agent.calls[0].AppendSystemPrompt; !strings.Contains(sys, buildRule) {
		t.Errorf("a run with a build lost the build rule:\n%s", sys)
	}
}
