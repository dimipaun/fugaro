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
// test to name. A test file that is there but cannot be read or parsed is an
// error: skipping it would drop selected tests.
// shortcut: a nested module's package prints as the root module's and `go test`
// refuses it; name the module too when a repository needs that.
func Filter(root string, files []string) (lines []string, skipped int, err error) {
	tests := map[string]map[string]bool{}
	rels := make([]string, len(files))
	for i, f := range files {
		rels[i] = path.Clean(f)
	}
	slices.Sort(rels)
	for _, rel := range slices.Compact(rels) {
		dir := path.Dir(rel)
		var names []string
		// "..." is go test's wildcard: such a directory would widen the run.
		if strings.HasSuffix(rel, "_test.go") && packageDir.MatchString(dir) && !strings.Contains(dir, "...") && plain(root, rel, os.FileMode.IsRegular) {
			src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil {
				return nil, 0, err
			}
			// The parser's error names the file.
			if names, err = testlabels.TestNames(rel, src); err != nil {
				return nil, 0, err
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
	return lines, skipped, nil
}
