package config

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// servingPath is what serves one model call: the credentials service that
// answers a call with a credential and a model (internal/credsvc), the in-job
// proxy that carries the call out (internal/gateway), and the helpers the walk
// between them is made of -- the table's resolver, the pool's rotation rule,
// the slip's chain and the provider spelling.
//
// It is not every reader of the retired keys, and it is not meant to be. The
// migration (internal/routing, MG1) reads them on purpose, and the runner reads
// them for the run it drives -- its own access resolve and its pool choice
// included, which CM8 and CM4 replace; neither of those SERVES a call, which
// here is the credentials service's act of answering one with a credential and
// a model. What this guard holds is the rule release 1 is: what serves a call
// no longer chooses its credential by `agent.auth` or by a craft's or a grade's
// access -- the project's routing table and its pools do (R3, D3171).
//
// A directory is swept whole, so a reader added in a file beside the walk is
// caught; a file is named one by one, so the sweep does not have to swallow the
// package that file sits in (internal/routing's migrate.go is the example).
var servingPath = []string{
	"internal/credsvc",
	"internal/gateway",
	"internal/routing/resolve.go",
	"internal/creds/poolrule.go",
	"internal/creds/slip_chain.go",
	"internal/pricing/canonical.go",
}

// releaseOneBridge is the reader the release-1 bridge itself keeps, and why
// (contract-table.md's "The release-1 bridge", D3196, R25): the one seam X4
// removes. It is empty because the bridge answers routing.Source values from a
// repository's old access record, which reads neither of the retired keys --
// the record holds them already resolved. A reader that has a real reason to be
// here goes in with its line and its reason, and the line is asserted present
// below so a permission cannot rot into one for a line that is gone.
var releaseOneBridge = []struct {
	file, anchor, why string
}{}

// retiredKeyReaders is one retired key, the spelling of its reader in Go, and
// what the key's retirement means. The keys are named so that the guard fails
// when one of them stops being retired: a sweep over a key nothing retires any
// more is a guard holding a rule that is gone.
var retiredKeyReaders = []struct {
	key, goReader, why string
}{
	{
		key:      "agent.auth",
		goReader: "a read of Agent.Auth",
		why:      "the run's model calls are authenticated by the source the project's routing table names (whyRetiredAuth)",
	},
	{
		key:      "agent.crafts.coder.access",
		goReader: "a read of Agent.Crafts...Access",
		why:      "a craft's calls go out on the table's source for the model the craft runs (whyRetiredCraftAccess)",
	},
	{
		key:      "model_grades.strong.access",
		goReader: "a read of Agent.ModelGrades...Access",
		why:      "a grade's source is the project's own, named by the table (whyRetiredGradeAccess)",
	},
}

// TestNoReaderOfTheRetiredKeys is the guard on the serving path's half of the
// migration's promise (R3, D3171, F46): once `fugaro update` has written the
// project's routing table, a call is served by it and by its pools, and nothing
// that serves a call reads the run's `agent.auth`, a craft's access or a
// grade's access again.
//
// A reader is a selector of the run's own configuration -- `Agent.Auth`,
// `Agent.Crafts....Access`, `Agent.ModelGrades....Access` -- or a call to
// craft.LegacyAccess, which is the retired vocabulary read as a whole. The
// sweep is over the syntax and not over types, so a value passed under another
// name is not seen; what it holds is that no reader is written in the serving
// path's own files, which is where release 1's proof lives (TestChainEndToEnd
// launches through them).
//
// The published PROJECT layer's crafts block is deliberately not a match: a
// project may still name a craft's access (its row is retired InRepo alone,
// Scopes), and the project's own offering is read from it (internal/credsvc's
// poolOffering). What is retired is a REPOSITORY's file choosing its credential,
// which is what the run's own config carries.
func TestNoReaderOfTheRetiredKeys(t *testing.T) {
	retired := map[string]bool{}
	for _, row := range Scopes {
		if row.Retired != 0 {
			retired[row.Key] = true
		}
	}
	for _, r := range retiredKeyReaders {
		if !retired[r.key] {
			t.Errorf("%s no longer names a retired key (%s): this guard holds a rule that is gone -- "+
				"drop the reader from retiredKeyReaders, or the retirement from the scope table, in the same change",
				r.key, r.why)
		}
	}

	const root = "../.."
	seen := map[string]bool{}
	allowed := func(file, line string) bool {
		for _, e := range releaseOneBridge {
			if e.file == file && strings.Contains(line, e.anchor) {
				seen[e.file+" "+e.anchor] = true
				return true
			}
		}
		return false
	}

	fset := token.NewFileSet()
	for _, entry := range servingPath {
		files, err := servingFiles(filepath.Join(root, entry))
		if err != nil {
			t.Fatalf("%s: %v", entry, err)
		}
		for _, path := range files {
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			rel := strings.TrimPrefix(filepath.ToSlash(path), root+"/")
			lines := readLines(t, path)
			ast.Inspect(file, func(n ast.Node) bool {
				key, reader, ok := retiredReader(fset, n)
				if !ok {
					return true
				}
				line := ""
				at := fset.Position(n.Pos()).Line
				if at > 0 && at <= len(lines) {
					line = lines[at-1]
				}
				if allowed(rel, line) {
					return true
				}
				t.Errorf("%s:%d serves a call by %s (%s): %s\n"+
					"the serving path is the project's routing table and its pools (R3, D3171), and %s. "+
					"If the line really is the release-1 bridge, add it to releaseOneBridge with its reason",
					rel, at, reader, key, whyRetired(key), reader)
				return true
			})
		}
	}

	for _, e := range releaseOneBridge {
		if !seen[e.file+" "+e.anchor] {
			t.Errorf("releaseOneBridge allows %s to carry %q, and it does not (%s): "+
				"a permission for a line that is gone hides the next reader added to that file", e.file, e.anchor, e.why)
		}
	}
}

// whyRetired is a key's own sentence, so a failure says what the reader should
// have done instead of the key.
func whyRetired(key string) string {
	for _, r := range retiredKeyReaders {
		if r.key == key {
			return r.why
		}
	}
	return "the retired vocabulary is read as a whole (craft.LegacyAccess), and the table is what replaced it"
}

// retiredReader answers whether a node reads a retired key of the run's
// configuration, and names the key and the reader for the failure.
func retiredReader(fset *token.FileSet, n ast.Node) (key, reader string, ok bool) {
	if call, isCall := n.(*ast.CallExpr); isCall {
		switch f := call.Fun.(type) {
		case *ast.Ident:
			if f.Name == "LegacyAccess" {
				return "craft.LegacyAccess", "craft.LegacyAccess", true
			}
		case *ast.SelectorExpr:
			if f.Sel.Name == "LegacyAccess" {
				return "craft.LegacyAccess", exprText(fset, f), true
			}
		}
		return "", "", false
	}
	sel, isSel := n.(*ast.SelectorExpr)
	if !isSel || (sel.Sel.Name != "Auth" && sel.Sel.Name != "Access") {
		return "", "", false
	}
	// The run's own configuration is the only thing this guard reads a retired
	// key off: the project's published node is read under its own names
	// (projectpolicy.Policy), and the migration reads a type of its own (Repo).
	recv := exprText(fset, sel.X)
	if !strings.Contains(recv, "Agent") {
		return "", "", false
	}
	switch sel.Sel.Name {
	case "Auth":
		return "agent.auth", recv + ".Auth", true
	default:
		if strings.Contains(recv, "Grade") {
			return "model_grades.<grade>.access", recv + ".Access", true
		}
		return "agent.crafts.<craft>.access", recv + ".Access", true
	}
}

func exprText(fset *token.FileSet, e ast.Expr) string {
	var b strings.Builder
	if err := printer.Fprint(&b, fset, e); err != nil {
		return ""
	}
	return b.String()
}

// servingFiles is the .go files of one entry of the serving path: every file of
// a directory, and the file itself where one is named.
func servingFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	var out []string
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Ext(p) != ".go" || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		out = append(out, p)
		return nil
	})
	return out, err
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(data), "\n")
}
