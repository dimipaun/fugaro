package runner_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

const buildAndTestRecipe = "version: 1\nname: build-test\nsteps:\n  - check: { command: build }\n  - review: {}\n"

// buildShardCfg is the gate fixture at version 2 with commands.build as two
// shards: api runs only for a change under api/, web only under web/, so the
// gate's own checkout (no change) selects neither unless it asks for all.
func buildShardCfg(t *testing.T, apiRun, webRun, test string) string {
	t.Helper()
	cfg := gateCfg(t, "build-test", 1, test, "", "")
	cfg = strings.Replace(cfg, "version: 1\n", "version: 2\n", 1)
	cfg = strings.Replace(cfg, "      test: "+yamlQuote(test)+"\n", "      test: ["+yamlQuote(test)+"]\n", 1)
	next := strings.Replace(cfg, "      build: sh build.sh\n",
		"      build:\n        - {name: api, run: ["+yamlQuote(apiRun)+"], when: {changed: ['api/**']}}\n"+
			"        - {name: web, run: ["+yamlQuote(webRun)+"], when: {changed: ['web/**']}}\n", 1)
	if next == cfg {
		t.Fatal("fixture has no commands.build line")
	}
	return next
}

// TestBootstrapHandsBuildShards: the settings bootstrap writes carry the
// workflow's build shards, and a workflow without any carries none.
func TestBootstrapHandsBuildShards(t *testing.T) {
	h := newHarnessFiles(t, buildShardCfg(t, "true", "true", "true"), nil, gateFiles("build-test", buildAndTestRecipe))
	if _, err := h.run(t, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	var s verify.Settings
	raw, err := os.ReadFile(filepath.Join(h.deps.StateDir, "workflow.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.BuildShards) != 2 || s.BuildShards[0].Name != "api" || s.BuildShards[1].When.Changed[0] != "web/**" {
		t.Fatalf("settings carry build shards %+v", s.BuildShards)
	}
	if len(s.Shards) != 0 {
		t.Errorf("test shards = %+v, want none", s.Shards)
	}
}

// TestPromptBuildShards: the build rule names the build shards and the flag
// that narrows a build, and a build with no shards says neither.
func TestPromptBuildShards(t *testing.T) {
	d := runner.PromptData{Branch: "fugaro/x", Base: "main", StateDir: "/s", BuildConfigured: true,
		BuildShards: []config.Shard{{Name: "api"}, {Name: "web"}}}
	got := runner.SystemPrompt(d, "", "")
	for _, want := range []string{"build runs as shards: api, web", "`fugaro verify build --shard <name>`"} {
		if !strings.Contains(got, want) {
			t.Errorf("a build-sharded brief does not say %q:\n%s", want, got)
		}
	}
	d.BuildShards = nil
	if plain := runner.SystemPrompt(d, "", ""); strings.Contains(plain, "build --shard") || strings.Contains(plain, "build runs as shards") {
		t.Errorf("an unsharded build names shards:\n%s", plain)
	}

	cfg := shardedCfg(t)
	cfg = strings.Replace(cfg, "      build: [sh build.sh]\n", "      build:\n        - {name: api, run: [sh build.sh]}\n        - {name: web, run: [sh build.sh]}\n", 1)
	h := newHarness(t, cfg, nil)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if sys := h.agent.calls[0].AppendSystemPrompt; !strings.Contains(sys, "build runs as shards: api, web") {
		t.Errorf("a run's implement prompt does not name its build shards:\n%s", sys)
	}
}

// TestBuildRecordNeverReady: a passing build record is never the verified test
// readiness asks for (D4330); the same record as a test is, so the check bites.
func TestBuildRecordNeverReady(t *testing.T) {
	const sha = "abcdef1234567890abcdef1234567890abcdef12"
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	rec := verify.Record{N: 1, Kind: verify.KindTest, HeadSHA: sha, CleanTree: true, Passed: true}
	decide := func() runner.Decision {
		return runner.Decide([]verify.Record{rec}, sha, ship, runner.FindingsPolicy{}, nil, runner.HandBack{}, false, false)
	}
	if d := decide(); !d.Ready {
		t.Fatalf("control: a passing test record is not ready: %+v", d)
	}
	rec.Kind = verify.KindBuild
	if d := decide(); d.Ready {
		t.Fatalf("a build record made the run ready: %+v", d)
	}
}
