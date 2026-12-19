package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/task"
)

// Check 981 reads its two repositories out of the allow-list and spells their
// slugs itself, so its spelling has to stay task.Slug's: a drifted slug would
// read as a storage boundary FAIL on a healthy installation.
func TestCheck981EnrolledSlugsAreTaskSlug(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH")
	}
	src, err := os.ReadFile("check-981.sh")
	if err != nil {
		t.Fatal(err)
	}
	const open = "cat >\"$SCRATCH/read.py\" <<'PY'\n"
	_, body, ok := strings.Cut(string(src), open)
	if !ok {
		t.Fatal("check-981.sh has no read.py heredoc")
	}
	body, _, ok = strings.Cut(body, "\nPY\n")
	if !ok {
		t.Fatal("check-981.sh's read.py heredoc does not end")
	}
	dir := t.TempDir()
	reader := filepath.Join(dir, "read.py")
	doc := filepath.Join(dir, "project.json")
	if err := os.WriteFile(reader, []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte(`{"project":"sandbox","allow_repos":[`+
		`"github/Acme/App.git","bitbucket/a.b/c_d","github/acme/*",`+
		`"github/averyveryverylongownername-xxxxxxxxxxxx/andaverylongreponame-yyyyyyyyyyy"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ want, provider, repo string }{
		{"app", "github", "Acme/App.git"},
		{"c_d", "bitbucket", "a.b/c_d"},
		{"andaverylongreponame-yyyyyyyyyyy", "github", "averyveryverylongownername-xxxxxxxxxxxx/andaverylongreponame-yyyyyyyyyyy"},
	}
	for _, c := range cases {
		out, err := exec.Command("python3", "-I", reader, "enrolled", doc, c.want).Output()
		if err != nil {
			t.Fatalf("%s: %v", c.want, err)
		}
		want, err := task.Slug(c.provider, c.repo)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), "\nslug="+want+"\n") {
			t.Errorf("%s: want slug=%s in\n%s", c.want, want, out)
		}
		if !strings.Contains(string(out), "\nrepos=3\n") {
			t.Errorf("%s: the pattern entry is not a repository:\n%s", c.want, out)
		}
	}
}
