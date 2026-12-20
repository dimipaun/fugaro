package localcfg

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cfgBase = `version: 1
name: aurora
gcp_project: my-project
region: us-central1
runs_bucket: my-runs
`

func cfgDir(t *testing.T, project, local string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "aurora.yaml")
	if err := os.WriteFile(p, []byte(project), 0o600); err != nil {
		t.Fatal(err)
	}
	if local != "" {
		if err := os.WriteFile(localPathOf(p), []byte(local), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLoadJoinsLocalFile(t *testing.T) {
	p := cfgDir(t, cfgBase+"commit_name: shared-value\n", "commit_name: Local Me\nuser: dimi@example.com\n")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.User != "dimi@example.com" || c.CommitName != "Local Me" {
		t.Errorf("user %q, commit_name %q: the local half must be joined, and win", c.User, c.CommitName)
	}
}

func TestLoadJoinsRefusesSecondDocument(t *testing.T) {
	for name, files := range map[string][2]string{
		"project": {cfgBase + "---\nuser: lost\n", ""},
		"local":   {cfgBase, "user: a\n---\nsetup_pending: lost\n"},
	} {
		p := cfgDir(t, files[0], files[1])
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "more than one YAML document") {
			t.Errorf("%s file with two documents: err = %v, want a refusal", name, err)
		}
	}
}

func TestLocalFileProjectKeyRefused(t *testing.T) {
	p := cfgDir(t, cfgBase, "user: me\nregion: elsewhere\n")
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), `"region"`) || !strings.Contains(err.Error(), "aurora.local.yaml") {
		t.Fatalf("want a refusal naming the key and the file, got %v", err)
	}
}

func TestWriteConfigFileSplits(t *testing.T) {
	p := cfgDir(t, cfgBase, "")
	if err := WriteConfigFile(p, []byte(cfgBase+"user: me@example.com\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, p); strings.Contains(got, "user:") || !strings.Contains(got, "name: aurora") {
		t.Errorf("project half:\n%s", got)
	}
	if got := readFile(t, localPathOf(p)); got != "user: me@example.com\n" {
		t.Errorf("local half:\n%s", got)
	}
	if fi, _ := os.Stat(localPathOf(p)); fi.Mode().Perm() != 0o600 {
		t.Errorf("local half mode %v, want 0600", fi.Mode().Perm())
	}
	c, err := Load(p)
	if err != nil || c.User != "me@example.com" {
		t.Errorf("round trip: %v, %+v", err, c)
	}
	if err := WriteConfigFile(p, []byte(cfgBase)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(localPathOf(p)); !os.IsNotExist(err) {
		t.Errorf("a write with no local key must leave no local file: %v", err)
	}
}

func TestOldFileMovesLocalKeysOnWrite(t *testing.T) {
	p := cfgDir(t, cfgBase+"user: old@example.com\nsetup_pending: x\n", "user: new@example.com\n")
	data, err := ReadConfigFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigFile(p, data); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, p); strings.Contains(got, "user:") || strings.Contains(got, "setup_pending") {
		t.Errorf("project half still holds local keys:\n%s", got)
	}
	l := readFile(t, localPathOf(p))
	if !strings.Contains(l, "new@example.com") || strings.Contains(l, "old@example.com") || !strings.Contains(l, "setup_pending") {
		t.Errorf("local half (the local value must win):\n%s", l)
	}
}

func TestWriteDropsNeverWritten(t *testing.T) {
	p := cfgDir(t, cfgBase, "")
	if err := WriteConfigFile(p, []byte(cfgBase+"bucket_url: gs://x\nregistry: r.example/x\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, p); strings.Contains(got, "bucket_url") || strings.Contains(got, "registry") {
		t.Errorf("a derived key was written:\n%s", got)
	}
}

func TestUnknownProjectKeyIgnoredOnLoad(t *testing.T) {
	p := cfgDir(t, cfgBase+"from_a_newer_release: {a: 1}\n", "")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("an unknown key must not refuse the file: %v", err)
	}
	if w := strings.Join(c.Warnings(), "\n"); strings.Count(w, "from_a_newer_release") != 1 {
		t.Errorf("want one warning naming the key, got %q", w)
	}
	p = cfgDir(t, cfgBase+"project: old\n", "")
	if _, err := Load(p); err == nil {
		t.Error("the retired project key must still be refused by name")
	}
}

func TestWriteCarriesUnknownKeys(t *testing.T) {
	p := cfgDir(t, cfgBase+"from_a_newer_release: {a: 1}\n", "")
	if err := WriteConfigFile(p, []byte(cfgBase+"user: me\n")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, p); !strings.Contains(got, "from_a_newer_release") {
		t.Errorf("the unknown key was dropped by a write:\n%s", got)
	}
}

func TestWriteLocalHalfFirst(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	dir := t.TempDir()
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(ro, "real.yaml")
	if err := os.WriteFile(real, []byte(cfgBase), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "aurora.yaml")
	if err := os.Symlink(real, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if err := WriteConfigFile(p, []byte(cfgBase+"user: me\n")); err == nil {
		t.Fatal("the project half's write should have failed")
	}
	if got := readFile(t, localPathOf(p)); got != "user: me\n" {
		t.Errorf("the local half must already be written when the project half fails: %q", got)
	}
}

func TestIntakeURLMustBeRunApp(t *testing.T) {
	for _, bad := range []string{
		"https://fugaro-intake-x.evil.com",
		"https://fugaro-intake-x.run.app.evil.com",
	} {
		if err := validIntakeURL(bad); err == nil || !strings.Contains(err.Error(), ".run.app") {
			t.Errorf("%q: err = %v, want a refusal naming .run.app", bad, err)
		}
	}
	if err := validIntakeURL("https://fugaro-intake-abcde-uc.a.run.app"); err != nil {
		t.Errorf("a Cloud Run host was refused: %v", err)
	}
}

// A write through the seam splices: the project file keeps its own bytes (flow
// spacing, comments) around the one edit, and a local key moves out by its
// lines, so a byte-identical file stays byte-identical (D4483).
func TestWriteConfigFileKeepsProjectBytes(t *testing.T) {
	const proj = cfgBase + "build: { service_account: b@x.example }\n# the repos\nrepos:\n  acme/a: { provider: github }\n"
	p := cfgDir(t, proj, "user: me@example.com\n")
	data, err := ReadConfigFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteConfigFile(p, []byte(strings.Replace(string(data), "provider: github", "provider: bitbucket", 1))); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), strings.Replace(proj, "provider: github", "provider: bitbucket", 1); got != want {
		t.Errorf("project file = %q, want %q", got, want)
	}
	if l := readFile(t, localPathOf(p)); l != "user: me@example.com\n" {
		t.Errorf("local half = %q", l)
	}

	p = cfgDir(t, cfgBase+"user: me@example.com # mine\nendpoints: { no_auth: true }\nbuild: { service_account: b@x.example }\n", "")
	data, _ = ReadConfigFile(p)
	if err := WriteConfigFile(p, data); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, p), cfgBase+"build: { service_account: b@x.example }\n"; got != want {
		t.Errorf("an old file's local keys moved out with the rest respelt: %q, want %q", got, want)
	}
	if l := readFile(t, localPathOf(p)); !strings.Contains(l, "user: me@example.com # mine") || !strings.Contains(l, "no_auth: true") {
		t.Errorf("local half = %q", l)
	}
}

// TestWriteKeepsTrailingCommentInProjectFile: a comment closing the project
// file stays there, once, through a write with a change and repeated writes;
// the local half gets none of it and the project file none of the local half.
func TestWriteKeepsTrailingCommentInProjectFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aurora.yaml")
	project := cfgBase + "# tail note\n"
	if err := os.WriteFile(path, []byte(project), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LocalHalfPath(path), []byte("# who I am\nuser: me@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var first []byte
	for i := 0; i < 3; i++ {
		joined, err := ReadConfigFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			joined = []byte(strings.Replace(string(joined), "region: us-central1", "region: us-east5", 1))
		}
		if err := WriteConfigFile(path, joined); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		local, _ := os.ReadFile(LocalHalfPath(path))
		if strings.Count(string(got), "# tail note") != 1 || !strings.Contains(string(got), "region: us-east5") {
			t.Fatalf("write %d: project file:\n%s", i, got)
		}
		if strings.Contains(string(local), "tail note") {
			t.Errorf("write %d: the project's comment moved to the local half:\n%s", i, local)
		}
		for _, leak := range []string{"user", "me@example.com", "who I am"} {
			if strings.Contains(string(got), leak) {
				t.Errorf("write %d: the project file holds %q:\n%s", i, leak, got)
			}
		}
		if strings.Count(string(local), "# who I am") != 1 {
			t.Errorf("write %d: the local comment is not there once:\n%s", i, local)
		}
		if i == 1 {
			first = got
		} else if i == 2 && string(got) != string(first) {
			t.Errorf("repeated writes are not idempotent:\n%s\nthen\n%s", first, got)
		}
	}
}

// TestLocalClosingCommentNeverReachesTheProjectFile: the local file's closing
// comment stays in the local file, once, through writes, and the project file
// never holds it (it would be published).
func TestLocalClosingCommentNeverReachesTheProjectFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aurora.yaml")
	if err := os.WriteFile(path, []byte(cfgBase), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(LocalHalfPath(path), []byte("user: me@example.com\n# my personal note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var prev []byte
	for i := 0; i < 3; i++ {
		joined, err := ReadConfigFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			joined = []byte(strings.Replace(string(joined), "region: us-central1", "region: us-east5", 1))
		}
		if err := WriteConfigFile(path, joined); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(path)
		local, _ := os.ReadFile(LocalHalfPath(path))
		if strings.Contains(string(got), "personal note") || strings.Contains(string(got), "me@example.com") {
			t.Fatalf("write %d: the project file holds local text:\n%s", i, got)
		}
		if strings.Count(string(local), "# my personal note") != 1 {
			t.Errorf("write %d: the local comment is not there once:\n%s", i, local)
		}
		if i == 2 && string(got)+string(local) != string(prev) {
			t.Errorf("repeated writes are not idempotent")
		}
		prev = append(got, local...)
	}
}

// TestJoinSplitFuzzNoLocalTextLeaks: seeded variations of a project file and a
// local file, each ending in comments or not, written three times: no local
// key, value or comment ever reaches the project file, and no comment doubles.
func TestJoinSplitFuzzNoLocalTextLeaks(t *testing.T) {
	projectTails := []string{"", "# tail note\n", "\n# tail note\n\n", "build:\n    machine_type: e2\n# tail note\n", "#  a\n#  b\n"}
	localHeads := []string{"", "# who I am\n"}
	localTails := []string{"", "# my personal note\n", "\n# my personal note\n", "# n1\n# n2\n"}
	rng := rand.New(rand.NewSource(1))
	for n := 0; n < 200; n++ {
		pt, lh, lt := projectTails[rng.Intn(len(projectTails))], localHeads[rng.Intn(len(localHeads))], localTails[rng.Intn(len(localTails))]
		dir := t.TempDir()
		path := filepath.Join(dir, "aurora.yaml")
		os.WriteFile(path, []byte(cfgBase+pt), 0o600)
		os.WriteFile(LocalHalfPath(path), []byte(lh+"user: me@example.com\ncommit_name: Me\n"+lt), 0o600)
		for i := 0; i < 3; i++ {
			joined, err := ReadConfigFile(path)
			if err != nil {
				t.Fatalf("case %q %q %q: %v", pt, lh, lt, err)
			}
			if err := WriteConfigFile(path, joined); err != nil {
				t.Fatalf("case %q %q %q: %v", pt, lh, lt, err)
			}
		}
		got, _ := os.ReadFile(path)
		local, _ := os.ReadFile(LocalHalfPath(path))
		for _, leak := range []string{"user", "me@example.com", "commit_name", "who I am", "personal note", "n1", "n2"} {
			if strings.Contains(string(got), leak) {
				t.Errorf("case %q %q %q: the project file holds %q:\n%s", pt, lh, lt, leak, got)
			}
		}
		for _, c := range []string{"# tail note", "#  a", "#  b"} {
			if strings.Count(string(got), c) > 1 || strings.Count(string(got), c) != strings.Count(pt, c) {
				t.Errorf("case %q %q %q: %q is not in the project file exactly as written:\n%s", pt, lh, lt, c, got)
			}
		}
		for _, c := range []string{"# my personal note", "# n1", "# who I am"} {
			if strings.Count(string(local), c) > 1 {
				t.Errorf("case %q %q %q: %q doubled in the local file:\n%s", pt, lh, lt, c, local)
			}
		}
	}
}
