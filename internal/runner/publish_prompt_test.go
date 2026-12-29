package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// fixRound is a first run through implement, review, fix and review.
func fixRound() []step {
	return []step{implement("feature"), review("changes", 1), implement("fixed"), review("ship", 0)}
}

// TestEarlyPublishPrompt: the implement stage is told how to ask, and no other
// stage's prompt changes by a byte.
func TestEarlyPublishPrompt(t *testing.T) {
	g := newEarlyRig(t, "true")
	rec, err := g.run(t, fixRound()...)
	mustReady(t, rec, err)
	calls := g.agent.calls
	line := "- When your task says to publish `lib-api`, `lib-client` early, commit that part, then write " +
		envValue(calls[0].Env, "FUGARO_STATE_DIR") + "/publish.json, which is outside your checkout: " +
		"one JSON object from the name to the full commit ID `git rev-parse HEAD` prints, such as `{\"lib-api\": \"<full commit ID>\"}`. " +
		"Fugaro publishes that commit in the background, so carry on without waiting. " +
		"If you later change what you published, commit it and write the file again with the new commit ID.\n"
	implementing := calls[0].AppendSystemPrompt
	if strings.Count(implementing, line) != 1 {
		t.Fatalf("the implement prompt does not carry the line %q:\n%s", line, implementing)
	}
	if fixing := calls[2].AppendSystemPrompt; fixing != strings.Replace(implementing, line, "", 1) {
		t.Errorf("the fix stage's system prompt changed:\n%s", fixing)
	}
	for i, c := range calls {
		if text := c.Prompt + c.AppendSystemPrompt; i > 0 && strings.Contains(text, runner.PublishRequestFile) {
			t.Errorf("call %d names the request file:\n%s", i, text)
		}
	}
}

// TestEarlyPublishPromptAbsent: a run that takes no request is told of none.
func TestEarlyPublishPromptAbsent(t *testing.T) {
	first := newCkptRig(t, withEarly(t, prCfg(t, 2, ""), "true")) // launched without --publish
	rec, err := first.run(t, fixRound()...)
	mustReady(t, rec, err)
	if c := first.agent.calls; c[0].AppendSystemPrompt != c[2].AppendSystemPrompt {
		t.Errorf("the implement prompt changed:\n%s", c[0].AppendSystemPrompt)
	}

	follow := followUpHarness(t, withEarly(t, followUpYAML(t, ""), "true"), nil, implement("feature"), review("ship", 0))
	follow.deps.Env = append(follow.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
	follow.followUpRecipe(t, followID, runID, "", nil, func(s *task.Spec) { s.Publish = []string{"lib-api"} })
	rec, err = follow.run(t, implement("again"), review("ship", 0))
	mustReady(t, rec, err)

	for _, c := range append(first.agent.calls, follow.agent.calls...) {
		if text := c.Prompt + c.AppendSystemPrompt; strings.Contains(text, runner.PublishRequestFile) {
			t.Errorf("a prompt names the request file:\n%s", text)
		}
	}
}
