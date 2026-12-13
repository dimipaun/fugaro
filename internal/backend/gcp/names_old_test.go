package gcp

// names_old_test.go is job-model J5d's ratchet over the names J5d deletes:
// JobName, ServiceAccountID and ProjectJobName's triple.
//
// It is a *budget* and not a census like names_variant_test.go, because the
// property J5d is — no caller left — does not hold yet: the functions are
// still reached by code that ships, and every caller that is left reads a job
// this installation deployed rather than launching, placing or admitting one.
// J5d-a removed the last of those: the launcher's fallback for a workflow the
// mapping does not name, launchJobName and the identity window's
// per-repository read, the runner's matchJobName and its per-repository tail,
// and the Batch backend's deployedJobName and perRepositoryJobAccount (a file
// that loses its last caller leaves this list in the same change, which is
// what makes the list a step and not a wish). What remains is the deployment
// and retirement of the old names (internal/infra/projectjobs.go,
// internal/infra/spec.go, the update's retirement) plus the reporting that
// names a still-deployed old job (internal/cli's doctor*, history and tell),
// and the review variants' own names, which the review class still admits.
//
// The budget is one data file per J5d-b task under testdata/oldnames/, one
// `Name path` line per entry, so that no two tasks write one file: a task
// removes exactly the entries in its own file, every occurrence in a file
// (comments too), and deletes the file when its entries are gone. The scanner
// globs them and fails on an entry whose file no longer names the name (the
// entry is stale) and on a hit in a file no data file names (a new caller,
// which the surface forbids): the list is the whole of the surface and may
// only shrink.
//
// The plan names TestNoOldJobNames for J5d's own check — that the functions,
// internal/infra/projectjobs.go and deploy/terraform/gcp/modules/project/ are
// gone — and that check is J5d-b's to write when the deletion lands. This file
// reads the names alone.
//
// Each offence names the file and the name it carries, so the fix is the file
// and not a guess.

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// oldJobNameGlob is where each J5d-b task keeps the entries it still owes.
const oldJobNameGlob = "testdata/oldnames/*.txt"

// oldJobNameNames is the four names J5d deletes, so a data file's name can be
// checked against the set the scanner knows how to look for.
var oldJobNameNames = []string{
	"JobName",
	"ServiceAccountID",
	"ProjectJobName",
	"ProjectServiceAccountID",
}

// oldJobNameEntry is one `Name path` line: a name and the shipping file that
// still carries it, and the data file it came from so an offence names the one
// file a task edits.
type oldJobNameEntry struct {
	name string
	file string
	from string
}

// loadOldJobNameEntries reads every data file under the glob. A malformed line
// fails the test rather than being skipped, so a typo in a task's own file is
// caught here.
func loadOldJobNameEntries(t *testing.T) []oldJobNameEntry {
	t.Helper()
	paths, err := filepath.Glob(oldJobNameGlob)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no data files under %s: the ratchet's budget is gone, which it never is until J5d-b21", oldJobNameGlob)
	}
	known := make(map[string]bool, len(oldJobNameNames))
	for _, n := range oldJobNameNames {
		known[n] = true
	}
	seen := map[string]string{} // "name path" → the data file that first held it
	var entries []oldJobNameEntry
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		for line := 1; sc.Scan(); line++ {
			text := strings.TrimSpace(sc.Text())
			if text == "" {
				continue
			}
			name, file, ok := strings.Cut(text, " ")
			if !ok || name == "" || file == "" || strings.ContainsAny(file, " \t") {
				_ = f.Close()
				t.Fatalf("%s:%d: %q is not a `Name path` line", path, line, text)
			}
			if !known[name] {
				_ = f.Close()
				t.Fatalf("%s:%d: %q is not one of the four names J5d deletes (%s)", path, line, name, strings.Join(oldJobNameNames, ", "))
			}
			file = filepath.ToSlash(file)
			if first, ok := seen[name+" "+file]; ok {
				_ = f.Close()
				t.Fatalf("%s names %s %s, which %s already names: one entry lives in one task's file", path, name, file, first)
			}
			seen[name+" "+file] = filepath.ToSlash(path)
			entries = append(entries, oldJobNameEntry{name: name, file: file, from: filepath.ToSlash(path)})
		}
		if err := sc.Err(); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if len(entries) == 0 {
		t.Fatalf("the data files under %s hold no entries: the budget is gone, which it never is until J5d-b21", oldJobNameGlob)
	}
	return entries
}

// oldJobNameRE matches one name the way another package carries it. The word
// boundaries are what keep the four apart: ProjectServiceAccountID does not
// name ServiceAccountID, and ProjectJobName does not name JobName.
func oldJobNameRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`\bgcp\.` + name + `\b`)
}

// oldJobNameBareRE matches one name as this package carries it, where the
// qualifier would be a self-reference. It is scoped to this package and never
// applied to another: identitywire.JobName is another package's function, and
// a comment elsewhere that writes the name bare is prose about this one, not a
// caller.
func oldJobNameBareRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`\b` + name + `\(`)
}

func TestOldJobNamesOnlyShrink(t *testing.T) {
	entries := loadOldJobNameEntries(t)
	want := make(map[string]map[string]string, len(oldJobNameNames))
	for _, name := range oldJobNameNames {
		want[name] = map[string]string{}
	}
	for _, e := range entries {
		want[e.name][e.file] = e.from
	}

	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string][]string, len(want))
	scanned := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".terraform", "dist", "build":
				return fs.SkipDir
			}
			return nil
		}
		// A test names the old names on purpose (a fixture, or this census):
		// only the code that ships is the subject.
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		inThisPackage := strings.HasPrefix(rel, "internal/backend/gcp/")
		for name := range want {
			if oldJobNameRE(name).Match(body) || (inThisPackage && oldJobNameBareRE(name).Match(body)) {
				found[name] = append(found[name], rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A walk that silently lost the tree would pass by looking at nothing: the
	// repository holds hundreds of non-test .go files, so a small count means
	// the walk went wrong.
	if scanned < 100 {
		t.Fatalf("the census read %d non-test .go files, which is too few for this repository", scanned)
	}

	var offences []string
	for name, wantFiles := range want {
		got := make(map[string]bool, len(found[name]))
		for _, f := range found[name] {
			got[f] = true
		}
		var files []string
		for f := range wantFiles {
			files = append(files, f)
		}
		sort.Strings(files)
		for _, f := range files {
			if !got[f] {
				offences = append(offences, f+" no longer names "+name+": delete the entry from "+want[name][f]+", which is the list J5d is emptying")
			}
		}
		gotFiles := append([]string(nil), found[name]...)
		sort.Strings(gotFiles)
		for _, f := range gotFiles {
			if wantFiles[f] == "" {
				offences = append(offences, f+" now names "+name+", which J5d deletes: the surface may only shrink, so a new caller is a defect")
			}
		}
	}
	if len(offences) > 0 {
		t.Fatalf("the old job names leave with their last callers (job-model J5d, F1, F11, F30: a job is a profile and a catalog entry, and a Claude account is a run's identity, not a job axis). JobName, ServiceAccountID and ProjectJobName's triple are still reached, on purpose, until every installation has run the job model's migration; the data files under testdata/oldnames/ are the whole of that surface and may only shrink:\n  %s",
			strings.Join(offences, "\n  "))
	}
}
