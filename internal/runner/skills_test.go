package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/skillset"
	"github.com/dimipaun/fugaro/internal/task"
)

type memObjects map[string][]byte

func (m memObjects) ReadMaxStrict(_ context.Context, key string, limit int) ([]byte, int64, error) {
	d, ok := m[key]
	if !ok {
		return nil, 0, blobx.ErrNotExist
	}
	if len(d) > limit {
		return nil, 0, blobx.ErrTooLarge
	}
	return d, 1, nil
}

func pinOf(objs memObjects, files map[string]string, modes map[string]string) *skillset.Pin {
	pin := &skillset.Pin{ManifestSHA256: strings.Repeat("a", 64)}
	for key, body := range files {
		plugin, path, _ := strings.Cut(key, "/")
		sum := sha256.Sum256([]byte(body))
		sha := hex.EncodeToString(sum[:])
		objs[skillset.ObjectKey(sha)] = []byte(body)
		mode := modes[key]
		if mode == "" {
			mode = skillset.ModeFile
		}
		pin.Files = append(pin.Files, skillset.File{Plugin: plugin, Path: path, SHA256: sha, Size: int64(len(body)), Mode: mode})
	}
	return pin
}

func TestRunnerLaysOutPinnedSkills(t *testing.T) {
	objs := memObjects{}
	pin := pinOf(objs, map[string]string{
		"project/skills/lint/SKILL.md":     "lint",
		"tools/.claude-plugin/plugin.json": `{"name":"tools"}`,
		"tools/hooks/fmt.sh":               "#!/bin/sh\n",
	}, map[string]string{"tools/hooks/fmt.sh": skillset.ModeExec})
	root := filepath.Join(t.TempDir(), "skills")
	dirs, err := LayOutSkills(context.Background(), objs, pin, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 2 || dirs[0] != filepath.Join(root, "project") || dirs[1] != filepath.Join(root, "tools") {
		t.Fatalf("dirs = %q", dirs)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "project/skills/lint/SKILL.md")); string(b) != "lint" {
		t.Errorf("SKILL.md = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "project/.claude-plugin/plugin.json")); string(b) != `{"name":"project"}` {
		t.Errorf("the loose skills got no plugin.json: %q", b)
	}
	if fi, err := os.Stat(filepath.Join(root, "tools/hooks/fmt.sh")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("hook mode = %v, %v", fi, err)
	}
}

func TestRunnerRefusesMismatchedSkill(t *testing.T) {
	objs := memObjects{}
	pin := pinOf(objs, map[string]string{"project/skills/lint/SKILL.md": "lint"}, nil)
	objs[skillset.ObjectKey(pin.Files[0].SHA256)] = []byte("pois")
	root := filepath.Join(t.TempDir(), "skills")
	_, err := LayOutSkills(context.Background(), objs, pin, root)
	if err == nil || !strings.Contains(err.Error(), "project/skills/lint/SKILL.md does not match") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "project/skills/lint/SKILL.md")); err == nil {
		t.Fatal("a mismatched object reached the plugin folder")
	}
	objs[skillset.ObjectKey(pin.Files[0].SHA256)] = []byte("longer")
	if _, err := LayOutSkills(context.Background(), objs, pin, filepath.Join(t.TempDir(), "s")); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("a longer object: err = %v", err)
	}
}

type refusingObjects struct{}

func (refusingObjects) ReadMaxStrict(context.Context, string, int) ([]byte, int64, error) {
	return nil, 0, blobx.ErrForbidden
}

func TestRefusedReadNamesUpdate(t *testing.T) {
	pin := pinOf(memObjects{}, map[string]string{"project/SKILL.md": "x"}, nil)
	_, err := LayOutSkills(context.Background(), refusingObjects{}, pin, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "run fugaro update") {
		t.Fatalf("err = %v", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %s", len(err.Error()), err)
	}
}

func TestPluginMCPDropped(t *testing.T) {
	objs := memObjects{}
	pin := pinOf(objs, map[string]string{
		"tools/.claude-plugin/plugin.json": `{"name":"tools","mcpServers":{"db":{"command":"x"}}}`,
		"tools/.mcp.json":                  `{"mcpServers":{}}`,
	}, nil)
	root := t.TempDir()
	if _, err := LayOutSkills(context.Background(), objs, pin, root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "tools/.mcp.json")); err == nil {
		t.Error(".mcp.json was laid out")
	}
	b, _ := os.ReadFile(filepath.Join(root, "tools/.claude-plugin/plugin.json"))
	if strings.Contains(string(b), "mcpServers") || !strings.Contains(string(b), `"name":"tools"`) {
		t.Errorf("plugin.json = %s", b)
	}
}

// A review, artifact or evaluate run never loads the pinned folders, so it
// neither downloads the set nor needs the bucket for it; a coding or rebase
// run still lays it out.
func TestLayOutSkillsSkipsReviewArtifactAndEvaluateRuns(t *testing.T) {
	for name, edit := range map[string]func(*run){
		"review":   func(r *run) { r.review = true },
		"artifact": func(r *run) { r.artifact = true },
		"evaluate": func(r *run) { r.evaluate = true },
		"coding":   func(*run) {},
		"rebase":   func(r *run) { r.rebase = true },
	} {
		r := svcRun(t, func(r *run) {
			r.spec = &task.Spec{Version: 1, Skills: &skillset.Pin{ManifestSHA256: strings.Repeat("a", 64)}}
			r.d.Bucket = nil
			edit(r)
		})
		err := r.layOutSkills(t.Context())
		if skipped := name != "coding" && name != "rebase"; skipped != (err == nil) {
			t.Errorf("%s: layOutSkills = %v", name, err)
		}
	}
}
