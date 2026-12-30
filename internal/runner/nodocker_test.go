package runner_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const noDockerLine = "- This job has no Docker daemon: do not add tests that need one.\n"

// cloudCalls is every agent call of a cloud run whose job has env besides the
// harness's own: implement, a review that asks for changes, the fix, and the
// review that ships it. The state directory, a path of its own in every run, is
// written as /state so two runs' prompts compare.
func cloudCalls(t *testing.T, env ...string) []agent.Request {
	t.Helper()
	b := admissionRun(t, "github", "acme/app", "off", "", `{"version":16,"allow_repos":["github/acme/*"]}`)
	b.deps.Env = append(filterEnv(b.deps.Env, "DOCKER_HOST"), env...)
	rec, err := b.run(t, implement("feature"), review("changes", 1), fixStep, review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	calls := slices.Clone(b.harness.agent.calls)
	if len(calls) != 4 {
		t.Fatalf("the run made %d agent calls, want 4", len(calls))
	}
	for i := range calls {
		calls[i].AppendSystemPrompt = strings.ReplaceAll(calls[i].AppendSystemPrompt, b.deps.StateDir, "/state")
	}
	return calls
}

func TestPromptSaysNoDocker(t *testing.T) {
	calls := cloudCalls(t)
	for name, i := range map[string]int{"implement": 0, "fix": 2} {
		if n := strings.Count(calls[i].AppendSystemPrompt, noDockerLine); n != 1 {
			t.Errorf("%s: the system prompt has the Docker rule %d times, want once:\n%s", name, n, calls[i].AppendSystemPrompt)
		}
	}
}

func TestPromptUnchangedWithADaemon(t *testing.T) {
	want := strings.Replace(cloudCalls(t)[0].AppendSystemPrompt, noDockerLine, "", 1)
	if got := cloudCalls(t, "DOCKER_HOST=unix:///var/run/docker.sock")[0].AppendSystemPrompt; got != want {
		t.Errorf("with a daemon the prompt is\n%s\nwant\n%s", got, want)
	}

	// A person's machine can have a daemon at the default socket and no
	// DOCKER_HOST, so the line could be false there.
	h := newHarness(t, "", nil)
	h.deps.Env = filterEnv(h.deps.Env, "DOCKER_HOST")
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	mustReady(t, rec, err)
	if got := h.agent.calls[0].AppendSystemPrompt; strings.Contains(got, "Docker") {
		t.Errorf("a local invocation's prompt names Docker:\n%s", got)
	}
}

func TestPromptNoDockerIsTheCodersOnly(t *testing.T) {
	calls := cloudCalls(t)
	if !strings.Contains(calls[0].AppendSystemPrompt, noDockerLine) {
		t.Fatal("the coder has no Docker rule, so this run proves nothing about its reviews")
	}
	for _, i := range []int{1, 3} {
		if strings.Contains(calls[i].Prompt+calls[i].AppendSystemPrompt, "Docker daemon") {
			t.Errorf("review call %d carries the coder's Docker rule", i)
		}
	}
}
