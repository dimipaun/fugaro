package cli

//fugaro:labels config

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// shardedLayer is testProjectLayer at version 2 whose svc template's test is two
// shards: a version-2 layer's six command keys are lists, and the cli shard's
// rerun_failed is the one line a test moves, so a change to it alone leaves the
// joined commands.test string untouched. sync's rerun_failed is fixed.
func shardedLayer(cliRerun string) string {
	return `version: 2
project: aurora
gcp_project: proj-1234
defaults:
  git: { provider: github }
` + testProjectLayerAgent + `templates:
  svc:
    commands:
      build: [sh build.sh]
      test:
        - name: cli
          run: [sh cli.sh]
          rerun_failed: ` + cliRerun + `
        - name: sync
          run: [sh sync.sh]
          rerun_failed: { command: "sh sync.sh {id}", each: "{id}" }
default_template: svc
`
}

// TestExecutableKeysShardRerun pins F13: a change to a shard's own
// rerun_failed is shell and is gated as such, under a per-shard key, even
// though the joined commands.test string it is not part of does not move;
// an unchanged shard reports nothing.
func TestExecutableKeysShardRerun(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	prev := shardedLayer(`{ command: "sh cli.sh -k {id}", each: "-k {id}" }`)
	publishedLayer(t, f, prev)
	noAgentSession(t)

	// Only the cli shard's rerun command moves; its run, sync and the workflow
	// fallback are identical.
	next := shardedLayer(`{ command: "sh cli2.sh -k {id}", each: "-k {id}" }`)
	_, errOut, err := execute(t, "config", "publish", layerFile(t, next))
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--executable-changes") {
		t.Fatalf("stderr %q, err %v", errOut, err)
	}
	if !strings.Contains(errOut, "EXECUTABLE CHANGES") {
		t.Fatalf("stderr %q has no banner", errOut)
	}
	want := `template svc: commands.test[cli].rerun_failed.command: "sh cli.sh -k {id}" -> "sh cli2.sh -k {id}"`
	if !strings.Contains(errOut, want) {
		t.Fatalf("stderr %q does not name the shard's rerun change %q", errOut, want)
	}
	// sync is unchanged, so it reports nothing: the label never appears.
	if strings.Contains(errOut, config.ShardRerunExecutableKey("sync", "command")) {
		t.Fatalf("stderr %q names the unchanged shard", errOut)
	}
	if bucketText(t, f, config.ReposKey) != prev {
		t.Fatal("published despite the gated change")
	}

	// With the flag the publish lands, and republishing the same text reports
	// no executable change at all.
	if _, _, err := execute(t, "config", "publish", "--executable-changes", layerFile(t, next)); err != nil {
		t.Fatal(err)
	}
	_, errOut, err = execute(t, "config", "publish", "--executable-changes", layerFile(t, next))
	if err != nil || strings.Contains(errOut, "EXECUTABLE") {
		t.Fatalf("stderr %q, err %v", errOut, err)
	}
}
