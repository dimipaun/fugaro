package cli

//fugaro:labels init,update

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// setupIAMLines are the two lines a setup's converge prints about a privileged
// IAM write, each by the prefix it prints: the managed state bucket's bind and
// the credentials service's issuer_minter grant.
var setupIAMLines = []string{
	"set up the managed state bucket",
	"The token signer lacks the issuer_minter grant",
}

// TestSetupKeepsItsTwoIAMLinesOnTheScreen pins both halves of the screen gate
// for each line: the writer is the run's own (r.w, where the gate runs), and the
// text carries a keyword screenKeeps keeps. #6674 moved a neighbouring line to
// stageDetail(), which no test failed on, so a source scan is what says these
// two stay on the screen (G1).
func TestSetupKeepsItsTwoIAMLinesOnTheScreen(t *testing.T) {
	files, _ := filepath.Glob("init*.go")
	fset := token.NewFileSet()
	found := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || (fn.Sel.Name != "Fprintln" && fn.Sel.Name != "Fprintf" && fn.Sel.Name != "Fprint") || len(c.Args) < 2 {
				return true
			}
			bl, ok := c.Args[1].(*ast.BasicLit)
			if !ok || bl.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(bl.Value)
			if err != nil {
				return true
			}
			for _, p := range setupIAMLines {
				if !strings.HasPrefix(s, p) {
					continue
				}
				found[p] = true
				if !runWriterExpr(c.Args[0]) {
					t.Errorf("%s (%s) is not written to the run's own writer: the screen/log gate never sees it", p, f)
				}
				if !screenLine(s) {
					t.Errorf("%s is log-only: no keyword in screenKeeps keeps it", p)
				}
			}
			return true
		})
	}
	for _, p := range setupIAMLines {
		if !found[p] {
			t.Errorf("the setup path prints no line starting %q", p)
		}
	}
}

// runWriterExpr is whether e is the run's own writer — r.w, or r.screen(), which
// is r.w with its lines kept — the one the screen/log gate runs on.
func runWriterExpr(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.SelectorExpr:
		return v.Sel.Name == "w"
	case *ast.CallExpr:
		s, ok := v.Fun.(*ast.SelectorExpr)
		return ok && s.Sel.Name == "screen"
	}
	return false
}
