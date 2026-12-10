// Command test-labels-seed writes a //fugaro:labels directive into every test
// file of a package from its file-name stem, and records the labels in the map
// (T3 of docs/test-level-selection). A stem it cannot place gets the label
// unplaced, which the selector always runs.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/testlabels"
)

func main() {
	root := flag.String("root", ".", "the checkout")
	pkg := flag.String("pkg", "internal/cli", "the package to seed, relative to the root")
	flag.Parse()
	if err := seed(*root, *pkg); err != nil {
		fmt.Fprintln(os.Stderr, "test-labels-seed:", err)
		os.Exit(1)
	}
}

var validLabel = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

func seed(root, pkg string) error {
	dir := filepath.Join(root, filepath.FromSlash(pkg))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var tests []string
	sources := map[string]bool{}
	for _, e := range entries {
		n := e.Name()
		switch {
		case e.IsDir() || !strings.HasSuffix(n, ".go"):
		case strings.HasSuffix(n, "_test.go"):
			tests = append(tests, n)
		default:
			sources[n] = true
		}
	}

	m := testlabels.Map{Version: testlabels.MapVersion, Labels: map[string][]string{}}
	mapPath := filepath.Join(root, filepath.FromSlash(testlabels.MapPath))
	if _, err := os.Stat(mapPath); err == nil {
		if m, err = testlabels.LoadMap(mapPath); err != nil {
			return err
		}
	}
	if !slices.Contains(m.Packages, pkg) {
		m.Packages = append(m.Packages, pkg)
	}

	for _, n := range tests {
		label := labelOf(n, sources)
		if label != testlabels.Unplaced {
			glob := pkg + "/" + label + "*.go"
			if !slices.Contains(m.Labels[label], glob) {
				m.Labels[label] = append(m.Labels[label], glob)
			}
		}
		if err := insert(filepath.Join(dir, n), label); err != nil {
			return err
		}
	}
	slices.Sort(m.Packages)
	for _, g := range m.Labels {
		slices.Sort(g)
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(mapPath, append(out, '\n'), 0o644)
}

// labelOf is a test file's stem family when a source file of that family exists
// (stem.go or stem_*.go): a stem with no source is a test about no one area.
func labelOf(name string, sources map[string]bool) string {
	stem, _, _ := strings.Cut(strings.TrimSuffix(name, "_test.go"), "_")
	if !validLabel.MatchString(stem) {
		return testlabels.Unplaced
	}
	for s := range sources {
		if s == stem+".go" || strings.HasPrefix(s, stem+"_") {
			return stem
		}
	}
	return testlabels.Unplaced
}

// insert puts the directive on its own line after the package clause, in the
// shape gofmt leaves alone; a file that carries one already is left as it is.
func insert(path, label string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if labels, err := testlabels.ParseFile(path); err != nil {
		return err
	} else if len(labels) > 0 {
		return nil
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "package ") {
			continue
		}
		add := []string{"", testlabels.Directive + " " + label}
		if i+1 < len(lines) && lines[i+1] != "" {
			add = append(add, "")
		}
		lines = slices.Insert(lines, i+1, add...)
		return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
	}
	return fmt.Errorf("%s: no package clause", path)
}
