package gcp

// names_old_test.go is job-model J5d-b1's census over the four names J5d
// deletes: JobName, ServiceAccountID and ProjectJobName's and
// ProjectServiceAccountID's (profile, provider, account) triple, and over the
// copies in legacy_names.go that stand in for them until the deletion.
//
// TestNoOldJobNames is the check that arms the deletion. It replaces J5d's
// ratchet (TestOldJobNamesOnlyShrink, which named the files that carried the
// four and could only shrink): the property J5d-b needs — no caller left —
// holds once this test passes, so it is the check that arms the deletion rather
// than a budget that records the debt. It counts *calls* and not prose: a
// comment or a message that names the four is a sentence about the derivation,
// while a call is what stops the function being deleted. The one user-facing
// message that names ProjectJobName (the runner's cannotPlaceJob detail) is
// deliberately left alone here, because the deletion changes no message a
// person reads.
//
// The whole surface is one file: names.go, which defines the four. Every
// remaining caller reads an old name from legacy_names.go, which holds its own
// copy of the rule and so calls none of the four. A call anywhere else is the
// defect, and a green run is what arms J5d-b2's deletion: no caller left means
// the four can go.
//
// TestNoLegacyNameCallersGrow is the other half of that bargain. A caller
// renamed to a Legacy* copy satisfies TestNoOldJobNames without moving
// anywhere, so on its own that test would say nothing about whether the
// derivation is still live — and a new launch or admission path could reach an
// old name through a copy with every check still green. This one pins the
// non-test files that may call a copy and fails when a file calls one it is not
// pinned for. Shrink is green, because J5d-a and J5d-b2 delete these callers one
// by one, and a file that stops calling leaves a dead entry behind rather than a
// failure: the pin's job is to stop a new caller, not to count the old ones.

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

var (
	oldJobNames      = []string{"JobName", "ServiceAccountID", "ProjectJobName", "ProjectServiceAccountID"}
	oldJobNameOwners = map[string]bool{
		"internal/backend/gcp/names.go": true,
	}

	// legacyNames are the four copies legacy_names.go holds for the callers that
	// still have to name a job or an account an installation deployed before the
	// profile-job switch.
	legacyNames = []string{"LegacyJobName", "LegacyServiceAccountID", "LegacyProjectJobName", "LegacyProjectServiceAccountID"}

	// legacyNameCallers pins, per non-test file, the copies that file may call
	// as of J5d-b1. Every caller here reads a name a pre-switch installation
	// really deployed — a job the runner must place a run on, an account credsvc
	// must admit, a job infra must go on planning, a job the reporting must find
	// — and each is named by the plan task that takes it away (J5d-a, J5d-b2,
	// J5c, JX9); legacy_names.go's header says which caller belongs to which.
	legacyNameCallers = map[string][]string{
		"internal/backend/gcp/run.go":           {"LegacyJobName"},
		"internal/cli/doctor.go":                {"LegacyServiceAccountID"},
		"internal/cli/doctor_brokering.go":      {"LegacyJobName", "LegacyServiceAccountID"},
		"internal/cli/doctor_secret_readers.go": {"LegacyServiceAccountID", "LegacyProjectServiceAccountID"},
		"internal/cli/history.go":               {"LegacyJobName"},
		"internal/cli/project_job.go":           {"LegacyProjectJobName"},
		"internal/cli/project_status.go":        {"LegacyServiceAccountID"},
		"internal/cli/tell.go":                  {"LegacyProjectServiceAccountID"},
		"internal/credsvc/review.go":            {"LegacyProjectJobName", "LegacyProjectServiceAccountID"},
		"internal/credsvc/server.go":            {"LegacyProjectServiceAccountID", "LegacyServiceAccountID"},
		"internal/infra/projectjobs.go":         {"LegacyProjectJobName", "LegacyProjectServiceAccountID"},
		"internal/infra/spec.go":                {"LegacyJobName", "LegacyServiceAccountID"},
		"internal/infra/tfvars.go":              {"LegacyProjectJobName"},
		"internal/runner/projectjob.go":         {"LegacyJobName", "LegacyProjectJobName"},
	}
)

// nameCalls is every call of one of the names isName accepts in one parsed file:
// gcp.<name> wherever it appears (a call, a function value, a composite literal
// field), and the bare <name> only inside this package, where the qualifier
// would be a self-reference. A string literal that spells the name, and a
// comment, are not calls and are not counted.
func nameCalls(f *ast.File, isName func(string) bool) []string {
	inThisPackage := f.Name != nil && f.Name.Name == "gcp"
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch e := n.(type) {
		case *ast.SelectorExpr:
			id, ok := e.X.(*ast.Ident)
			if ok && id.Name == "gcp" && isName(e.Sel.Name) {
				out = append(out, "gcp."+e.Sel.Name)
			}
		case *ast.Ident:
			if inThisPackage && isName(e.Name) && callsIt(f, e) {
				out = append(out, e.Name)
			}
		}
		return true
	})
	return out
}

func isOldJobName(name string) bool {
	return contains(oldJobNames, name)
}

func isLegacyName(name string) bool {
	return contains(legacyNames, name)
}

func contains(names []string, name string) bool {
	for _, n := range names {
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

// censusGoFiles parses every non-test .go file under the repository root and
// hands it to visit with its slash-separated path relative to that root. A test
// names the old names on purpose (a fixture, or this census), so only the code
// that ships is the subject.
func censusGoFiles(t *testing.T, visit func(rel string, file *ast.File)) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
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
		file, err := parser.ParseFile(fset, path, body, 0)
		if err != nil {
			return err
		}
		visit(filepath.ToSlash(rel), file)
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
}

func TestNoOldJobNames(t *testing.T) {
	found := map[string]map[string]bool{}
	censusGoFiles(t, func(rel string, file *ast.File) {
		if oldJobNameOwners[rel] {
			return
		}
		for _, name := range nameCalls(file, isOldJobName) {
			if found[name] == nil {
				found[name] = map[string]bool{}
			}
			found[name][rel] = true
		}
	})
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

func TestNoLegacyNameCallersGrow(t *testing.T) {
	defined := false
	var offences []string
	censusGoFiles(t, func(rel string, file *ast.File) {
		if rel == "internal/backend/gcp/legacy_names.go" {
			defined = true
		}
		allowed := map[string]bool{}
		for _, name := range legacyNameCallers[rel] {
			allowed[name] = true
		}
		for _, call := range nameCalls(file, isLegacyName) {
			name := strings.TrimPrefix(call, "gcp.")
			if !allowed[name] {
				offences = append(offences, rel+" calls "+name)
			}
		}
	})
	// The pin guards the copies, and the copies live in that one file: without
	// it there is nothing left to call, so this check goes rather than passes.
	if !defined {
		t.Fatalf("internal/backend/gcp/legacy_names.go is gone, so this pin guards nothing: the file and the check go together, delete this test with it")
	}
	if len(offences) == 0 {
		return
	}
	sort.Strings(offences)
	t.Fatalf("a Legacy* copy of an old job name has a caller J5d-b1 did not pin (job-model J5d-b: the copies exist only for the callers that must still name a job or an account an installation deployed before the profile-job switch). A new caller is not a rename: it keeps an old name alive past J5d-b2's deletion. Move the caller to the profile job's name (gcp.ProfileJobName) and the one shared account (identitywire.ProfileJobAccountID), or pin it in legacyNameCallers with the plan task that takes it away:\n  %s",
		strings.Join(offences, "\n  "))
}
