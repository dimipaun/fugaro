package skillset

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func layout(t *testing.T) string {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"tools/.claude-plugin/plugin.json": `{"name":"tools","mcpServers":{"x":{}}}`,
		"tools/skills/fmt/SKILL.md":        "format",
		"tools/hooks/fmt.sh":               "#!/bin/sh\n",
		"lint/SKILL.md":                    "lint",
		"lint/ref.md":                      "ref",
		"commands/ship.md":                 "ship",
		"README.md":                        "not published",
		"notes/x.md":                       "not published",
	})
	if err := os.Chmod(filepath.Join(dir, "tools/hooks/fmt.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSkillsPublishLayout(t *testing.T) {
	set, err := Collect(layout(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range set.Files {
		got = append(got, f.Plugin+"/"+f.Path+":"+f.Mode)
	}
	want := []string{
		"project/commands/ship.md:0644",
		"project/skills/lint/SKILL.md:0644",
		"project/skills/lint/ref.md:0644",
		"tools/.claude-plugin/plugin.json:0644",
		"tools/hooks/fmt.sh:0755",
		"tools/skills/fmt/SKILL.md:0644",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("files =\n%q\nwant\n%q", got, want)
	}
	if !slices.Equal(set.MCP, []string{"tools"}) {
		t.Errorf("MCP = %q", set.MCP)
	}
	if !slices.Equal(set.Skipped, []string{"README.md", "notes/"}) {
		t.Errorf("Skipped = %q", set.Skipped)
	}
	if !slices.Equal(set.Plugins(), []string{"project", "tools"}) {
		t.Errorf("Plugins = %q", set.Plugins())
	}
	data, err := set.Manifest().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseManifest(data); err != nil {
		t.Fatalf("the published manifest does not parse: %v", err)
	}
}

func TestSkillsPublishRefusesFugaro(t *testing.T) {
	for _, name := range []string{"fugaro", "project", "bad name"} {
		dir := t.TempDir()
		write(t, dir, map[string]string{name + "/.claude-plugin/plugin.json": "{}"})
		if _, err := Collect(dir); err == nil {
			t.Errorf("plugin %q accepted", name)
		}
	}
}

func TestSkillsPublishRefusesSymlink(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "credentials")
	write(t, filepath.Dir(secret), map[string]string{"credentials": "x"})
	for _, at := range []string{"lint/creds.md", "lnk", "tools/hooks/creds"} {
		dir := layout(t)
		if err := os.Symlink(secret, filepath.Join(dir, at)); err != nil {
			t.Fatal(err)
		}
		_, err := Collect(dir)
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("a symlink at %s: err = %v", at, err)
		}
	}
}

func TestSkillsPublishCaps(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{}
	for i := 0; i <= MaxFiles; i++ {
		files["lint/f/"+strconv.Itoa(i)] = ""
	}
	files["lint/SKILL.md"] = "x"
	write(t, dir, files)
	if _, err := Collect(dir); err == nil || !strings.Contains(err.Error(), "files") {
		t.Fatalf("over the file cap: err = %v", err)
	}
}

type memStore struct {
	objects  map[string][]byte
	manifest []byte
	creates  int
	order    []string
}

func (m *memStore) Exists(_ context.Context, key string) (bool, error) {
	_, ok := m.objects[key]
	return ok, nil
}

func (m *memStore) Create(_ context.Context, key string, data []byte) error {
	m.objects[key] = data
	m.creates++
	m.order = append(m.order, key)
	return nil
}

func (m *memStore) PutManifest(_ context.Context, data []byte) error {
	m.manifest = data
	m.order = append(m.order, ManifestKey)
	return nil
}

func TestSkillsPublishDedup(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"a/SKILL.md": "same", "b/SKILL.md": "same", "c/SKILL.md": "other"})
	set, err := Collect(dir)
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{objects: map[string][]byte{}}
	_, n, err := Publish(context.Background(), st, set)
	if err != nil || n != 2 || st.creates != 2 {
		t.Fatalf("first publish: uploaded %d, creates %d, %v", n, st.creates, err)
	}
	if st.order[len(st.order)-1] != ManifestKey {
		t.Errorf("the manifest is not written last: %q", st.order)
	}
	_, n, err = Publish(context.Background(), st, set)
	if err != nil || n != 0 || st.creates != 2 {
		t.Fatalf("second publish uploaded %d (creates %d), want none: %v", n, st.creates, err)
	}
	m, err := ParseManifest(st.manifest)
	if err != nil || len(m.Files) != 3 {
		t.Fatalf("manifest = %+v, %v", m, err)
	}
}

func TestSkillsPublishEmptyFolderEmptiesTheSet(t *testing.T) {
	set, err := Collect(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := &memStore{objects: map[string][]byte{}}
	data, _, err := Publish(context.Background(), st, set)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(data)
	if err != nil || len(m.Files) != 0 || PinOf(data, m) != nil {
		t.Fatalf("an empty publish = %+v, %v", m, err)
	}
}

func TestSkillsPublishRefusesSecret(t *testing.T) {
	dir := layout(t)
	// Built from parts: no secret-shaped literal in this file.
	token := "gh" + "p_" + strings.Repeat("A1b2", 9)
	write(t, dir, map[string]string{"lint/ref.md": "intro\nuse " + token + "\n"})
	_, err := Collect(dir)
	if err == nil || !strings.Contains(err.Error(), "lint/ref.md line 2 looks like a GitHub token") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), token[4:]) {
		t.Fatalf("the refusal repeats the token: %v", err)
	}
}

func TestSkillsPublishRefusesNonObjectPluginJSON(t *testing.T) {
	for _, body := range []string{`[]`, `"x"`, `null`, `7`, `{`} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "tools", ".claude-plugin"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, dir, map[string]string{"tools/.claude-plugin/plugin.json": body})
		if _, err := Collect(dir); err == nil {
			t.Errorf("plugin.json %q accepted", body)
		}
	}
}
