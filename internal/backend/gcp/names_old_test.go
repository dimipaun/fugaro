package gcp

// names_old_test.go is job-model J5d-b1's check over the four names J5d
// deletes: JobName, ServiceAccountID and ProjectJobName's and
// ProjectServiceAccountID's (profile, provider, account) triple.
//
// It replaces J5d's ratchet (TestOldJobNamesOnlyShrink, which named the files
// that carried the four and could only shrink): the property J5d-b needs — no
// caller left — holds once this test passes, so it is the check that arms the
// deletion rather than a budget that records the debt. It counts *calls* and
// not prose: a comment or a message that names the four is a sentence about
// the derivation, while a call is what stops the function being deleted. The
// one user-facing message that names ProjectJobName (the runner's
// cannotPlaceJob detail) is deliberately left alone here, because the deletion
// changes no message a person reads.
//
// The whole surface is one file: names.go, which defines the four. Every
// remaining caller reads an old name from legacy_names.go, which holds its own
// copy of the rule and so calls none of the four. A call anywhere else is the
// defect, and a green run is what arms J5d-b2's deletion: no caller left means
// the four can go.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// oldJobNames is the four names J5d deletes, and oldJobNameOwners is the only
// non-test .go file allowed to reach them: the file that defines them. The
// transition's callers read an old name from legacy_names.go, which holds the
// rule itself and calls none of the four, so it needs no exemption and a green
// run really does mean the four have no caller.
var (
	oldJobNames      = []string{"JobName", "ServiceAccountID", "ProjectJobName", "ProjectServiceAccountID"}
	oldJobNameOwners = map[string]bool{
		"internal/backend/gcp/names.go": true,
	}
)

// oldJobNameCalls is every call of one of the four names in one parsed file:
// gcp.<name> wherever it appears (a call, a function value, a composite
// literal field), and the bare <name> only inside this package, where the
// qualifier would be a self-reference. A string literal that spells the name,
// and a comment, are not calls and are not counted.
func oldJobNameCalls(f *ast.File) []string {
	inThisPackage := f.Name != nil && f.Name.Name == "gcp"
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch e := n.(type) {
		case *ast.SelectorExpr:
			id, ok := e.X.(*ast.Ident)
			if ok && id.Name == "gcp" && isOldJobName(e.Sel.Name) {
				out = append(out, "gcp."+e.Sel.Name)
			}
		case *ast.Ident:
			if inThisPackage && isOldJobName(e.Name) && callsIt(f, e) {
				out = append(out, e.Name)
			}
		}
		return true
	})
	return out
}

func isOldJobName(name string) bool {
	for _, n := range oldJobNames {
		if n == name {
			return true
		}
	}
	return false
}

// callsIt reports whether ident is the function of a call, so that a bare
// identifier used as a name — a field, a parameter, a type — is not counted.
// The four are functions, and only a call site stops the deletion.
func callsIt(f *ast.File, ident *ast.Ident) bool {
	called := false
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id == ident {
				called = true
			}
		}
		return !called
	})
	return called
}

func TestNoOldJobNames(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := map[string]map[string]bool{}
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
		if oldJobNameOwners[rel] {
			return nil
		}
		file, err := parser.ParseFile(fset, path, body, 0)
		if err != nil {
			return err
		}
		for _, name := range oldJobNameCalls(file) {
			if found[name] == nil {
				found[name] = map[string]bool{}
			}
			found[name][rel] = true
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
	for name, files := range found {
		sorted := make([]string, 0, len(files))
		for f := range files {
			sorted = append(sorted, f)
		}
		sort.Strings(sorted)
		for _, f := range sorted {
			offences = append(offences, f+" calls "+name)
		}
	}
	if len(offences) == 0 {
		return
	}
	sort.Strings(offences)
	t.Fatalf("the old job names leave with their last callers (job-model J5d-b, F1, F11, F30: a job is a profile and a catalog entry). JobName, ServiceAccountID and ProjectJobName's triple may only be reached from names.go, which defines them; every other caller reads an old name from legacy_names.go, which holds the rule itself. A green run is what arms J5d-b2's deletion of the four:\n  %s",
		strings.Join(offences, "\n  "))
}
