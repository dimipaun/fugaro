package cli

//fugaro:labels skills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/skillset"
)

func skillsDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, body := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func manifestPath(f *cloudFixture) string {
	return filepath.Join(f.dir, "runs", filepath.FromSlash(skillset.ManifestKey))
}

func TestSkillsPublishWritesTheStore(t *testing.T) {
	f := newCloudFixture(t)
	noAgentSession(t)
	dir := skillsDir(t, map[string]string{
		"lint/SKILL.md":                    "lint",
		"tools/.claude-plugin/plugin.json": `{"name":"tools","mcpServers":{}}`,
	})
	out, errOut, err := execute(t, "skills", "publish", dir)
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "published 2 files in project, tools (2 new)") {
		t.Errorf("out = %q", out)
	}
	if !strings.Contains(errOut, "MCP servers in tools will not start") {
		t.Errorf("stderr = %q", errOut)
	}
	data, err := os.ReadFile(manifestPath(f))
	if err != nil {
		t.Fatal(err)
	}
	m, err := skillset.ParseManifest(data)
	if err != nil || len(m.Files) != 2 {
		t.Fatalf("manifest = %+v, %v", m, err)
	}
	for _, file := range m.Files {
		if _, err := os.Stat(filepath.Join(f.dir, "runs", filepath.FromSlash(skillset.ObjectKey(file.SHA256)))); err != nil {
			t.Errorf("object of %s missing: %v", file.Path, err)
		}
	}

	out, _, err = execute(t, "skills", "ls", "--json")
	var pin skillset.Pin
	if err != nil || json.Unmarshal([]byte(out), &pin) != nil || len(pin.Files) != 2 || pin.ManifestSHA256 == "" {
		t.Fatalf("ls --json = %s, %v", out, err)
	}

	// An empty folder empties the set.
	if _, _, err := execute(t, "skills", "publish", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "skills", "ls")
	if err != nil || !strings.Contains(out, "publishes no skills") {
		t.Fatalf("ls after emptying = %q, %v", out, err)
	}
}

func TestSkillsLs(t *testing.T) {
	newCloudFixture(t)
	out, _, err := execute(t, "skills", "ls", "--json")
	if err != nil || strings.TrimSpace(out) != "{\n  \"manifest_sha256\": \"\",\n  \"files\": []\n}" {
		t.Fatalf("ls --json with no manifest = %q, %v", out, err)
	}
}

func TestSkillsPublishRefusesAgentSession(t *testing.T) {
	f := newCloudFixture(t)
	agentSession(t)
	dir := skillsDir(t, map[string]string{"lint/SKILL.md": "lint"})
	_, _, err := execute(t, "skills", "publish", dir)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "nothing was published") || !strings.Contains(err.Error(), "CLAUDECODE") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(manifestPath(f)); err == nil {
		t.Fatal("an agent session published skills")
	}
}

func TestSkillsPublishRefusesFugaroPlugin(t *testing.T) {
	f := newCloudFixture(t)
	noAgentSession(t)
	dir := skillsDir(t, map[string]string{"fugaro/.claude-plugin/plugin.json": "{}", "lint/SKILL.md": "x"})
	_, _, err := execute(t, "skills", "publish", dir)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("err = %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.dir, "runs", "fugaro", "skills")); len(entries) != 0 {
		t.Fatalf("a refused publish wrote %d entries", len(entries))
	}
}

func TestSkillsPublishGate(t *testing.T) {
	f := newCloudFixture(t)
	noAgentSession(t)
	settingsAccessCloudRoles(t, f,
		userStored(t, settingsAccessRepoUser, accesslib.RoleAdmin, "bitbucket/acme/sandbox"),
		userStored(t, settingsAccessProjectUser, accesslib.RoleAdmin, "project"),
	)
	dir := skillsDir(t, map[string]string{"lint/SKILL.md": "lint"})

	userPairAs(t, settingsAccessRepoUser)
	_, _, err := execute(t, "skills", "publish", dir)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "admin at project scope") {
		t.Fatalf("a repository-scoped admin: %v", err)
	}
	if _, err := os.Stat(manifestPath(f)); err == nil {
		t.Fatal("the refused publish wrote the manifest")
	}
	userPairAs(t, settingsAccessProjectUser)
	if _, _, err := execute(t, "skills", "publish", dir); err != nil {
		t.Fatalf("the project admin was refused: %v", err)
	}
}
