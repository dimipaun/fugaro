package testreg

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/dimipaun/fugaro/internal/testlabels"
	"github.com/dimipaun/fugaro/internal/verify"
)

// maxPath bounds a reporter's `file`, which is untrusted and of any length.
const maxPath = 4096

// maxDots bounds the ends of an import path tried for one ID: each costs a
// lookup, and an ID of nothing but dots would otherwise cost thousands.
const maxDots = 32

// MapCases groups a report's cases by the test file, relative to root and
// slash-separated, that holds each one. unmapped counts the cases no file of
// the checkout accounts for.
//
// A case's ID and File come from the report, which the code under test writes:
// every returned path is a regular file inside root, reached through no symlink.
func MapCases(root string, cases []verify.TestCase) (files map[string][]verify.TestCase, unmapped int) {
	files = map[string][]verify.TestCase{}
	mod := modulePath(root)
	dirs := map[string]map[string]string{}
	for _, c := range cases {
		file := goFile(root, mod, c.ID, dirs)
		if file == "" {
			file = reportedFile(root, c.File)
		}
		if file == "" {
			unmapped++
			continue
		}
		files[file] = append(files[file], c)
	}
	return files, unmapped
}

// goFile is the file declaring a Go case, whose ID is
// "<import path>.<Test>[/<subtest>...]"; "" when the checkout has none.
func goFile(root, mod, id string, dirs map[string]map[string]string) string {
	if mod == "" {
		return ""
	}
	rest, ok := strings.CutPrefix(id, mod)
	if !ok || rest == "" || (rest[0] != '/' && rest[0] != '.') {
		return ""
	}
	// A directory may hold a dot and a subtest name a slash or a dot, so each
	// dot is tried as the end of the import path, leftmost first.
	for i, dots := 0, 0; i < len(rest) && i < maxPath && dots < maxDots; i++ {
		if rest[i] != '.' {
			continue
		}
		dots++
		dir := path.Clean("./" + strings.TrimPrefix(rest[:i], "/"))
		name, _, _ := strings.Cut(rest[i+1:], "/")
		names, seen := dirs[dir]
		if !seen {
			names = testsIn(root, dir)
			// Absent directories are not kept: the report chooses how many
			// there are.
			if names != nil {
				dirs[dir] = names
			}
		}
		if file := names[name]; file != "" {
			return file
		}
	}
	return ""
}

// testsIn maps each test name of a directory to its file. A name two files
// declare (build tags) maps to "": either could be the one that ran. It is nil
// only when dir is not a directory of the checkout.
func testsIn(root, dir string) map[string]string {
	if dir != "." && !plain(root, dir, os.FileMode.IsDir) {
		return nil
	}
	out := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return out
	}
	for _, e := range entries {
		rel := path.Join(dir, e.Name())
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), "_test.go") || strings.ContainsFunc(rel, unicode.IsControl) {
			continue
		}
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		names, err := testlabels.TestNames(rel, src)
		if err != nil {
			continue
		}
		for _, n := range names {
			if _, dup := out[n]; dup {
				out[n] = ""
			} else {
				out[n] = rel
			}
		}
	}
	return out
}

// InCheckout is whether file is a regular file of the checkout at root, spelled
// as the history spells it.
func InCheckout(root, file string) bool {
	return file != "" && reportedFile(root, file) == file
}

// reportedFile confines a reporter's `file` to the checkout, or returns "".
func reportedFile(root, file string) string {
	// Control characters: the path goes into a file of one path per line.
	if file == "" || len(file) > maxPath || strings.ContainsFunc(file, unicode.IsControl) {
		return ""
	}
	if filepath.IsAbs(file) {
		abs, err := filepath.Abs(root)
		if err != nil {
			return ""
		}
		if file, err = filepath.Rel(abs, file); err != nil {
			return ""
		}
	}
	rel := path.Clean(filepath.ToSlash(file))
	if !plain(root, rel, os.FileMode.IsRegular) {
		return ""
	}
	return rel
}

// plain reports whether rel stays inside root, crosses no symlink or .git and
// ends at what is accepts.
func plain(root, rel string, is func(os.FileMode) bool) bool {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return false
	}
	p, parts := root, strings.Split(rel, "/")
	for i, part := range parts {
		// .git holds credentials, and a submodule's sits below the root.
		if strings.EqualFold(part, ".git") {
			return false
		}
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if err != nil {
			return false
		}
		if i == len(parts)-1 {
			return is(fi.Mode())
		}
		if !fi.IsDir() {
			return false
		}
	}
	return false
}

// modulePath is the root go.mod's module, or "" for a checkout with none.
// shortcut: a nested module's Go cases map by `file` or not at all; read its
// go.mod too when a repository needs that.
func modulePath(root string) string {
	if !plain(root, "go.mod", os.FileMode.IsRegular) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
			return strings.Trim(f[1], `"`)
		}
	}
	return ""
}
