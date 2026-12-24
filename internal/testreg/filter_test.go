package testreg

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFilterLines(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"root_test.go":      "package r\nfunc TestRoot(t *testing.T) {}\n",
		"a/b_test.go":       "package a\nfunc TestB(t *testing.T) {}\nfunc FuzzB(f *testing.F) {}\nfunc helper() {}\n",
		"a/c_test.go":       "package a\nfunc TestC(t *testing.T) {}\n",
		"a/helper_test.go":  "package a\nfunc helper2() {}\n",
		"a $(x)/d_test.go":  "package d\nfunc TestD(t *testing.T) {}\n",
		"a/.git/e_test.go":  "package e\nfunc TestE(t *testing.T) {}\n",
		"a/.../g_test.go":   "package g\nfunc TestG(t *testing.T) {}\n",
		"web/app.test.ts":   "",
		"other/f_test.go":   "package f\nfunc TestF(t *testing.T) {}\n",
		"outside_target.go": "package r\n",
	})
	if err := os.Symlink(filepath.Join(root, "other"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	lines, skipped, err := Filter(root, []string{
		"a/c_test.go", "a/b_test.go", "root_test.go", "a/b_test.go", "gone_test.go", "a/.../g_test.go",
		"a/helper_test.go", "a $(x)/d_test.go", "a/.git/e_test.go", "web/app.test.ts",
		"link/f_test.go", "../x_test.go", "gone_test.go",
	})
	want := []string{`. -run '^(TestRoot)$'`, `./a -run '^(FuzzB|TestB|TestC)$'`}
	if !slices.Equal(lines, want) || err != nil || skipped != 8 {
		t.Fatalf("Filter = %q, %d skipped, %v; want %q, 8", lines, skipped, err, want)
	}
}

func TestFilterSplitsNeverWidens(t *testing.T) {
	for _, tc := range []struct{ n, pad, lines int }{
		{300, 1, 1},
		{400, 1, 2},  // the name bound
		{200, 90, 3}, // the byte bound
	} {
		var src strings.Builder
		src.WriteString("package a\n")
		for i := range tc.n {
			fmt.Fprintf(&src, "func Test%s%03d(t *testing.T) {}\n", strings.Repeat("X", tc.pad), i)
		}
		root := t.TempDir()
		writeTree(t, root, map[string]string{"a/a_test.go": src.String()})
		lines, _, err := Filter(root, []string{"a/a_test.go"})
		if err != nil {
			t.Fatal(err)
		}
		total := 0
		for _, l := range lines {
			re, ok := strings.CutPrefix(l, "./a -run '^(")
			if !ok || len(re) > 8<<10 {
				t.Fatalf("%d names: line of %d bytes %.40q", tc.n, len(l), l)
			}
			total += len(strings.Split(re, "|"))
		}
		if len(lines) != tc.lines || total != tc.n {
			t.Fatalf("%d names: %d lines holding %d; want %d holding all", tc.n, len(lines), total, tc.lines)
		}
	}
}

func TestFilterUnparsedFileFails(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"a/ok_test.go":     "package a\nfunc TestOK(t *testing.T) {}\n",
		"a/broken_test.go": "package a\nfunc TestBroken(\n",
	})
	lines, _, err := Filter(root, []string{"a/ok_test.go", "a/broken_test.go"})
	if err == nil || !strings.Contains(err.Error(), "a/broken_test.go") || lines != nil {
		t.Fatalf("Filter = %q, %v; want an error naming the file and no lines", lines, err)
	}
}
