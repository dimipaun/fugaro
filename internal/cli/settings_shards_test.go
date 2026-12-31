package cli

//fugaro:labels settings

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// settingsShardRepoYAML is commandListRepoYAML's file with its test written as
// a list of shards at version 2 (test-shards T1, R1): the shape settings shows
// as JSON and never writes (T8, R9).
func settingsShardRepoYAML(extra string) string {
	return `version: 2
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      build:
        - go build ./...
      test:
        - name: cli
          run:
            - go test ./...
          when:
            changed: ["cli/**"]
        - name: unit
          run:
            - go vet ./...
` + extra
}

// settingsShardLayer is the project layer fixture at version 2 whose template svc
// carries a sharded test, the second scope R9 names.
const settingsShardLayer = `version: 2
project: aurora
gcp_project: proj-1234
defaults:
  git: { provider: github }
  agent: { model: claude-sonnet-5-5, models: { reviewer: claude-opus-5, background: claude-haiku-4-5 } }
templates:
  svc:
    commands:
      build: [sh build.sh]
      test:
        - name: cli
          run: [go test ./...]
`

// shardJSON is the shards of settingsShardRepoYAML as the read prints them: the
// JSON array of the decoded shards, the form R9 (D3972) shows and settings set
// refuses to write over.
const shardJSON = `[{"name":"cli","run":["go test ./..."],"when":{"changed":["cli/**"]}},{"name":"unit","run":["go vet ./..."],"when":{}}]`

// TestSettingsShowsShards is T8's red step: a sharded commands.test prints as
// the JSON array of its shards, at a repository scope and at a layer template's,
// rather than the joined fallback string a reader that never learned shards
// runs.
func TestSettingsShowsShards(t *testing.T) {
	t.Run("workflow", func(t *testing.T) {
		settingsWriteHome(t)
		commandListRepoCheckout(t, settingsShardRepoYAML(""))
		doc := readSettingsJSON(t, "workflows.*.commands.test", "--repo", "owner/repo-a")
		row := rowOf(t, doc, "workflows.*.commands.test", "repo:owner/repo-a")
		if row.Value == nil || *row.Value != shardJSON {
			t.Fatalf("the read prints %q, want the shards as JSON %q", deref(row.Value), shardJSON)
		}
	})

	t.Run("layer template", func(t *testing.T) {
		settingsFixture(t, "")
		settingsInLayersProject(t)
		if err := localcfg.SaveReposCache(os.Getenv, "aurora", localcfg.SharedCacheEntry{
			GCPProject: "proj-1234", Bucket: "fugaro-runs-proj-1234",
			CheckedAt: time.Now(), YAML: settingsShardLayer,
		}); err != nil {
			t.Fatal(err)
		}
		doc := readSettingsJSON(t, "layer.templates.*.commands.test")
		row := rowOf(t, doc, "layer.templates.*.commands.test", "project")
		const want = `[{"name":"cli","run":["go test ./..."],"when":{}}]`
		if row.Value == nil || *row.Value != want {
			t.Fatalf("the layer read prints %q, want the shards as JSON %q", deref(row.Value), want)
		}
	})
}

// TestSettingsSetRefusesShards: R9 (D3972) — a sharded commands.test has no
// generic write, so settings set is refused, naming fugaro.yaml, and the file
// is left as it was.
func TestSettingsSetRefusesShards(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, settingsShardRepoYAML(""))
	before := readFileString(t, path)
	noTerminal(t)
	out, _, err := execute(t, "settings", "set", "workflows.web.commands.test", "go test ./...",
		"--layer", "repo", "--executable-changes")
	if err == nil {
		t.Fatalf("settings set wrote a value over a sharded test:\n%s", out)
	}
	if !strings.Contains(err.Error(), "fugaro.yaml") {
		t.Errorf("the refusal does not name fugaro.yaml: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

const buildShardRepoYAML = `version: 2
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      build:
        - name: api
          run:
            - go build ./...
          when:
            changed: ["api/**"]
      test:
        - go test ./...
`

func TestSettingsShowsBuildShards(t *testing.T) {
	settingsWriteHome(t)
	commandListRepoCheckout(t, buildShardRepoYAML)
	doc := readSettingsJSON(t, "workflows.*.commands.build", "--repo", "owner/repo-a")
	row := rowOf(t, doc, "workflows.*.commands.build", "repo:owner/repo-a")
	const want = `[{"name":"api","run":["go build ./..."],"when":{"changed":["api/**"]}}]`
	if row.Value == nil || *row.Value != want {
		t.Fatalf("the read prints %q, want the shards as JSON %q", deref(row.Value), want)
	}
}

func TestSettingsRefusesBuildShardWrite(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, buildShardRepoYAML)
	before := readFileString(t, path)
	noTerminal(t)
	out, _, err := execute(t, "settings", "set", "workflows.web.commands.build", "go build ./...",
		"--layer", "repo", "--executable-changes")
	if err == nil {
		t.Fatalf("settings set wrote a value over a sharded build:\n%s", out)
	}
	if !strings.Contains(err.Error(), "commands.build") || !strings.Contains(err.Error(), "fugaro.yaml") {
		t.Errorf("the refusal does not name commands.build and fugaro.yaml: %v", err)
	}
	if readFileString(t, path) != before {
		t.Error("the refused write changed fugaro.yaml")
	}
}

func TestSettingsSetWritesUnshardedBuild(t *testing.T) {
	settingsWriteHome(t)
	path := commandListRepoCheckout(t, commandListRepoYAML(""))
	noTerminal(t)
	if out, _, err := execute(t, "settings", "set", "workflows.web.commands.build", "make build",
		"--layer", "repo", "--executable-changes"); err != nil {
		t.Fatalf("settings set refused an unsharded build: %v\n%s", err, out)
	}
	if !strings.Contains(readFileString(t, path), "make build") {
		t.Error("the write did not land in fugaro.yaml")
	}
}
