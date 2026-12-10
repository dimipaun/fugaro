package testlabels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// LoadMap reads and validates a test-labels map. A field this build does not
// know is refused: the map is written by the same binary that reads it, so a
// newer map must fail loudly rather than be read as if the entries were absent.
func LoadMap(file string) (Map, error) {
	f, err := os.Open(file)
	if err != nil {
		return Map{}, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var m Map
	if err := dec.Decode(&m); err != nil {
		return Map{}, fmt.Errorf("%s: %w", file, err)
	}
	if err := m.validate(); err != nil {
		return Map{}, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

func (m Map) validate() error {
	if m.Version != MapVersion {
		return fmt.Errorf("map version %d is not %d", m.Version, MapVersion)
	}
	for _, pkg := range m.Packages {
		if !validRepoPath(pkg) {
			return fmt.Errorf("package %q is not a repository directory", pkg)
		}
	}
	for label, globs := range m.Labels {
		if !labelRE.MatchString(label) {
			return fmt.Errorf("%q is not a label", label)
		}
		if label == Core {
			return fmt.Errorf("%s is carried in files and has no map entry", Core)
		}
		if len(globs) == 0 {
			return fmt.Errorf("label %s names no glob", label)
		}
		for _, glob := range globs {
			if !validRepoPath(glob) {
				return fmt.Errorf("label %s: %q is not a repository glob", label, glob)
			}
		}
	}
	return nil
}

// validRepoPath reports whether a path is repository-relative: neither empty nor
// absolute, cleaned the way it is written, and climbing nowhere.
func validRepoPath(p string) bool {
	switch {
	case p == "", p == ".", strings.HasPrefix(p, "/"), strings.HasPrefix(p, "./"):
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "..")
}

// Check reports, sorted, every way the tree at root disagrees with m: a glob
// matching no file, a label the map names that no test file carries, a label a
// test file carries that the map does not name, and a test file of an opted-in
// package with no directive. A directive the parser refuses — above the package
// clause, or off the line after it — is a finding too.
func Check(root string, m Map) ([]string, error) {
	files, err := repoFiles(root)
	if err != nil {
		return nil, err
	}
	labelsOf := map[string][]string{}
	broken := map[string]bool{}
	var findings []string
	for _, rel := range files {
		if !strings.HasSuffix(rel, "_test.go") {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(rel))
		src, err := os.ReadFile(abs)
		if err != nil {
			return nil, err
		}
		if !bytes.Contains(src, []byte(Directive)) {
			continue
		}
		labels, err := parse(abs, src)
		if err != nil {
			broken[rel] = true
			findings = append(findings, err.Error())
			continue
		}
		if len(labels) > 0 {
			labelsOf[rel] = labels
		}
	}

	carried := map[string]bool{}
	for _, labels := range labelsOf {
		for _, label := range labels {
			carried[label] = true
		}
	}
	for label, globs := range m.Labels {
		if !carried[label] {
			findings = append(findings, fmt.Sprintf("label %s: no test file carries it", label))
		}
		for _, glob := range globs {
			if !matchesAny(glob, files) {
				findings = append(findings, fmt.Sprintf("label %s: glob %s matches no file", label, glob))
			}
		}
	}
	for rel, labels := range labelsOf {
		for _, label := range labels {
			if label == Core || label == Unplaced {
				continue
			}
			if _, ok := m.Labels[label]; !ok {
				findings = append(findings, fmt.Sprintf("%s: label %s is not in the map", rel, label))
			}
		}
	}
	for _, pkg := range m.Packages {
		for _, rel := range files {
			if path.Dir(rel) != pkg || !strings.HasSuffix(rel, "_test.go") {
				continue
			}
			if _, ok := labelsOf[rel]; !ok && !broken[rel] {
				findings = append(findings, fmt.Sprintf("%s: no %s directive in the opted-in package %s", rel, Directive, pkg))
			}
		}
	}
	slices.Sort(findings)
	return findings, nil
}

// repoFiles lists the slash-relative paths of the tree at root, the checkout's
// .git left out.
func repoFiles(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(out)
	return out, nil
}

func matchesAny(pattern string, files []string) bool {
	for _, f := range files {
		if matchPath(pattern, f) {
			return true
		}
	}
	return false
}

// matchPath reports whether a repository-relative path matches a glob. Segments
// are matched with path.Match; "**" spans any number of segments.
func matchPath(pattern, p string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchSegments(want, name []string) bool {
	for len(want) > 0 {
		if want[0] == "**" {
			for i := 0; i <= len(name); i++ {
				if matchSegments(want[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, err := path.Match(want[0], name[0]); err != nil || !ok {
			return false
		}
		want, name = want[1:], name[1:]
	}
	return len(name) == 0
}
