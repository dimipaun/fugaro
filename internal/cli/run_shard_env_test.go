package cli

//fugaro:labels run

// run_shard_env_test.go is test-shards T7 (docs/test-shards/spec.md §2,
// reconciliation R6): fugaro run --env NAME=VALUE, repeatable, writes the
// task's shard_env, the variables a sharded workflow's test matches against a
// shard's when.env and hands to the shards' commands alone.
//
// The flag's refusals are the launcher's own: a pair that is not NAME=VALUE, a
// name the stored task would refuse (task.ShardEnvNameProblem), a name a
// workflow secret sets in the job (F28, which task.Validate cannot see), and
// any --env on a mode: review recipe, which runs no verify of its own. A
// follow-up keeps its chain's map unless it names its own, and a repeated
// --run-id compares it as it compares the verify scope.

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"
)

// TestRunEnvWritesTask: --env is repeatable and its pairs land in the task's
// shard_env, on the wire under the name the runner reads; a launch that names
// no variable writes no key at all.
//
// Mutation (drop ShardEnv from buildAttemptSpec's spec literal): the task
// carries no map and this fails on its first assertion.
func TestRunEnvWritesTask(t *testing.T) {
	f := newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--env", "RUN_E2E=1", "--env", "LIVE=yes", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, "20261018-120000-abcd")
	want := map[string]string{"RUN_E2E": "1", "LIVE": "yes"}
	if !maps.Equal(spec.ShardEnv, want) {
		t.Fatalf("task shard_env = %v, want %v", spec.ShardEnv, want)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(taskJSON(t, f, "20261018-120000-abcd")), &doc); err != nil {
		t.Fatal(err)
	}
	got, ok := doc["shard_env"].(map[string]any)
	if !ok || got["RUN_E2E"] != "1" || got["LIVE"] != "yes" {
		t.Fatalf("task.json shard_env = %v", doc["shard_env"])
	}

	// No --env writes no key: such a task is byte-identical to what the
	// previous release wrote (task.Spec.ShardEnv's own note).
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261018-120001-abcd", "Add a feature"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(taskJSON(t, f, "20261018-120001-abcd"), "shard_env") {
		t.Fatal("a launch that named no variable wrote a shard_env key")
	}
}

// TestRunEnvRefusals: each refusal names its cause and stores nothing — a pair
// that is not NAME=VALUE, a name the task would refuse, and a name a workflow
// secret sets in the job.
func TestRunEnvRefusals(t *testing.T) {
	cases := []struct {
		name   string
		want   string
		env    string
		secret bool
	}{
		{name: "a pair with no value", want: "is not NAME=VALUE", env: "RUN_E2E"},
		{name: "a pair with no name", want: "is not NAME=VALUE", env: "=1"},
		{name: "a name that is not upper-case", want: "upper-case environment variable name", env: "run_e2e=1"},
		{name: "a name with a dash", want: "upper-case environment variable name", env: "RUN-E2E=1"},
		{name: "a name Fugaro sets", want: "is reserved", env: "PATH=/usr/bin"},
		{name: "a reserved family", want: "is reserved", env: "FUGARO_DEBUG=1"},
		{name: "a name that changes how a run behaves", want: "is reserved", env: "GOFLAGS=-run=^$"},
		{name: "a name a workflow secret sets", want: "is set by the workflow's secret", env: "RUN_E2E=1", secret: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			if tc.secret {
				repoConfigWithShardSecret(t)
			}
			wantRefused(t, f, tc.want, "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
				"--env", tc.env, "Add a feature")
		})
	}
}

// TestRunEnvRefusedOnReview: a review run reviews a pull request and runs no
// verify of its own, so the variables would reach no shard; --env is refused.
func TestRunEnvRefusedOnReview(t *testing.T) {
	f := newCloudFixture(t)
	wantRefused(t, f, "reviews a pull request", "run", "--repo", "acme/app", "--run-id", "20261018-120000-abcd",
		"--recipe", "review-only", "--pr", "7", "--env", "RUN_E2E=1")
}

// TestRunEnvRepeatCompares: a repeated --run-id compares the variables, as it
// compares the verify scope — the same map reports the stored launch, and a
// different one is refused as a different task rather than silently reusing
// the stored task's map.
func TestRunEnvRepeatCompares(t *testing.T) {
	newCloudFixture(t)
	const id = "20261018-120000-abcd"
	launch := func(env string) error {
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "--env", env, "Add a feature")
		return err
	}
	if err := launch("RUN_E2E=1"); err != nil {
		t.Fatal(err)
	}
	if err := launch("RUN_E2E=1"); err != nil {
		t.Fatalf("the same --env must repeat the stored launch: %v", err)
	}
	err := launch("RUN_E2E=2")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "already holds a different task") {
		t.Fatalf("a repeat with a different --env = %v, want a refusal naming the different task", err)
	}
}

// TestFollowupKeepsShardEnv: a follow-up keeps its chain's variables, and
// naming its own replaces the map whole.
func TestFollowupKeepsShardEnv(t *testing.T) {
	f := newCloudFixture(t)
	root := firstRunSpec(rootID)
	root.ShardEnv = map[string]string{"RUN_E2E": "1", "LIVE": "yes"}
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	writeRecord(t, f, rootID, rec)

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, fuID)
	if !maps.Equal(spec.ShardEnv, root.ShardEnv) {
		t.Fatalf("follow-up shard_env = %v, want the chain's %v", spec.ShardEnv, root.ShardEnv)
	}

	// The first follow-up is finished before the second launches, as in the
	// verify-scope test: a run still in flight on the PR is a chain a
	// follow-up refuses to join (resolvePR), and the second follow-up is
	// about the variables, not that guard.
	override := wallRunIDAt(0, "130000", "cafe")
	fuRec := prRecord(fuID, "", 7, 1)
	fuRec.Branch, fuRec.StartedAt = "fugaro/"+rootID, time.Now().Add(-24*time.Hour)
	writeRecord(t, f, fuID, fuRec)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", override,
		"--env", "LIVE=no", "also rename x"); err != nil {
		t.Fatal(err)
	}
	spec = readSpec(t, f, override)
	want := map[string]string{"LIVE": "no"}
	if !maps.Equal(spec.ShardEnv, want) {
		t.Fatalf("follow-up shard_env = %v, want the flags' %v", spec.ShardEnv, want)
	}
}

// repoConfigWithShardSecret answers the launch's read of the repository's
// fugaro.yaml with the web workflow mounting one secret whose env: is
// RUN_E2E, the name --env must not shadow (F28).
func repoConfigWithShardSecret(t *testing.T) {
	t.Helper()
	prev := readRepoConfigAtRef
	readRepoConfigAtRef = func(_ context.Context, e *cloudEnv, repo, _ string) ([]byte, error) {
		provider := e.localRepoProvider(repo)
		if provider == "" {
			provider = "github"
		}
		yaml := strings.Replace(cloudRepoYAML, "PROVIDER", provider, 1)
		yaml = strings.Replace(yaml, "  web:\n    checkout: clone\n",
			"  web:\n    checkout: clone\n    secrets:\n      - name: ci-token\n        env: RUN_E2E\n", 1)
		return []byte(yaml), nil
	}
	t.Cleanup(func() { readRepoConfigAtRef = prev })
}
