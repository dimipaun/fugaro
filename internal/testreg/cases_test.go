package testreg

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/verify"
)

func TestCasesToFiles(t *testing.T) {
	outside := t.TempDir()
	root := filepath.Join(t.TempDir(), "repo")
	write := func(dir, rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "go.mod", "module example.com/m\n\ngo 1.25\n")
	write(root, "root_test.go", "package m\nfunc TestRoot(t *testing.T) {}\n")
	write(root, "a.v2/b_test.go", `package b
func TestB(t *testing.T) {}
func Test(t *testing.T) {}
func FuzzB(f *testing.F) {}
func Example() {}
func Testify() {}
func (s S) TestMethod() {}
`)
	write(root, "a.v2/x_linux_test.go", "package b\nfunc TestTwice(t *testing.T) {}\n")
	write(root, "a.v2/x_darwin_test.go", "package b\nfunc TestTwice(t *testing.T) {}\n")
	write(root, "py/t_test.py", "")
	write(root, ".git/config", "")
	write(root, "sub/.GIT/config", "")
	write(root, "v/.git/g_test.go", "package g\nfunc TestGit(t *testing.T) {}\n")
	write(root, "new\nline.py", "")
	write(outside, "o_test.go", "package o\nfunc TestOut(t *testing.T) {}\n")
	for link, to := range map[string]string{
		"linked":         outside,
		"py/link.py":     filepath.Join(outside, "o_test.go"),
		"inner":          filepath.Join(root, "py"),
		"a.v2/l_test.go": filepath.Join(outside, "o_test.go"),
	} {
		if err := os.Symlink(to, filepath.Join(root, filepath.FromSlash(link))); err != nil {
			t.Fatal(err)
		}
	}

	var cases []verify.TestCase
	want := map[string][]string{}
	add := func(file, id, reported string) {
		cases = append(cases, verify.TestCase{ID: id, File: reported})
		if file != "" {
			want[file] = append(want[file], id)
		}
	}
	add("root_test.go", "example.com/m.TestRoot", "")
	add("a.v2/b_test.go", "example.com/m/a.v2.TestB", "")
	add("a.v2/b_test.go", "example.com/m/a.v2.TestB/sub/x.y", "")
	add("a.v2/b_test.go", "example.com/m/a.v2.Test", "")
	add("a.v2/b_test.go", "example.com/m/a.v2.FuzzB/seed#0", "")
	add("a.v2/b_test.go", "example.com/m/a.v2.Example", "")
	add("py/t_test.py", "py.one", "py/t_test.py")
	add("py/t_test.py", "py.two", "./py/../py/t_test.py")
	add("py/t_test.py", "py.three", filepath.Join(root, "py", "t_test.py"))

	unmapped := []struct{ id, file string }{
		{"example.com/m/a.v2.Testify", ""},
		{"example.com/m/a.v2.TestMethod", ""},
		{"example.com/m/a.v2.TestTwice", ""},
		{"example.com/m/a.v2.TestGone", ""},
		{"example.com/mm.TestRoot", ""},
		{"example.com/m/linked.TestOut", ""},
		{"example.com/m/a.v2.TestOut", ""},
		{"example.com/m/../" + filepath.Base(outside) + ".TestOut", ""},
		{"none", ""},
		{"dir", "py"},
		{"gone", "py/gone.py"},
		{"up", "../repo/py/t_test.py"},
		{"abs", filepath.Join(outside, "o_test.go")},
		{"link", "py/link.py"},
		{"linkdir", "linked/o_test.go"},
		{"linkin", "inner/t_test.py"},
		{"git", ".git/config"},
		{"subgit", "sub/.GIT/config"},
		{"example.com/m/v/.git.TestGit", ""},
		{"newline", "new\nline.py"},
		{"long", strings.Repeat("a/", 1<<20)},
	}
	for _, u := range unmapped {
		add("", u.id, u.file)
	}

	files, n := MapCases(root, cases)
	got := map[string][]string{}
	for f, cs := range files {
		for _, c := range cs {
			got[f] = append(got[f], c.ID)
		}
	}
	if !maps.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("files = %v, want %v", got, want)
	}
	if n != len(unmapped) {
		t.Errorf("unmapped = %d, want %d", n, len(unmapped))
	}
}

func TestCasesManyDots(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/m\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []verify.TestCase{{ID: "example.com/m/" + strings.Repeat("a.", 2000)}}
	// Uncapped, every dot costs several allocations: over ten thousand here.
	if n := testing.AllocsPerRun(1, func() { MapCases(root, cases) }); n > 1000 {
		t.Errorf("allocations = %v, want the dots tried to be capped", n)
	}
}

// A directory is read once a call, one with no test in it included.
func TestCasesRepeatedDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "pkg")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirs := map[string]map[string]string{}
	goFile(root, "m", "m/pkg.TestA", dirs)
	goFile(root, "m", "m/gone.TestA", dirs)
	if err := os.WriteFile(filepath.Join(dir, "a_test.go"), []byte("package pkg\nfunc TestA(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := goFile(root, "m", "m/pkg.TestA", dirs); got != "" {
		t.Errorf("file = %q: the directory was read again", got)
	}
	if _, kept := dirs["gone"]; kept || len(dirs) != 1 {
		t.Errorf("cached %v, want the existing directory alone", dirs)
	}
}
