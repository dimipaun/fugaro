package ciselect

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// goMod is the module line every fixture needs: the scan resolves an import
// path to a directory through it.
const goMod = "module example.com/m\n\ngo 1.24\n"

// tree writes a fixture checkout — the file names with their bodies, the
// directories made as it goes — and returns its root. Every test scans a tree of
// its own, so none of them depends on this repository's files or on the working
// directory a test happens to run in.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func scanTree(t *testing.T, files map[string]string) ReadMap {
	t.Helper()
	m, err := Scan(tree(t, files))
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	return m
}

// entry is one package's line in the map, and fails the test when the map has
// none: a package that reads nothing is not in the map at all, so a missing
// entry is a finding about the scan.
func entry(t *testing.T, m ReadMap, pkg string) PackageReads {
	t.Helper()
	for _, p := range m.Packages {
		if p.Package == pkg {
			return p
		}
	}
	t.Fatalf("the read map has no entry for %s: %+v", pkg, m.Packages)
	return PackageReads{}
}

func wantReads(t *testing.T, p PackageReads, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(p.Reads, w) {
			t.Errorf("%s reads %v, want %s among them", p.Package, p.Reads, w)
		}
	}
}

func wantNoReads(t *testing.T, p PackageReads, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if slices.Contains(p.Reads, u) {
			t.Errorf("%s reads %s, want it not to: %v", p.Package, u, p.Reads)
		}
	}
}

func TestScanFindsLiteralRepoPaths(t *testing.T) {
	m := scanTree(t, map[string]string{
		"go.mod":                goMod,
		"docs/x.md":             "x\n",
		"docs/how-to/a.md":      "a\n",
		"internal/a/b.go":       "package a\n",
		"internal/c/d.go":       "package c\n",
		"internal/a/testdata/y": "y\n",
		"internal/a/a_test.go": `package a

import (
	"os"
	"path/filepath"
)

func TestReads(t *testing.T) {
	_ = readRepoFile("../../docs/x.md")
	_ = readRepoFile("internal/c/d.go")
	_, _ = os.ReadFile(filepath.Join(repoRoot(), "internal", "a", "b.go"))
	_, _ = filepath.Glob("../../docs/how-to/*.md")
	_, _ = os.ReadFile("testdata/" + os.Getenv("FUGARO_FIXTURE"))
}

func readRepoFile(name string) []byte { return nil }

func repoRoot() string { return "../.." }
`,
	})

	p := entry(t, m, "./internal/a")
	wantReads(t, p,
		"docs/x.md",              // a literal climbing out of the package
		"internal/a/b.go",        // filepath.Join of the repository root
		"internal/c/d.go",        // a helper handed a path from the repository root
		"docs/how-to/*.md",       // a literal pattern, kept as written
		"internal/a/testdata/**", // the literal prefix of a name built at run time
	)
	if p.Any {
		t.Errorf("./internal/a is any, want a finite list: %v", p.Reads)
	}
}

func TestScanMarksADynamicPathAny(t *testing.T) {
	m := scanTree(t, map[string]string{
		"go.mod":    goMod,
		"docs/x.md": "x\n",
		"internal/dynamic/dynamic_test.go": `package dynamic

import (
	"os"
	"path/filepath"
)

func TestDynamic(t *testing.T) {
	name := os.Getenv("FUGARO_FILE")
	_, _ = os.ReadFile(filepath.Join(repoRoot(), name))
}

func repoRoot() string { return "../.." }
`,
		"internal/finite/finite_test.go": `package finite

import "os"

func TestFinite(t *testing.T) {
	_, _ = os.ReadFile("../../docs/x.md")
}
`,
	})

	d := entry(t, m, "./internal/dynamic")
	if !d.Any {
		t.Errorf("./internal/dynamic is not any, want any: %v", d.Reads)
	}
	// `any` is per package: the one that names its file is still a list, or the
	// map would save nothing (F1).
	f := entry(t, m, "./internal/finite")
	if f.Any {
		t.Errorf("./internal/finite is any, want a finite list: %v", f.Reads)
	}
	wantReads(t, f, "docs/x.md")
}

func TestScanMarksEveryWalkerAny(t *testing.T) {
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/w1/w1_test.go": `package w1

import (
	"io/fs"
	"path/filepath"
)

func TestWalk(t *testing.T) {
	_ = filepath.WalkDir("../..", func(p string, d fs.DirEntry, err error) error { return nil })
}
`,
		"internal/w2/w2_test.go": `package w2

import "os"

func TestReadDir(t *testing.T) {
	root := os.Getenv("FUGARO_ROOT")
	_, _ = os.ReadDir(root)
}
`,
		"internal/w3/w3_test.go": `package w3

import (
	"io/fs"
	"os"
)

func TestWalkFS(t *testing.T) {
	_ = fs.WalkDir(os.DirFS("../.."), ".", func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata":
				return fs.SkipDir
			}
		}
		return nil
	})
}
`,
		"internal/w4/testdata/one.txt": "one\n",
		"internal/w4/w4_test.go": `package w4

import (
	"io/fs"
	"path/filepath"
)

func TestWalkFixture(t *testing.T) {
	_ = filepath.WalkDir("testdata", func(p string, d fs.DirEntry, err error) error { return nil })
}
`,
	})

	// Every walker, not the three F3 happens to name: one that walks the
	// repository, one that walks a root it cannot read, one that walks through
	// an fs.FS of the repository.
	for _, pkg := range []string{"./internal/w1", "./internal/w2", "./internal/w3"} {
		if p := entry(t, m, pkg); !p.Any {
			t.Errorf("%s is not any, want any: %v", pkg, p.Reads)
		}
	}
	// The ignores the walk states, and only those: they narrow what the any
	// covers (R4).
	w3 := entry(t, m, "./internal/w3")
	for _, want := range []string{".git", "node_modules", "testdata"} {
		if !slices.Contains(w3.Ignores, want) {
			t.Errorf("./internal/w3 ignores %v, want %s among them", w3.Ignores, want)
		}
	}
	// A walk of one directory the scan can name is a list, not `any`.
	w4 := entry(t, m, "./internal/w4")
	if w4.Any {
		t.Errorf("./internal/w4 is any, want a finite list: %v", w4.Reads)
	}
	wantReads(t, w4, "internal/w4/testdata/**")
}

func TestScanScopesABindingToItsFunction(t *testing.T) {
	// A name means what the function reading it holds, not what the last
	// function in the file to use the name held: the scratch directory of one
	// test function must not make the walker beside it read as a walk of a
	// scratch directory, which is a walker neither `any` nor listed (R4).
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/s1/s1_test.go": `package s1

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestScratch(t *testing.T) {
	root := t.TempDir()
	_, _ = os.ReadDir(root)
}

func walkAll(t *testing.T, root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
}

func TestWalksTheRepository(t *testing.T) { walkAll(t, repoRoot()) }

func repoRoot() string { return "../.." }
`,
	})

	if p := entry(t, m, "./internal/s1"); !p.Any {
		t.Errorf("./internal/s1 is not any, want a walk of the root it cannot read: %v", p.Reads)
	}
}

func TestScanBindsAFunctionsParameters(t *testing.T) {
	// A parameter shadows the file's own name of the same kind: `walkAll`'s root
	// is what its caller passes, and while the scan cannot read that, a caller
	// passing `repoRoot()` makes the walk a walk of the repository (R4). The
	// package-level scratch path of the same name says nothing about it.
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/s2/s2_test.go": `package s2

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

var root = os.TempDir()

func walkAll(t *testing.T, root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
}

func TestWalksTheRepository(t *testing.T) { walkAll(t, repoRoot()) }

func repoRoot() string { return "../.." }
`,
	})

	if p := entry(t, m, "./internal/s2"); !p.Any {
		t.Errorf("./internal/s2 is not any, want a walk of the root it cannot read: %v", p.Reads)
	}
}

func TestScanKeepsRootednessThroughAScratchAssignment(t *testing.T) {
	// A name that holds the repository root at one assignment and a scratch
	// directory at the next may still be the root: letting the last assignment
	// decide leaves the walker neither `any` nor listed, the false negative R4
	// forbids, so the rooted reading wins.
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/s3/s3_test.go": `package s3

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestWalksAfterAScratchAssignment(t *testing.T) {
	root := repoRoot()
	root = os.TempDir()
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
}

func repoRoot() string { return "../.." }
`,
	})

	if p := entry(t, m, "./internal/s3"); !p.Any {
		t.Errorf("./internal/s3 is not any, want a walk of the root it cannot read: %v", p.Reads)
	}
}

func TestScanKeepsAHelperUsedAsAValueInASiblingFileAny(t *testing.T) {
	// A function handed to another function is called somewhere the scan cannot
	// see, so the one call it can name says nothing about the tree it reaches:
	// the package is `any`, not the single directory that call passes (R4). The
	// sibling file is the point — the declaration is not in the file that uses
	// it, and a scan that looked for the used name among the declaring file's
	// own functions only would answer the demand from the visible call site and
	// drop the package to a finite list that omits the invisible call.
	m := scanTree(t, map[string]string{
		"go.mod":    goMod,
		"docs/a.md": "a\n",
		"internal/r/helper_test.go": `package r

import (
	"io/fs"
	"path/filepath"
)

// walkAll walks the directory its caller names.
func walkAll(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
}
`,
		"internal/r/r_test.go": `package r

import "testing"

func TestWalksTheDocs(t *testing.T) {
	walkAll("../../docs")
	use(walkAll)
}

func use(f func(string)) {}
`,
	})

	p := entry(t, m, "./internal/r")
	if !p.Any {
		t.Errorf("./internal/r reads %v and is not any, want any: walkAll is used as a value in r_test.go, so the calls the scan can name do not bound what it walks", p.Reads)
	}
}

func TestScanKeepsAHelperUsedAsAValueInAnotherPackageAny(t *testing.T) {
	// The same guard across packages: `h.WalkAll` handed on in another
	// package's test is a call the scan cannot see, so the call it can name —
	// the one written beside it — does not bound what the helper walks. The
	// name belongs to the directory that declares it, and the using file's
	// package is not that directory, so a mark kept by the using package's own
	// name list would miss it.
	m := scanTree(t, map[string]string{
		"go.mod":    goMod,
		"docs/a.md": "a\n",
		"internal/h/helper_test.go": `package h

import (
	"io/fs"
	"path/filepath"
)

// WalkAll walks the directory its caller names.
func WalkAll(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
}
`,
		"internal/u/u_test.go": `package u

import (
	"testing"

	"example.com/m/internal/h"
)

func TestHandsTheHelperOn(t *testing.T) {
	h.WalkAll("../../docs")
	invoke(h.WalkAll)
}

func invoke(f func(string)) {}
`,
	})

	p := entry(t, m, "./internal/h")
	if !p.Any {
		t.Errorf("./internal/h reads %v and is not any, want any: WalkAll is handed to invoke in another package's test, so the call the scan can name does not bound what it walks", p.Reads)
	}
}

func TestScanKeepsAWalkOfATransformedParameterAny(t *testing.T) {
	// filepath.Dir and filepath.Base answer something the caller did not pass:
	// a walk of one reaches the directory above the path, or the name at the
	// end of it, and neither is what the argument names. Answering the demand
	// with the caller's argument resolves the walk to the argument's own
	// directory and drops the one it walks (R4).
	m := scanTree(t, map[string]string{
		"go.mod":        goMod,
		"docs/a.md":     "a\n",
		"docs/sub/b.md": "b\n",
		"internal/dir/d_test.go": `package dir

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// walkParent walks the directory above the path it is handed.
func walkParent(root string) {
	_ = filepath.WalkDir(filepath.Dir(root), func(p string, d fs.DirEntry, err error) error { return nil })
}

func TestWalks(t *testing.T) { walkParent("../../docs/sub") }
`,
		"internal/base/b_test.go": `package base

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// walkNamed walks the entry the path it is handed ends in.
func walkNamed(root string) {
	_ = filepath.WalkDir(filepath.Base(root), func(p string, d fs.DirEntry, err error) error { return nil })
}

func TestWalks(t *testing.T) { walkNamed("../../docs/sub") }
`,
	})

	for _, pkg := range []string{"./internal/dir", "./internal/base"} {
		p := entry(t, m, pkg)
		if !p.Any {
			t.Errorf("%s reads %v and is not any, want any: the walk root is a path built from the caller's argument, not the argument itself", pkg, p.Reads)
		}
	}
}

func TestScanKeepsAReassignedNameFromBorrowingTheParametersAnswer(t *testing.T) {
	// A name that holds the caller's path at one assignment and a path built
	// from it at the next holds the second: keeping the parameter through the
	// rebinding answers the walk from the caller's argument and names the tree
	// the name no longer points at, so a change under the path it really walks
	// selects nothing (R4).
	m := scanTree(t, map[string]string{
		"go.mod":    goMod,
		"docs/a.md": "a\n",
		"internal/s4/s4_test.go": `package s4

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// walkUp walks the directory three levels above the path it is handed.
func walkUp(root string) {
	dir := root
	dir = filepath.Join(dir, "..", "..", "..")
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error { return nil })
}

func TestWalks(t *testing.T) { walkUp("../../docs") }
`,
	})

	if p := entry(t, m, "./internal/s4"); !p.Any {
		t.Errorf("./internal/s4 reads %v and is not any, want any: dir holds the joined path and not the caller's argument", p.Reads)
	}
}

func TestScanKeepsAWalkOfAReassignedParameterAny(t *testing.T) {
	// The body is read once and in order, so the walk written before the name
	// moves is answered from the caller's argument — but the loop runs it again
	// with the new value, so an answer from that argument names the tree of the
	// first pass and misses the ones the later passes reach (R4).
	m := scanTree(t, map[string]string{
		"go.mod":        goMod,
		"docs/a.md":     "a\n",
		"docs/sub/b.md": "b\n",
		"internal/loop/loop_test.go": `package loop

import (
	"io/fs"
	"path/filepath"
	"testing"
)

// walkUp walks what it is handed, then the directory above it, and so on.
func walkUp(root string) {
	for root != "." {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
		root = filepath.Dir(root)
	}
}

func TestWalks(t *testing.T) { walkUp("../../docs/sub") }
`,
	})

	if p := entry(t, m, "./internal/loop"); !p.Any {
		t.Errorf("./internal/loop reads %v and is not any, want any: the walk runs again after the name is reassigned", p.Reads)
	}
}

func TestScanKeepsAnInstantiatedHelperAny(t *testing.T) {
	// A generic helper called by a plain name — its type argument inferred —
	// has a call site the scan records, and the same helper instantiated by
	// name, `h.WalkAll[int](…)`, is one it does not read as a call at all. The
	// instantiation is therefore an invisible site: with the recorded call
	// alone answering, the package narrows to what that one call passes and
	// drops what the instantiated one walks (R4).
	m := scanTree(t, map[string]string{
		"go.mod":       goMod,
		"docs/a.md":    "a\n",
		"schemas/s.md": "s\n",
		"internal/h/helper_test.go": `package h

import (
	"io/fs"
	"path/filepath"
)

// WalkAll walks the directory its caller names. The second parameter is what
// the caller's type argument is inferred from.
func WalkAll[T any](root string, _ T) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { return nil })
}
`,
		"internal/u/u_test.go": `package u

import (
	"testing"

	"example.com/m/internal/h"
)

func TestWalks(t *testing.T) {
	h.WalkAll("../../docs", 0)
	h.WalkAll[int]("../../schemas", 0)
}
`,
	})

	p := entry(t, m, "./internal/h")
	if !p.Any {
		t.Errorf("./internal/h reads %v and is not any, want any: WalkAll is also instantiated by name, a call the scan does not read, so the call it can name does not bound what it walks", p.Reads)
	}
}

func TestScanFollowsABuildByImportPath(t *testing.T) {
	// The built package sorts after the package that builds it, so a closure
	// taken while the tree is still being read would miss the dependency: the
	// scan only learns a package's imports when it reaches its files.
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/z/gen/main.go": `package main

import "example.com/m/internal/z/gen/dep"

func main() { dep.Do() }
`,
		"internal/z/gen/dep/dep.go": "package dep\n\nfunc Do() {}\n",
		"internal/a/a_test.go": `package a

import (
	"os/exec"
	"path/filepath"
)

func TestBuild(t *testing.T) {
	cmd := exec.Command("go", "run", "example.com/m/internal/z/gen")
	cmd.Dir = filepath.Join(repoRoot(), "internal", "z", "gen")
	_ = cmd.Run()
}

func repoRoot() string { return "../.." }
`,
	})

	// A test that builds a package by import path reads that package and
	// everything it imports, which no import edge of the test's own package
	// leads to (F2). The scan of path literals alone cannot see it: the import
	// path names no file.
	p := entry(t, m, "./internal/a")
	wantReads(t, p, "internal/z/gen/**", "internal/z/gen/dep/**")
	if p.Any {
		t.Errorf("./internal/a is any, want the closure of the built package: %v", p.Reads)
	}
}

func TestScanFollowsABuildThroughATableOfImportPaths(t *testing.T) {
	// internal/testutil/build.go builds cmd/fugaro and the fake claude out of a
	// table it ranges over, so the argument the go command is handed is a
	// variable. The packages the table holds are still built, and a test that
	// calls the helper reads them however it spells the call (R4).
	helper := `package testutil

import (
	"os/exec"
	"path/filepath"
)

func Build(name string) string {
	dir, _ := os.MkdirTemp("", "bin-")
	for n, pkg := range map[string]string{
		"fugaro": "example.com/m/internal/z/gen",
		"claude": "example.com/m/internal/z/other",
	} {
		_ = exec.Command("go", "build", "-o", filepath.Join(dir, n), pkg).Run()
	}
	return filepath.Join(dir, name)
}
`
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/z/gen/main.go": `package main

import "example.com/m/internal/z/gen/dep"

func main() { dep.Do() }
`,
		"internal/z/gen/dep/dep.go":  "package dep\n\nfunc Do() {}\n",
		"internal/z/other/main.go":   "package main\n\nfunc main() {}\n",
		"internal/testutil/build.go": helper,
		"internal/a/a_test.go": `package a

import (
	"testing"

	"example.com/m/internal/testutil"
)

func TestBuild(t *testing.T) { _ = testutil.Build("fugaro") }
`,
	})

	a := entry(t, m, "./internal/a")
	wantReads(t, a, "internal/z/gen/**", "internal/z/gen/dep/**", "internal/z/other/**")
	if a.Any {
		t.Errorf("./internal/a is any, want the closure of the built packages: %v", a.Reads)
	}
}

func TestScanMarksAnUnreadableBuildArgumentAny(t *testing.T) {
	// The same shape with a table the scan cannot read: nothing names the built
	// package, so the test that calls the helper may read anything and the map
	// says so (R4).
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/testutil/build.go": `package testutil

import "os/exec"

func Build(pkg string) {
	_ = exec.Command("go", "build", pkg).Run()
}
`,
		"internal/a/a_test.go": `package a

import (
	"testing"

	"example.com/m/internal/testutil"
)

func TestBuild(t *testing.T) { testutil.Build("example.com/m/internal/z/gen") }
`,
	})

	if a := entry(t, m, "./internal/a"); !a.Any {
		t.Errorf("./internal/a is not any, want any: %v", a.Reads)
	}
}

func TestScanFollowsABuildOfAParameterByImportPath(t *testing.T) {
	// A helper that builds its pkg parameter reaches the built package and
	// everything it imports: the demand is answered from the call site, and the
	// answer is the import closure. The imports must be recorded before the
	// demands are answered, or the closure is empty and the map names the built
	// package's own directory alone, selecting fewer tests than the change can
	// break (R4).
	m := scanTree(t, map[string]string{
		"go.mod": goMod,
		"internal/z/gen/main.go": `package main

import "example.com/m/internal/z/gen/dep"

func main() { dep.Do() }
`,
		"internal/z/gen/dep/dep.go": "package dep\n\nfunc Do() {}\n",
		"internal/testutil/build.go": `package testutil

import "os/exec"

func Build(pkg string) {
	_ = exec.Command("go", "build", pkg).Run()
}
`,
		"internal/a/a_test.go": `package a

import (
	"testing"

	"example.com/m/internal/testutil"
)

func TestBuild(t *testing.T) { testutil.Build("example.com/m/internal/z/gen") }
`,
	})

	a := entry(t, m, "./internal/a")
	wantReads(t, a, "internal/z/gen/**", "internal/z/gen/dep/**")
	if a.Any {
		t.Errorf("./internal/a is any, want the closure of the built package: %v", a.Reads)
	}
}

func TestScanMarksAWalkOfTheRootThroughAHelperAny(t *testing.T) {
	m := scanTree(t, map[string]string{
		"go.mod":           goMod,
		"testdata/one.txt": "one\n",
		"internal/testutil/root.go": `package testutil

// ModuleRoot is the repository root: a test names a path under it, and one
// walks it.
func ModuleRoot() string { return "../.." }
`,
		"internal/w1/w1_test.go": `package w1

import (
	"io/fs"
	"path/filepath"
)

func TestWalkTheRoot(t *testing.T) {
	_ = filepath.WalkDir(repoRoot(), func(p string, d fs.DirEntry, err error) error { return nil })
}

func repoRoot() string { return "../.." }
`,
		"internal/w2/w2_test.go": `package w2

import (
	"os"
	"testing"

	"example.com/m/internal/testutil"
)

func TestReadDirTheRoot(t *testing.T) {
	_, _ = os.ReadDir(testutil.ModuleRoot())
}
`,
		"internal/w3/w3_test.go": `package w3

import (
	"io/fs"
	"path/filepath"
)

func TestWalkOneDirectory(t *testing.T) {
	_ = filepath.WalkDir(filepath.Join(repoRoot(), "testdata"), func(p string, d fs.DirEntry, err error) error { return nil })
}

func repoRoot() string { return "../.." }
`,
	})

	// A walk of the repository root is a walk of the repository however the root
	// is spelled: a helper that answers it is the root, not a path the scan
	// cannot resolve, and recording nothing would leave the package reading
	// nothing at all (F3, R4).
	for _, pkg := range []string{"./internal/w1", "./internal/w2"} {
		if p := entry(t, m, pkg); !p.Any {
			t.Errorf("%s is not any, want any: %v", pkg, p.Reads)
		}
	}
	// And a directory under the root reached through the same helper is still a
	// directory with a finite list.
	w3 := entry(t, m, "./internal/w3")
	if w3.Any {
		t.Errorf("./internal/w3 is any, want a finite list: %v", w3.Reads)
	}
	wantReads(t, w3, "testdata/**")
}

func TestScanSkipsAPathTheCheckoutIgnores(t *testing.T) {
	const reader = "internal/a/a_test.go"
	files := map[string]string{
		"go.mod":           goMod,
		".gitignore":       "# the reports the test command writes\n/reports/\n",
		"reports/tree.xml": "<testsuite/>\n",
		"docs/x.md":        "x\n",
		reader: `package a

import (
	"os"
	"path/filepath"
)

func TestReads(t *testing.T) {
	_, _ = os.ReadFile("../../docs/x.md")
	_, _ = os.ReadFile(filepath.Join(repoRoot(), "reports", "tree.xml"))
}

func repoRoot() string { return "../.." }
`,
	}
	root := tree(t, files)
	// The reports directory is on the disk — a verify run leaves one — and the
	// checkout ignores it, so it is in no commit and in no diff: a scan that
	// recorded the read would write a map no clean clone reproduces.
	git(t, root, "init", "-q")
	git(t, root, "add", "--", "go.mod", ".gitignore", "docs/x.md", reader)

	m, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	p := entry(t, m, "./internal/a")
	wantReads(t, p, "docs/x.md")
	wantNoReads(t, p, "reports/tree.xml", "reports/**")
	if p.Any {
		t.Errorf("./internal/a is any, want a finite list: %v", p.Reads)
	}
}

// git runs one git command in root, failing the test on error. The scan reads
// the checkout with git itself, so the fixture that pins it is a real, small
// repository rather than a directory shaped like one.
func git(t *testing.T, root string, args ...string) {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestScanAttributesAHelpersReadsToItsImporters(t *testing.T) {
	const (
		fixtureRead = "internal/testutil/testdata/fixture-repo/a.txt"
		testutil    = `package testutil

import (
	"os"
	"path/filepath"
)

func Fixture(name string) []byte {
	data, err := os.ReadFile(filepath.Join("testdata", "fixture-repo", "a.txt"))
	if err != nil {
		panic(err)
	}
	return data
}
`
	)
	m := scanTree(t, map[string]string{
		"go.mod":                       goMod,
		"internal/testutil/fixture.go": testutil,
		"internal/testutil/testdata/fixture-repo/a.txt": "a\n",
		"internal/one/one_test.go": `package one

import (
	"testing"

	"example.com/m/internal/testutil"
)

func TestOne(t *testing.T) { _ = testutil.Fixture("a") }
`,
		"internal/two/two_test.go": `package two

import (
	"testing"

	"example.com/m/internal/testutil"
)

func TestTwo(t *testing.T) { _ = testutil.Fixture("a") }
`,
		"docs/z.md": "z\n",
		"internal/three/three_test.go": `package three

import (
	"os"
	"testing"
)

func TestThree(t *testing.T) {
	_, _ = os.ReadFile("../../docs/z.md")
}
`,
	})

	// A helper's reads belong to every test package that imports it, directly or
	// through another package (fixture.go reaches internal/runner that way).
	for _, pkg := range []string{"./internal/one", "./internal/two"} {
		wantReads(t, entry(t, m, pkg), fixtureRead)
	}
	// And to no other: a package that does not import the helper pays nothing
	// for it, and a directory with no test file of its own is not a package the
	// selector runs at all.
	three := entry(t, m, "./internal/three")
	wantReads(t, three, "docs/z.md")
	wantNoReads(t, three, fixtureRead)
	for _, p := range m.Packages {
		if p.Package == "./internal/testutil" {
			t.Errorf("the map has an entry for internal/testutil, a directory with no test file: %+v", p)
		}
	}
}

func TestScanFollowsASourcedShellLibrary(t *testing.T) {
	m := scanTree(t, map[string]string{
		"go.mod":                    goMod,
		"scripts/retry.sh":          "#!/usr/bin/env bash\nretry() { :; }\n",
		"scripts/release-gate.sh":   "#!/usr/bin/env bash\nset -eu\n. \"$(dirname \"$0\")/retry.sh\"\n",
		"scripts/versions.sh":       "#!/usr/bin/env bash\nversion() { :; }\n",
		"scripts/hotfix-commits.sh": "#!/usr/bin/env bash\ncommits() { :; }\n",
		"scripts/release.sh":        "#!/usr/bin/env bash\nsource \"$(dirname \"$0\")/versions.sh\"\nsource \"$(dirname \"$0\")/hotfix-commits.sh\"\n",
		"internal/gate/gate_test.go": `package gate

import (
	"os/exec"
	"path/filepath"
	"testing"
)

const gate = "release-gate.sh"

const release = "release.sh"

func TestRunsTheScripts(t *testing.T) {
	_ = exec.Command("bash", filepath.Join(repoRoot(), "scripts", gate)).Run()
	_ = exec.Command("bash", filepath.Join(repoRoot(), "scripts", release)).Run()
}

func repoRoot() string { return "../.." }
`,
	})

	// A test that runs a script reads the script and what the script sources:
	// the change that matters may be one directory away from the one the test
	// names (release-gate.sh sources retry.sh).
	p := entry(t, m, "./internal/gate")
	wantReads(t, p,
		"scripts/release-gate.sh", "scripts/retry.sh",
		"scripts/release.sh", "scripts/versions.sh", "scripts/hotfix-commits.sh",
	)
}

func TestScanIsDeterministic(t *testing.T) {
	files := map[string]string{
		"go.mod":                goMod,
		"docs/x.md":             "x\n",
		"internal/z/z_test.go":  "package z\n\nimport \"os\"\n\nfunc TestZ(t *testing.T) { _, _ = os.ReadFile(\"../../docs/x.md\") }\n",
		"internal/a/a_test.go":  "package a\n\nimport \"os\"\n\nfunc TestA(t *testing.T) { _, _ = os.ReadFile(\"../../docs/x.md\") }\n",
		"internal/m/testdata/y": "y\n",
		"internal/m/m_test.go":  "package m\n\nimport \"os\"\n\nfunc TestM(t *testing.T) { _, _ = os.ReadDir(\"../..\") }\n",
	}
	root := tree(t, files)
	first, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	second, err := Scan(root)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	a, err := MarshalReadMap(first)
	if err != nil {
		t.Fatalf("MarshalReadMap: %v", err)
	}
	b, err := MarshalReadMap(second)
	if err != nil {
		t.Fatalf("MarshalReadMap: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("two scans of one tree differ:\n%s\n%s", a, b)
	}

	var names []string
	for _, p := range first.Packages {
		names = append(names, p.Package)
		if !slices.IsSorted(p.Reads) {
			t.Errorf("%s reads are not sorted: %v", p.Package, p.Reads)
		}
		if !slices.IsSorted(p.Ignores) {
			t.Errorf("%s ignores are not sorted: %v", p.Package, p.Ignores)
		}
	}
	if !slices.IsSorted(names) {
		t.Errorf("the packages are not sorted: %v", names)
	}

	// The committed file is read back by the selector, so what it writes must
	// load as it stands.
	file := filepath.Join(t.TempDir(), "read-map.json")
	if err := os.WriteFile(file, a, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadReadMap(file)
	if err != nil {
		t.Fatalf("LoadReadMap: %v", err)
	}
	again, err := MarshalReadMap(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, again) {
		t.Errorf("the map does not survive a round trip:\n%s\n%s", a, again)
	}
}

func TestLoadReadMapRefusesAnUnknownField(t *testing.T) {
	file := filepath.Join(t.TempDir(), "read-map.json")
	body := `{"packages":[{"package":"./internal/cli","walks":true}]}`
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReadMap(file); err == nil {
		t.Fatal("a map with a field this build does not know loaded, want a refusal")
	} else if !strings.Contains(err.Error(), "walks") {
		t.Errorf("the refusal does not name the field: %v", err)
	}
}

func TestScanNamesAnEmbeddedFile(t *testing.T) {
	m := scanTree(t, map[string]string{
		"go.mod":                  goMod,
		"internal/embed/guide.md": "the guide\n",
		"internal/embed/embed.go": `package embed

import _ "embed"

//go:embed guide.md
var guide string

func Guide() string { return guide }
`,
		"internal/embed/embed_test.go": `package embed

import "testing"

func TestGuide(t *testing.T) {
	if Guide() == "" {
		t.Fatal("no guide")
	}
}
`,
	})

	// The build reads an embedded file into the package's binary, so a change to
	// it is a change to that package and no import edge of any test says so.
	wantReads(t, entry(t, m, "./internal/embed"), "internal/embed/guide.md")
}
