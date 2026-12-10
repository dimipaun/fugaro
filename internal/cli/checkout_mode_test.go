package cli

//fugaro:labels unplaced

// TestNothingReadsCheckout is CF2c's guard (docs/ground-rules,
// implementation-plan.md): the `checkout` key retires (D3440), so no code
// outside internal/config reads a workflow's checkout mode. Every reader
// outside that package is gone, and this census keeps a new one from appearing:
// it fails while any non-test file outside internal/config names a mode
// constant or reads the `.Checkout` field of a workflow.
//
// `config.CheckoutBaked` is deliberately not named: it is the one value that
// stays, so a file that names it — the settings registry's default — is not a
// reader of the mode. `localcfg.Checkout` and `initflow.Checkout` are different
// types entirely (a checkout directory and a converge stage), and the
// `in.Checkout` receiver is localcfg.SelectInput's own checkout field; those
// selects are skipped by name. A read of the mode through a receiver named `in`
// is still caught below, because it names a mode constant, which this test
// forbids wherever it appears outside internal/config.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

func TestNothingReadsCheckout(t *testing.T) {
	root := consoleBoundaryRoot(t)
	files := consoleBoundaryGoFiles(t, root)
	fset := token.NewFileSet()
	var offences []string
	for _, rel := range files {
		if strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, "internal/config/") {
			continue
		}
		src := readDoc(t, rel)
		f, err := parser.ParseFile(fset, rel, src, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", rel, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			base, _ := sel.X.(*ast.Ident)
			if base != nil && base.Name == "config" &&
				(sel.Sel.Name == "CheckoutClone" || sel.Sel.Name == "CheckoutShared") {
				offences = append(offences, fmt.Sprintf("%s:%d names config.%s", rel, fset.Position(sel.Pos()).Line, sel.Sel.Name))
				return true
			}
			if sel.Sel.Name != "Checkout" {
				return true
			}
			if base != nil {
				switch base.Name {
				case "localcfg", "initflow", "in":
					return true
				}
			}
			offences = append(offences, fmt.Sprintf("%s:%d reads .Checkout", rel, fset.Position(sel.Pos()).Line))
			return true
		})
	}
	slices.Sort(offences)
	if len(offences) > 0 {
		t.Fatalf("the checkout key retires (CF2c, D3440) and no code outside internal/config reads it; these do:\n  %s", strings.Join(offences, "\n  "))
	}
}
