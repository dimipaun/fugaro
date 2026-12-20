package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/skillset"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// bucketStore is the publish side's store over the harness's bucket, as the
// CLI's adapter is over the runs bucket.
type bucketStore struct{ b *blob.Bucket }

func (s bucketStore) Exists(ctx context.Context, key string) (bool, error) {
	return s.b.Exists(ctx, key)
}

func (s bucketStore) Create(ctx context.Context, key string, data []byte) error {
	return s.b.WriteAll(ctx, key, data, nil)
}

func (s bucketStore) PutManifest(ctx context.Context, data []byte) error {
	return s.b.WriteAll(ctx, skillset.ManifestKey, data, nil)
}

// TestSkillsEndToEnd: a folder is published (S1), the launch pins the
// manifest it finds (S2, here by the same PinOf the launch calls) and the
// runner lays the set out and hands the implement stage one --plugin-dir per
// plugin (S4). The repo's MCP declaration never reaches the laid-out plugin.
func TestSkillsEndToEnd(t *testing.T) {
	src := t.TempDir()
	testutil.WriteFiles(t, src, map[string]string{
		"lint/SKILL.md":                  "---\nname: lint\n---\nRun the linter.\n",
		"commands/ship.md":               "Ship it.\n",
		"fmt/.claude-plugin/plugin.json": `{"name":"fmt","mcpServers":{"x":{"command":"x"}}}`,
		"fmt/skills/fmt/SKILL.md":        "---\nname: fmt\n---\nFormat.\n",
		"fmt/.mcp.json":                  `{"mcpServers":{"x":{"command":"x"}}}`,
	})
	set, err := skillset.Collect(src)
	if err != nil {
		t.Fatal(err)
	}

	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "Add a feature"}
	h := newHarness(t, "", spec)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	ctx := context.Background()
	if _, _, err := skillset.Publish(ctx, bucketStore{h.bucket}, set); err != nil {
		t.Fatal(err)
	}
	data, err := h.bucket.ReadAll(ctx, skillset.ManifestKey)
	if err != nil {
		t.Fatal(err)
	}
	m, err := skillset.ParseManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	spec.Skills = skillset.PinOf(data, m)
	if spec.Skills == nil {
		t.Fatal("the published set pinned nothing")
	}
	if err := h.store.WriteTask(ctx, spec); err != nil {
		t.Fatal(err)
	}

	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(h.deps.StateDir, "skills")
	want := []string{filepath.Join(root, "fmt"), filepath.Join(root, "project")}
	got := slices.Clone(h.agent.calls[0].PluginDirs)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("implement plugin dirs = %q, want %q", got, want)
	}
	for _, p := range []string{"project/skills/lint/SKILL.md", "project/commands/ship.md", "project/.claude-plugin/plugin.json", "fmt/skills/fmt/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("%s was not laid out: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "fmt", ".mcp.json")); err == nil {
		t.Error("the plugin's .mcp.json was laid out")
	}
	manifest, err := os.ReadFile(filepath.Join(root, "fmt", ".claude-plugin", "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifest), "mcpServers") {
		t.Errorf("plugin.json kept mcpServers: %s", manifest)
	}
}
