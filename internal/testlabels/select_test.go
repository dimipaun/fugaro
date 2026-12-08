package testlabels

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// diffCommand is the diff a case measures: the changed paths, in the shape
// `git diff --name-only --no-renames` prints them, and the call it was asked
// for.
type diffCommand struct {
	files []string
	args  []string
	err   error
}

func (c *diffCommand) Output(_ context.Context, _, name string, args ...string) ([]byte, error) {
	c.args = append([]string{name}, args...)
	if c.err != nil {
		return nil, c.err
	}
	return []byte(strings.Join(c.files, "\n") + "\n"), nil
}

// removeFile takes one file out of the fixture, the way a deleted path is.
func removeFile(root, rel string) error {
	return os.Remove(filepath.Join(root, filepath.FromSlash(rel)))
}

// labelFile is a test file of package pkg carrying these labels and declaring
// these Test functions.
func labelFile(pkg, labels string, tests ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\n%s %s\n\nimport \"testing\"\n\n", pkg, Directive, labels)
	for _, name := range tests {
		fmt.Fprintf(&b, "func %s(t *testing.T) {}\n", name)
	}
	return b.String()
}

// selectMap opts app in, with the doctor and budget areas and a core file.
const selectMap = `{"version":1,"packages":["app"],"labels":{"doctor":["app/doctor*.go"],"budget":["app/budget*.go"]}}`

// selectTree is the fixture the narrowing cases share: two labelled areas, a
// core file, and one source file each.
func selectTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, root, MapPath, selectMap)
	writeFile(t, root, "app/doctor.go", "package app\n")
	writeFile(t, root, "app/budget.go", "package app\n")
	writeFile(t, root, "app/doctor_test.go", labelFile("app", "doctor", "TestDoctorA", "TestDoctorB"))
	writeFile(t, root, "app/budget_test.go", labelFile("app", "budget", "TestBudgetA"))
	writeFile(t, root, "app/core_test.go", labelFile("app", "core", "TestCoreA"))
	return root
}

// selectIn runs the selector over a fixture and one diff.
func selectIn(t *testing.T, root string, files []string, packages ...string) []Selection {
	t.Helper()
	cmd := &diffCommand{files: files}
	return Select(context.Background(), Input{Root: root, Base: "origin/main", Packages: packages, Command: cmd})
}

// one is the single selection a case expects.
func one(t *testing.T, sels []Selection) Selection {
	t.Helper()
	if len(sels) != 1 {
		t.Fatalf("selections = %v, want one", sels)
	}
	return sels[0]
}

// TestSelectNarrowsAChangeToItsLabel: a changed source file maps through the
// map to a label, and the tests of the files carrying that label run, with the
// core file's always.
func TestSelectNarrowsAChangeToItsLabel(t *testing.T) {
	s := one(t, selectIn(t, selectTree(t), []string{"app/doctor.go"}, "./app"))
	if s.Package != "./app" {
		t.Fatalf("package = %s, want ./app", s.Package)
	}
	if want := []string{"TestCoreA", "TestDoctorA", "TestDoctorB"}; !slices.Equal(s.Tests, want) {
		t.Fatalf("tests = %v, want %v", s.Tests, want)
	}
	if want := "./app -run '^(TestCoreA|TestDoctorA|TestDoctorB)$'"; s.Line() != want {
		t.Fatalf("line = %s, want %s", s.Line(), want)
	}
}

// TestSelectAlwaysRunsUnplacedTests: a file a seed could not place carries the
// unplaced label and runs whatever the change, so the first pass of seeding
// skips nothing it could not place.
func TestSelectAlwaysRunsUnplacedTests(t *testing.T) {
	root := selectTree(t)
	writeFile(t, root, "app/seed_unplaced_test.go", labelFile("app", Unplaced, "TestUnplaced"))
	s := one(t, selectIn(t, root, []string{"app/doctor.go"}, "./app"))
	if want := []string{"TestCoreA", "TestDoctorA", "TestDoctorB", "TestUnplaced"}; !slices.Equal(s.Tests, want) {
		t.Fatalf("tests = %v, want %v", s.Tests, want)
	}
}

// TestSelectRunsAChangedTestFilesTests: a changed test file's own tests run,
// whatever labels it carries.
func TestSelectRunsAChangedTestFilesTests(t *testing.T) {
	s := one(t, selectIn(t, selectTree(t), []string{"app/budget_test.go"}, "./app"))
	if want := []string{"TestBudgetA", "TestCoreA"}; !slices.Equal(s.Tests, want) {
		t.Fatalf("tests = %v, want %v", s.Tests, want)
	}
}

// TestSelectMeasuresTheDiffAsThePackageSelectorDoes: the same two-dot, no-rename
// diff against the base, so the selector sees the change the package selector
// did.
func TestSelectMeasuresTheDiffAsThePackageSelectorDoes(t *testing.T) {
	cmd := &diffCommand{files: []string{"app/doctor.go"}}
	Select(context.Background(), Input{Root: selectTree(t), Base: "origin/main", Packages: []string{"./app"}, Command: cmd})
	want := []string{"git", "diff", "--name-only", "--no-renames", "origin/main"}
	if !slices.Equal(cmd.args, want) {
		t.Fatalf("command = %v, want %v", cmd.args, want)
	}
}

// TestSelectRunsAWholePackageOutsideTheMap: a package the map does not opt in
// is today's answer, the whole package, whatever changed in it.
func TestSelectRunsAWholePackageOutsideTheMap(t *testing.T) {
	s := one(t, selectIn(t, selectTree(t), []string{"app/doctor.go"}, "./other"))
	if s.Package != "./other" || len(s.Tests) != 0 {
		t.Fatalf("selection = %+v, want ./other whole", s)
	}
}

// TestSelectRunsAWholePackageForADoubt is D3834: every path or file the
// selector cannot place makes the package run whole, because a missing label
// only costs time and a wrong selection can miss a failure.
func TestSelectRunsAWholePackageForADoubt(t *testing.T) {
	cases := []struct {
		name string
		// setup writes the case's own files into the fixture.
		setup func(t *testing.T, root string)
		// files is the diff.
		files []string
	}{
		{
			name:  "a changed source path matching no glob",
			files: []string{"app/notes.md"},
		},
		{
			name:  "a changed test file of another package",
			files: []string{"app/doctor.go", "other/other_test.go"},
		},
		{
			name: "an unlabelled test file in the package",
			setup: func(t *testing.T, root string) {
				writeFile(t, root, "app/stray_test.go", "package app\n\nimport \"testing\"\n\nfunc TestStray(t *testing.T) {}\n")
			},
			files: []string{"app/doctor.go"},
		},
		{
			name: "a changed test file with no Test function",
			setup: func(t *testing.T, root string) {
				writeFile(t, root, "app/helper_test.go", "package app\n\nimport \"testing\"\n\nfunc helper(t *testing.T) {}\n")
			},
			files: []string{"app/helper_test.go"},
		},
		{
			name: "a changed test file declaring a shared symbol",
			setup: func(t *testing.T, root string) {
				writeFile(t, root, "app/shared_test.go", labelFile("app", "doctor", "TestShared")+"\nfunc helper() {}\n")
			},
			files: []string{"app/shared_test.go"},
		},
		{
			name: "a changed test file declaring TestMain",
			setup: func(t *testing.T, root string) {
				writeFile(t, root, "app/tmain_test.go", "package app\n\n"+Directive+" doctor\n\nimport \"testing\"\n\nfunc TestMain(m *testing.M) {}\n")
			},
			files: []string{"app/tmain_test.go"},
		},
		{
			name: "a changed test file declaring init",
			setup: func(t *testing.T, root string) {
				writeFile(t, root, "app/init_test.go", labelFile("app", "doctor", "TestInit")+"\nfunc init() {}\n")
			},
			files: []string{"app/init_test.go"},
		},
		{
			name:  "a deleted test file",
			files: []string{"app/gone_test.go"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := selectTree(t)
			if c.setup != nil {
				c.setup(t, root)
			}
			s := one(t, selectIn(t, root, c.files, "./app"))
			if s.Package != "./app" || len(s.Tests) != 0 {
				t.Fatalf("selection = %+v, want ./app whole", s)
			}
		})
	}
}

// TestSelectRunsAWholePackageOverThreeHundredNames: past the bound a -run list
// is one nobody can read, and the whole package is the safe answer.
func TestSelectRunsAWholePackageOverThreeHundredNames(t *testing.T) {
	root := selectTree(t)
	writeFile(t, root, "app/doctor_big_test.go", labelFile("app", "doctor", builtNames("TestBig", 301, 1)...))
	s := one(t, selectIn(t, root, []string{"app/doctor.go"}, "./app"))
	if len(s.Tests) != 0 {
		t.Fatalf("tests = %d names, want the whole package", len(s.Tests))
	}
}

// TestSelectRunsAWholePackageOverAnOversizeRegex: a selection that fits the
// count bound can still build a regex past the byte one, and the byte bound
// alone is what the selector refuses it for.
func TestSelectRunsAWholePackageOverAnOversizeRegex(t *testing.T) {
	root := selectTree(t)
	// The fixture's own three names count too, so the long ones stop just below
	// the count bound: over it, the case would pass with the byte bound gone.
	big := builtNames("TestLong", maxSelected-3, 40)
	writeFile(t, root, "app/doctor_big_test.go", labelFile("app", "doctor", big...))
	selected := append([]string{"TestCoreA", "TestDoctorA", "TestDoctorB"}, big...)
	if n := len(selected); n > maxSelected {
		t.Fatalf("the fixture selects %d names, want at most %d: the count bound would trip first", n, maxSelected)
	}
	if got := len(Selection{Tests: selected}.regex()); got <= maxRegex {
		t.Fatalf("the fixture regex is %d bytes, want over %d: the case would not exercise the bound", got, maxRegex)
	}
	s := one(t, selectIn(t, root, []string{"app/doctor.go"}, "./app"))
	if len(s.Tests) != 0 {
		t.Fatalf("tests = %d names, want the whole package", len(s.Tests))
	}
}

// builtNames builds n distinct Test names, each padded to pad extra characters.
func builtNames(prefix string, n, pad int) []string {
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, fmt.Sprintf("%s%04d%s", prefix, i, strings.Repeat("X", pad)))
	}
	return out
}

// TestSelectPrintsNoPackageWithNoTest: a package with nothing to run is left
// out, not run whole (test-labels.md).
func TestSelectPrintsNoPackageWithNoTest(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, MapPath, `{"version":1,"packages":["app"],"labels":{"doctor":["app/doctor*.go"],"budget":["app/budget*.go"]}}`)
	writeFile(t, root, "app/doctor.go", "package app\n")
	writeFile(t, root, "app/budget_test.go", labelFile("app", "budget", "TestBudget"))
	if sels := selectIn(t, root, []string{"app/doctor.go"}, "./app"); len(sels) != 0 {
		t.Fatalf("selections = %v, want none", sels)
	}
}

// TestSelectIsTodaysAnswerForEveryDoubtAtTheSelector: a map that will not load,
// an empty map and a diff that failed all leave every package whole, which is
// what the caller runs without a selector.
func TestSelectIsTodaysAnswerForEveryDoubtAtTheSelector(t *testing.T) {
	cases := []struct {
		name   string
		mapDoc string
		files  []string
		err    error
	}{
		{name: "no map at all", mapDoc: "", files: []string{"app/doctor.go"}},
		{name: "a map that does not load", mapDoc: `{"version":1,`, files: []string{"app/doctor.go"}},
		{name: "an empty map", mapDoc: `{"version":1,"packages":[],"labels":{}}`, files: []string{"app/doctor.go"}},
		{name: "a diff that failed", mapDoc: selectMap, files: []string{"app/doctor.go"}, err: errors.New("no such commit")},
		{name: "nothing changed", mapDoc: selectMap},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := selectTree(t)
			if c.mapDoc != "" {
				writeFile(t, root, MapPath, c.mapDoc)
			} else if err := removeFile(root, MapPath); err != nil {
				t.Fatal(err)
			}
			cmd := &diffCommand{files: c.files, err: c.err}
			sels := Select(context.Background(), Input{Root: root, Base: "origin/main", Packages: []string{"./app"}, Command: cmd})
			if s := one(t, sels); s.Package != "./app" || len(s.Tests) != 0 {
				t.Fatalf("selection = %+v, want ./app whole", s)
			}
		})
	}
}

// TestSelectRunsEveryPackageOfTheChange: one line per package, in the order the
// package selector gave them, the ones it narrows with a filter and the rest
// bare.
func TestSelectRunsEveryPackageOfTheChange(t *testing.T) {
	lines := Lines(selectIn(t, selectTree(t), []string{"app/doctor.go"}, "./app", "./other"))
	want := []string{"./app -run '^(TestCoreA|TestDoctorA|TestDoctorB)$'", "./other"}
	if !slices.Equal(lines, want) {
		t.Fatalf("lines = %v, want %v", lines, want)
	}
}
