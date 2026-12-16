package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runner"
)

// shardedCfg is the fixture's configuration at version 2 with its test written
// as two shards: the shape the agent's brief has to name (spec §1, R7).
func shardedCfg(t *testing.T) string {
	t.Helper()
	cfg := gwConfig(t, "")
	cfg = strings.Replace(cfg, "version: 1\n", "version: 2\n", 1)
	cfg = strings.Replace(cfg, "      build: sh build.sh\n", "      build: [sh build.sh]\n", 1)
	cfg = strings.Replace(cfg, "      test: sh test.sh\n",
		"      test:\n        - name: cli\n          run: [sh test.sh]\n        - name: sync\n          run: [sh test.sh]\n", 1)
	if !strings.Contains(cfg, "name: cli") || !strings.Contains(cfg, "name: sync") {
		t.Fatalf("the fixture's test line did not take the shard shape:\n%s", cfg)
	}
	return cfg
}

// TestPromptNamesShards: a workflow whose test is a list of shards hands the
// agent the names and the one way it narrows an intermediate verify (spec §3,
// R7). The build rule is where the agent reads how to run the tests, so the
// shard names go there, and the sentence says what `--shard` does and that the
// final verify runs the whole selection rather than one the agent picked — a
// coder that narrowed the final verify would leave a ready pull request that
// the runner's own selection never ran.
//
// The first half drives the brief through the run's own config, so a sharded
// workflow that never reaches the rule fails here; the second half pins the
// rule the lint variant writes, which is built the same way.
func TestPromptNamesShards(t *testing.T) {
	d := runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s",
		Shards: []config.Shard{{Name: "cli"}, {Name: "sync"}, {Name: "unit"}}}
	got := runner.SystemPrompt(d, "", "")
	for _, want := range []string{"cli", "sync", "unit", "`fugaro verify test --shard", "narrows an intermediate verify", "the final verify runs the whole selection"} {
		if !strings.Contains(got, want) {
			t.Errorf("a sharded brief does not say %q:\n%s", want, got)
		}
	}
	lint := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", LintConfigured: true, BuildConfigured: true,
		Shards: []config.Shard{{Name: "cli"}}}, "", "")
	if !strings.Contains(lint, "`fugaro verify lint`") || !strings.Contains(lint, "cli") {
		t.Errorf("a sharded lint workflow's brief lost either lint or its shards:\n%s", lint)
	}

	h := newHarness(t, shardedCfg(t), nil)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	sys := h.agent.calls[0].AppendSystemPrompt
	for _, want := range []string{"cli", "sync", "`fugaro verify test --shard", "narrows an intermediate verify", "the final verify runs the whole selection"} {
		if !strings.Contains(sys, want) {
			t.Errorf("a sharded run's implement prompt does not say %q:\n%s", want, sys)
		}
	}
}

// TestPromptUnshardedUnchanged: a workflow whose test is one command gets the
// brief every run had before shards existed, byte for byte. The shard sentence
// is the only thing this change adds, and it is added to the build rule alone,
// so an unsharded prompt is pinned against the rule's own words and against the
// whole prompt an empty shard list builds — nil and empty are the same run, and
// neither may grow a clause about shards that are not there.
func TestPromptUnshardedUnchanged(t *testing.T) {
	const rule = "- Build and test only through `fugaro verify build` and `fugaro verify test`. They run this repository's configured commands and record the results. If a test failure looks flaky, run `fugaro verify test --rerun-failed`: tests that pass on the rerun are recorded as flaky."
	got := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", BuildConfigured: true}, "", "")
	if !strings.Contains(got, rule) {
		t.Errorf("the unsharded build rule changed:\n%s", got)
	}
	if empty := runner.SystemPrompt(runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", BuildConfigured: true, Shards: []config.Shard{}}, "", ""); empty != got {
		t.Errorf("an empty shard list changed the brief:\n%s\n---\n%s", got, empty)
	}
	for _, absent := range []string{"shards", "--shard", "narrows an intermediate verify"} {
		if strings.Contains(got, absent) {
			t.Errorf("an unsharded brief names %q:\n%s", absent, got)
		}
	}
}
