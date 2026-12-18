package credsvc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"testing"
)

// TestNoDecisionTagInServiceSentences: a refusal a person reads names the fix,
// not the spec's requirement number. identity_ticket.go is left out; its own
// test asserts the same.
func TestNoDecisionTagInServiceSentences(t *testing.T) {
	tag := regexp.MustCompile(`\(R[0-9]+`)
	for _, f := range []string{
		"personalpool_route.go", "personal_workspace.go", "workspace.go", "../creds/errors.go",
	} {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if s, err := strconv.Unquote(lit.Value); err == nil && tag.MatchString(s) {
				t.Errorf("%s: sentence carries a decision tag: %q", f, s)
			}
			return true
		})
	}
}
