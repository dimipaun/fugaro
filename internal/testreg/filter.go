package testreg

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/testlabels"
)

// packageDir keeps a directory name from adding words to a line a shell reads.
var packageDir = regexp.MustCompile(`^[\p{L}\p{N}._~+/-]+$`)

// Filter turns selected test files, relative to root and slash-separated, into
// the lines `go test` takes: a package and its -run regex, several for a long
// list, and never a package alone (D5013). skipped counts the files with no Go
// test to name.
// shortcut: a nested module's package prints as the root module's and `go test`
// refuses it; name the module too when a repository needs that.
func Filter(root string, files []string) (lines []string, skipped int) {
	tests := map[string]map[string]bool{}
	for _, f := range files {
		rel := path.Clean(f)
		dir := path.Dir(rel)
		var names []string
		if strings.HasSuffix(rel, "_test.go") && packageDir.MatchString(dir) && plain(root, rel, os.FileMode.IsRegular) {
			if src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
				names, _ = testlabels.TestNames(rel, src)
			}
		}
		if len(names) == 0 {
			skipped++
			continue
		}
		if dir != "." {
			dir = "./" + dir
		}
		if tests[dir] == nil {
			tests[dir] = map[string]bool{}
		}
		for _, n := range names {
			tests[dir][n] = true
		}
	}
	for _, pkg := range slices.Sorted(maps.Keys(tests)) {
		s := testlabels.Selection{Package: pkg, Tests: slices.Sorted(maps.Keys(tests[pkg]))}
		lines = append(lines, testlabels.Lines(s.Split())...)
	}
	return lines, skipped
}
