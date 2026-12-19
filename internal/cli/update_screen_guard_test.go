package cli

//fugaro:labels update

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// consentWords mark a line that asks something of a person or reports a change
// to who may do what, to money, or to a file they own.
var consentWords = regexp.MustCompile(`(?i)refus|grant|access|admin|operator|destroy|delet|retire|revoke|widen|loosen|billable|cannot|could not|needs|owed|not live|blocked|pending|git diff|admission|admits|removed .* from fugaro\.yaml`)

// screenGuardAllowed are lines the update path prints that match a consent word
// and no screen keyword, each reviewed as informational. It may only shrink: a
// new line must name its cause for the screen instead of joining the list.
var screenGuardAllowed = []string{}

// TestUpdatePathConsentLinesReachTheScreen scans the strings the update path
// writes to the run's own writer and fails on one that names a consent word and
// would be log-only, so a new such line cannot be hidden silently (G1).
func TestUpdatePathConsentLinesReachTheScreen(t *testing.T) {
	var files []string
	for _, pat := range []string{"init*.go", "update*.go", "budget_stops.go"} {
		m, _ := filepath.Glob(pat)
		files = append(files, m...)
	}
	fset := token.NewFileSet()
	var parsed []*ast.File
	consts := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, af)
		for _, d := range af.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
				for _, sp := range gd.Specs {
					vs := sp.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							if bl, ok := vs.Values[i].(*ast.BasicLit); ok && bl.Kind == token.STRING {
								consts[n.Name], _ = strconv.Unquote(bl.Value)
							}
						}
					}
				}
			}
		}
	}
	lit := func(e ast.Expr) (string, bool) {
		switch v := e.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				s, err := strconv.Unquote(v.Value)
				return s, err == nil
			}
		case *ast.Ident:
			s, ok := consts[v.Name]
			return s, ok
		}
		return "", false
	}
	isRunWriter := func(e ast.Expr) bool {
		switch v := e.(type) {
		case *ast.SelectorExpr:
			return v.Sel.Name == "w"
		case *ast.Ident:
			return v.Name == "w"
		}
		return false
	}
	seen := map[string]bool{}
	for _, af := range parsed {
		ast.Inspect(af, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var args []ast.Expr
			switch fn := c.Fun.(type) {
			case *ast.SelectorExpr:
				switch fn.Sel.Name {
				case "Fprintf", "Fprintln", "Fprint":
					if len(c.Args) > 1 && isRunWriter(c.Args[0]) {
						args = c.Args[1:]
					}
				case "note":
					args = c.Args
				}
			}
			for _, a := range args {
				s, ok := lit(a)
				if !ok || len(s) < 20 {
					continue
				}
				line := strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
				if consentWords.MatchString(line) && !screenLine(line) && !seen[line] {
					seen[line] = true
				}
			}
			return true
		})
	}
	var bad []string
	for l := range seen {
		allowed := false
		for _, a := range screenGuardAllowed {
			if strings.HasPrefix(l, a) {
				allowed = true
			}
		}
		if !allowed {
			bad = append(bad, l)
		}
	}
	sort.Strings(bad)
	for _, l := range bad {
		t.Errorf("a line the update screen would hide names a consent word: %.150q", l)
	}
}
