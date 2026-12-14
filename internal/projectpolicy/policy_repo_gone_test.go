package projectpolicy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestPolicyRepoGone: the per-repository admission type has no declaration left,
// so no reader in this package can decode a config/policy/repos child (T14).
func TestPolicyRepoGone(t *testing.T) {
	fset := token.NewFileSet()
	gone := map[string]bool{"RepoPolicy": true, "RepoCredentials": true, "DecodeRepo": true}
	files, err := parser.ParseDir(fset, ".", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range files {
		for name, f := range p.Files {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Recv == nil && gone[d.Name.Name] {
						t.Errorf("%s still declares %s", name, d.Name.Name)
					}
				case *ast.GenDecl:
					for _, s := range d.Specs {
						if ts, ok := s.(*ast.TypeSpec); ok && gone[ts.Name.Name] {
							t.Errorf("%s still declares %s", name, ts.Name.Name)
						}
					}
				}
			}
		}
	}
}
