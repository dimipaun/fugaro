package runner_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// fixRound is a first run through implement, review, fix and review.
func fixRound() []step {
	return []step{implement("feature"), review("changes", 1), implement("fixed"), review("ship", 0)}
}

// TestEarlyPublishPrompt: the coding stages of a first run are told how to ask, in
// one system prompt they share, and its reviews are not.
func TestEarlyPublishPrompt(t *testing.T) {
	g := newEarlyRig(t, "true")
	rec, err := g.run(t, fixRound()...)
	mustReady(t, rec, err)
	calls := g.agent.calls
	line := "- When your task says to publish `lib-api`, `lib-client` early, commit that part, then write " +
		envValue(calls[0].Env, "FUGARO_STATE_DIR") + "/publish.json, which is outside your checkout: " +
		"one JSON object from the name to the full commit ID `git rev-parse HEAD` prints, such as `{\"lib-api\": \"<full commit ID>\"}`. " +
		"Fugaro publishes that commit in the background, so carry on without waiting. " +
		"If you later change what you published, commit it and write the file again with the new commit ID, keeping the other names in it.\n"
	implementing := calls[0].AppendSystemPrompt
	if strings.Count(implementing, line) != 1 {
		t.Fatalf("the implement prompt does not carry the line %q:\n%s", line, implementing)
	}
	if fixing := calls[2].AppendSystemPrompt; fixing != implementing {
		t.Errorf("the fix stage's system prompt is not the implement stage's:\n%s", fixing)
	}
	for _, i := range []int{1, 3} {
		if text := calls[i].Prompt + calls[i].AppendSystemPrompt; strings.Contains(text, runner.PublishRequestFile) {
			t.Errorf("review call %d names the request file:\n%s", i, text)
		}
	}
}

// TestEarlyPublishPromptAbsent: a run that takes no request is told of none.
func TestEarlyPublishPromptAbsent(t *testing.T) {
	first := newCkptRig(t, withEarly(t, prCfg(t, 2, ""), "true")) // launched without --publish
	rec, err := first.run(t, fixRound()...)
	mustReady(t, rec, err)

	publish := func(s *task.Spec) { s.Publish = []string{"lib-api"} }
	cfg := withEarly(t, followUpYAML(t, ""), "true")
	follow := followUpHarness(t, cfg, nil, implement("feature"), review("ship", 0))
	follow.deps.Env = append(follow.deps.Env, "REGISTRY_DEPLOY="+publishSecretValue)
	follow.followUpRecipe(t, followID, runID, "", nil, publish)
	rec, err = follow.run(t, implement("again"), review("ship", 0))
	mustReady(t, rec, err)

	rebase := followUpHarness(t, cfg, nil, commitOnly("feature"), review("ship", 0))
	commitToRemote(t, rebase.harness, func(dir string) {
		testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "the base's side\n"})
	})
	rebase.followUpRecipe(t, followID, runID, "Put it back on main.", rebaseTask(t), publish)
	if rec, err = rebase.run(t, resolveTheConflict); err != nil || rec.Status != runstore.StatusSucceeded || len(rebase.agent.calls) != 1 {
		t.Fatalf("rec = %+v, err = %v, %d stages; want one conflict resolved", rec, err, len(rebase.agent.calls))
	}

	for _, c := range slices.Concat(first.agent.calls, follow.agent.calls, rebase.agent.calls) {
		if text := c.Prompt + c.AppendSystemPrompt; strings.Contains(text, runner.PublishRequestFile) {
			t.Errorf("a prompt names the request file:\n%s", text)
		}
	}
}
