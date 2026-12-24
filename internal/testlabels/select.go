package testlabels

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MapPath is the committed label map, read from the checkout root.
const MapPath = "docs/test-labels/map.json"

// Unplaced is the label a seed puts on a test file whose area it cannot name.
// The file runs whatever the change, so a first pass of seeding skips nothing it
// could not place; Check 1024's findings move files out of it
// (implementation-plan.md, T3).
const Unplaced = "unplaced"

// The bounds a narrowed selection may not cross: past either, the whole package
// runs, because a longer -run list is one nobody can read and the whole package
// is the answer that cannot miss.
const (
	maxSelected = 300
	maxRegex    = 8 << 10
)

// Selection is one package's share of a change: the package, and the tests of
// it the change reaches. An empty Tests is the whole package.
type Selection struct {
	Package string
	Tests   []string
}

// Line renders a Selection the way the verify step's command reads it: the
// package alone when it runs whole, and the package with its -run regex
// otherwise (docs/test-level-selection/test-labels.md).
func (s Selection) Line() string {
	if len(s.Tests) == 0 {
		return s.Package
	}
	return s.Package + " -run '" + s.regex() + "'"
}

// regex is the filter a narrowed Selection runs with: the package's tests,
// anchored so that a name is a whole name.
func (s Selection) regex() string {
	return "^(" + strings.Join(s.Tests, "|") + ")$"
}

// Split cuts a long list into Selections that each fit the -run bounds, for a
// reader that may not widen to the whole package.
func (s Selection) Split() []Selection {
	var out []Selection
	for start, end := 0, 1; end <= len(s.Tests); end++ {
		if end == len(s.Tests) || end-start == maxSelected || len(Selection{Tests: s.Tests[start : end+1]}.regex()) > maxRegex {
			out = append(out, Selection{Package: s.Package, Tests: s.Tests[start:end]})
			start = end
		}
	}
	return out
}

// Lines renders a selection, one line per package.
func Lines(sels []Selection) []string {
	out := make([]string, 0, len(sels))
	for _, s := range sels {
		out = append(out, s.Line())
	}
	return out
}

// Command runs one command and returns its standard output: the seam a test
// drives the diff through, so no test needs a checkout.
type Command interface {
	Output(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

// Input is what Select is told about a change.
type Input struct {
	// Root is the checkout the diff, the map and the test files are read from.
	Root string
	// Base is the commit the change is measured from.
	Base string
	// Packages are the packages the change reaches, in the package selector's
	// own form ("./internal/cli").
	Packages []string
	// Command runs the diff; nil means no diff, which is a doubt.
	Command Command
}

// Select answers for the change in in.Root measured from in.Base: each package
// of in.Packages, with the tests the change reaches.
//
// A package the map does not opt in comes back whole, which is today's answer,
// and so does every doubt. The one direction this may not fail in is running
// fewer tests than the change can break, so a missing label, a path the map
// cannot place or a test file it cannot read only costs time (D3834).
func Select(ctx context.Context, in Input) []Selection {
	root := in.Root
	if root == "" {
		root = "."
	}
	m, err := LoadMap(filepath.Join(root, filepath.FromSlash(MapPath)))
	if err != nil || len(m.Packages) == 0 {
		// No map, or none of its packages opted in: nothing is labelled, so
		// every package runs whole.
		return whole(in.Packages)
	}
	files, err := changedFiles(ctx, in, root)
	if err != nil || len(files) == 0 {
		return whole(in.Packages)
	}
	out := make([]Selection, 0, len(in.Packages))
	for _, pkg := range in.Packages {
		dir := strings.TrimPrefix(pkg, "./")
		if !slices.Contains(m.Packages, dir) {
			out = append(out, Selection{Package: pkg})
			continue
		}
		tests, ok := selectPackage(root, m, dir, files)
		switch {
		case !ok:
			out = append(out, Selection{Package: pkg})
		case len(tests) > 0:
			out = append(out, Selection{Package: pkg, Tests: tests})
		}
		// A package with no test to select is not printed (test-labels.md).
	}
	return out
}

// whole is the answer every doubt shares: each package as it is today, with no
// filter at all.
func whole(packages []string) []Selection {
	out := make([]Selection, 0, len(packages))
	for _, pkg := range packages {
		out = append(out, Selection{Package: pkg})
	}
	return out
}

// changedFiles is what the working tree differs from in.Base in, measured the
// way the package selector measures it: a two-dot diff with no rename
// detection, so a renamed file's old name comes back too and the tests that
// read it are not lost.
func changedFiles(ctx context.Context, in Input, root string) ([]string, error) {
	if in.Command == nil {
		return nil, fmt.Errorf("no command to run the diff")
	}
	out, err := in.Command.Output(ctx, root, "git", "diff", "--name-only", "--no-renames", in.Base)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

// selectPackage is one opted-in package's answer: the tests a change reaches,
// and whether it could be narrowed at all. Every doubt returns false, and the
// caller runs the package whole.
func selectPackage(root string, m Map, dir string, files []string) ([]string, bool) {
	if !placeable(dir, m, files) {
		return nil, false
	}
	abs := filepath.Join(root, filepath.FromSlash(dir))
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, false
	}
	for _, f := range files {
		if isTestPath(f) && path.Dir(f) == dir {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil {
				// A deleted or renamed test file: the tests it held are gone
				// from the tree, and nothing left can say what it covered.
				return nil, false
			}
		}
	}
	reached := reachedLabels(m, files)
	names := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		rel := path.Join(dir, e.Name())
		src, err := os.ReadFile(filepath.Join(abs, e.Name()))
		if err != nil {
			return nil, false
		}
		labels, err := parse(rel, src)
		if err != nil || len(labels) == 0 {
			// A directive the parser refuses, or none at all: the file's tests
			// belong to no label, so no change can select them.
			return nil, false
		}
		if slices.Contains(files, rel) {
			// A changed test file is narrowable only when it declares nothing
			// but Test functions; a helper, a shared symbol, TestMain or init
			// reaches beyond its own names.
			ts, ok := changedNames(rel, src)
			if !ok {
				return nil, false
			}
			add(names, ts)
			continue
		}
		if !alwaysRun(labels) && !anyIn(reached, labels) {
			continue
		}
		ts, ok := testNames(rel, src)
		if !ok {
			return nil, false
		}
		add(names, ts)
	}
	tests := slices.Sorted(maps.Keys(names))
	if len(tests) > maxSelected || len(Selection{Tests: tests}.regex()) > maxRegex {
		return nil, false
	}
	return tests, true
}

// placeable reports whether every changed path is one this package's selection
// can account for: a test file of the package itself, or a path the map's globs
// place. A changed path it cannot account for — a file the map does not name, a
// test file of another package — is a doubt, and the package runs whole.
func placeable(dir string, m Map, files []string) bool {
	for _, f := range files {
		if isTestPath(f) {
			if path.Dir(f) != dir {
				return false
			}
			continue
		}
		if !placedByMap(m, f) {
			return false
		}
	}
	return true
}

// placedByMap reports whether some glob in the map matches the path.
func placedByMap(m Map, f string) bool {
	for _, globs := range m.Labels {
		for _, glob := range globs {
			if matchPath(glob, f) {
				return true
			}
		}
	}
	return false
}

// reachedLabels is the labels the change maps to: every label a changed source
// path matches a glob of.
func reachedLabels(m Map, files []string) map[string]bool {
	out := map[string]bool{}
	for _, f := range files {
		if isTestPath(f) {
			continue
		}
		for label, globs := range m.Labels {
			for _, glob := range globs {
				if matchPath(glob, f) {
					out[label] = true
					break
				}
			}
		}
	}
	return out
}

// alwaysRun reports whether a file's labels make it run whatever the change:
// core always runs, and so does unplaced, which a seed puts on a file it could
// not place — skipping one would be the silent miss the labels exist to avoid.
func alwaysRun(labels []string) bool {
	for _, label := range labels {
		if label == Core || label == Unplaced {
			return true
		}
	}
	return false
}

// changedNames is a changed test file's Test names, and whether the file may be
// narrowed at all. It must declare nothing but Test functions: a helper, a
// shared variable or type, TestMain or init reaches beyond its own names, so
// the package runs whole.
func changedNames(rel string, src []byte) ([]string, bool) {
	f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	var names []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
				continue
			}
			return nil, false
		}
		if fn.Recv != nil || !testFunc(fn.Name.Name) {
			return nil, false
		}
		names = append(names, fn.Name.Name)
	}
	if len(names) == 0 {
		// A changed file with no Test function is a helper: what it holds is
		// used by another file's tests.
		return nil, false
	}
	return names, true
}

// testNames is the Test names of a file the selector runs as it stands: the
// file's own declarations need not be exclusive, since nothing changed in it.
func testNames(rel string, src []byte) ([]string, bool) {
	f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	var names []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		if testFunc(fn.Name.Name) {
			names = append(names, fn.Name.Name)
		}
	}
	return names, true
}

// TestNames is the names go test reports for a file's top-level tests: its
// Test, Fuzz and Example functions. Unlike a selection's own list it is for
// reading results back, so it covers everything a report can name.
func TestNames(rel string, src []byte) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name == "TestMain" {
			continue
		}
		for _, prefix := range []string{"Test", "Fuzz", "Example"} {
			rest, ok := strings.CutPrefix(fn.Name.Name, prefix)
			if r, _ := utf8.DecodeRuneInString(rest); ok && !unicode.IsLower(r) {
				names = append(names, fn.Name.Name)
			}
		}
	}
	return names, nil
}

// testFunc reports whether a name is one go test runs by name: TestXxx, where
// Xxx does not start a lowercase letter. TestMain is not one of them — it is
// the package's own entry point, and a file declaring it is a doubt.
func testFunc(name string) bool {
	if name == "TestMain" || !strings.HasPrefix(name, "Test") || len(name) == 4 {
		return false
	}
	c := name[4]
	return c < 'a' || c > 'z'
}

// isTestPath reports whether a repository path is a test file's.
func isTestPath(f string) bool {
	return strings.HasSuffix(f, "_test.go")
}

func add(set map[string]bool, names []string) {
	for _, n := range names {
		set[n] = true
	}
}

func anyIn(set map[string]bool, names []string) bool {
	for _, n := range names {
		if set[n] {
			return true
		}
	}
	return false
}
