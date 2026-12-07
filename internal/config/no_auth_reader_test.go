package config

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// no_auth_reader_test.go is plan task RA27 of docs/retire-agent-auth: the
// guard that no non-test file outside this package reads `Agent.Auth` any more
// (R1, D3762, D3764).
//
// Every reader of the retired key collapsed to its `vertex` arm (RA3–RA14,
// RA17, RA19), and the shared helpers that still took an auth went with this
// task. What is left of the key is the field itself, read only by this package,
// and the exec hold (R8, D3764): `modelAuth` and `servedAuth` in internal/runner
// answer a local `fugaro exec` run's raw value and a cloud run's vertex arm, and
// neither reads the field to do it.
//
// The sweep is over the syntax and not over types, exactly as this package's
// retired-key guard (retired_readers_guard_test.go) is: a read of the field
// written under another name is not seen, and what it holds is that no such read
// is written anywhere outside this package.
func TestNoReaderOfTheAuthOutsideConfig(t *testing.T) {
	const root = "../.."
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules":
				return fs.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+"/"))
		if rel == "internal/config" || strings.HasPrefix(rel, "internal/config/") {
			return nil
		}
		file, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Fatalf("%s: %v", rel, perr)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, isSel := n.(*ast.SelectorExpr)
			if !isSel || sel.Sel.Name != "Auth" || !isAgentConfig(fset, sel.X) {
				return true
			}
			t.Errorf("%s:%d reads Agent.Auth: %s\n"+
				"every reader collapsed to its vertex arm and the field is read only inside internal/config "+
				"(RA27, R1); the exec hold answers from the run's raw value instead (R8, D3764)",
				rel, fset.Position(n.Pos()).Line, exprText(fset, sel))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// isAgentConfig reports whether a selector's receiver is an agent configuration
// — the struct whose Auth field is the retired key — rather than some other
// type's `Auth`: `cfg.Agent`, `c.in.Cfg.Agent`, `r.cfg.Agent`, and the local `ag`
// a reader holds the block under.
func isAgentConfig(fset *token.FileSet, x ast.Expr) bool {
	recv := exprText(fset, x)
	return recv == "ag" || recv == "agent" || strings.HasSuffix(recv, "Agent")
}
