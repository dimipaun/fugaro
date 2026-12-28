package cli

//fugaro:labels doctor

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

// doctorCensusFiles are the files in this package that build a doctorCheck; the
// census reads every non-test file of the package for constants, and only these
// for the IDs they emit.
func doctorCensusFiles(t *testing.T) (all, emitting []string) {
	t.Helper()
	all, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		if strings.HasPrefix(f, "doctor") || f == "breaker_notice.go" || f == "claude_gate.go" ||
			f == "project_status.go" || f == "tempxdg.go" {
			emitting = append(emitting, f)
		}
	}
	var src []string
	for _, f := range all {
		if !strings.HasSuffix(f, "_test.go") {
			src = append(src, f)
		}
	}
	return src, emitting
}

// doctorFmtIDPrefixes are the IDs doctor builds with fmt or a concatenation:
// each is a prefix, and each needs a short by prefix. A new one the census
// finds and this list lacks fails the census.
var doctorFmtIDPrefixes = []string{
	"bitbucket-token-valid--",
	"catalog-needs-",
	"catalog-secret-",
	"github-app-ladder:",
	"github-app-optional:",
	"github-app-permissions-",
	"github-app:",
	"image-catalog-",
	"image-config-",
	"image-env-",
	"job-token-grant-",
	"plugin-settings-",
	"runs-bucket-iam-",
	"shared-image-missing-",
	"timeout-",
	"token-signers-",
}

// doctorCensus resolves every ID a doctorCheck or preflight.Check is built
// with, by a syntax-tree pass: string literals, package constants, a local
// `id` and its call sites, and the literal head of a Sprintf or a
// concatenation. It returns whole IDs, prefixes, and the places it could not
// resolve.
func doctorCensus(t *testing.T) (ids, prefixes map[string]bool, unresolved []string) {
	t.Helper()
	src, emitting := doctorCensusFiles(t)
	fset := token.NewFileSet()
	consts := map[string]string{}
	parsed := map[string]*ast.File{}
	for _, f := range src {
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed[f] = af
		for _, d := range af.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, sp := range gd.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, n := range vs.Names {
					if i < len(vs.Values) {
						if s, ok := stringLit(vs.Values[i]); ok {
							consts[n.Name] = s
						}
					}
				}
			}
		}
	}
	for _, d := range []string{"../preflight"} {
		files, _ := filepath.Glob(filepath.Join(d, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(fset, f, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			parsed[f] = af
			emitting = append(emitting, f)
		}
	}
	ids, prefixes = map[string]bool{}, map[string]bool{}
	sort.Strings(emitting)
	for _, f := range emitting {
		af := parsed[f]
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				cl, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				for _, lit := range checkLiterals(cl) {
					for _, el := range lit.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						if k, ok := kv.Key.(*ast.Ident); !ok || k.Name != "ID" {
							continue
						}
						got := resolveID(kv.Value, fd, consts, parsed, map[string]bool{})
						if len(got) == 0 {
							unresolved = append(unresolved, f+":"+fd.Name.Name)
						}
						for _, g := range got {
							switch {
							case g.passthrough:
							case g.prefix:
								prefixes[g.s] = true
							default:
								ids[g.s] = true
							}
						}
					}
				}
				return true
			})
		}
	}
	return ids, prefixes, unresolved
}

// checkLiterals are the doctorCheck and preflight.Check literals a composite
// literal is or holds: its own, or the elided elements of a slice of them.
func checkLiterals(cl *ast.CompositeLit) []*ast.CompositeLit {
	isCheck := func(e ast.Expr) bool {
		switch v := e.(type) {
		case *ast.Ident:
			return v.Name == "doctorCheck" || v.Name == "Check"
		case *ast.SelectorExpr:
			x, ok := v.X.(*ast.Ident)
			return ok && x.Name == "preflight" && v.Sel.Name == "Check"
		}
		return false
	}
	if isCheck(cl.Type) {
		return []*ast.CompositeLit{cl}
	}
	var out []*ast.CompositeLit
	if at, ok := cl.Type.(*ast.ArrayType); ok && isCheck(at.Elt) {
		for _, el := range cl.Elts {
			if lit, ok := el.(*ast.CompositeLit); ok && lit.Type == nil {
				out = append(out, lit)
			}
		}
	}
	return out
}

type censusID struct {
	s           string
	prefix      bool
	passthrough bool
}

func stringLit(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	return s, err == nil
}

func resolveID(e ast.Expr, fd *ast.FuncDecl, consts map[string]string, parsed map[string]*ast.File, seen map[string]bool) []censusID {
	if s, ok := stringLit(e); ok {
		return []censusID{{s: s}}
	}
	switch v := e.(type) {
	case *ast.Ident:
		if s, ok := consts[v.Name]; ok && !localDeclared(fd, v.Name) {
			return []censusID{{s: s}}
		}
		return resolveLocal(v.Name, fd, consts, parsed, seen)
	case *ast.SelectorExpr:
		// A copy of another check's ID (c.ID, row.ID) adds none.
		if v.Sel.Name == "ID" {
			return []censusID{{passthrough: true}}
		}
		// c.id over a table of anonymous structs: the first field of each row.
		if v.Sel.Name == "id" {
			var out []censusID
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				tbl, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				for _, el := range tbl.Elts {
					if row, ok := el.(*ast.CompositeLit); ok && row.Type == nil && len(row.Elts) > 0 {
						out = append(out, resolveID(row.Elts[0], fd, consts, parsed, seen)...)
					}
				}
				return true
			})
			return out
		}
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return nil
		}
		x := resolveID(v.X, fd, consts, parsed, seen)
		if y, ok := stringLit(v.Y); ok {
			for i := range x {
				if !x[i].prefix {
					x[i].s += y
				}
			}
			return x
		}
		for i := range x {
			x[i].prefix = true
		}
		return x
	case *ast.CallExpr:
		if sel, ok := v.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Sprintf" && len(v.Args) > 0 {
			if f, ok := stringLit(v.Args[0]); ok {
				if i := strings.Index(f, "%"); i > 0 {
					f = f[:i]
				}
				return []censusID{{s: f, prefix: true}}
			}
		}
		if id, ok := v.Fun.(*ast.Ident); ok {
			return funcReturnIDs(id.Name, consts, parsed, seen)
		}
	}
	return nil
}

// funcReturnIDs resolves a helper that builds an ID (bitbucketTokenCheckID)
// from what it returns.
func funcReturnIDs(name string, consts map[string]string, parsed map[string]*ast.File, seen map[string]bool) []censusID {
	var out []censusID
	for _, af := range parsed {
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name.Name != name {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if r, ok := n.(*ast.ReturnStmt); ok && len(r.Results) == 1 {
					out = append(out, resolveID(r.Results[0], fd, consts, parsed, seen)...)
				}
				return true
			})
		}
	}
	return out
}

func localDeclared(fd *ast.FuncDecl, name string) bool {
	found := false
	ast.Inspect(fd, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.AssignStmt:
			for _, l := range v.Lhs {
				if id, ok := l.(*ast.Ident); ok && id.Name == name && v.Tok == token.DEFINE {
					found = true
				}
			}
		case *ast.ValueSpec:
			for _, id := range v.Names {
				if id.Name == name {
					found = true
				}
			}
		case *ast.Field:
			for _, id := range v.Names {
				if id.Name == name {
					found = true
				}
			}
		}
		return true
	})
	return found
}

// resolveLocal finds what a local name holds in its function: every string it
// is assigned or declared with, and, for a parameter, what each call site in
// the package passes.
func resolveLocal(name string, fd *ast.FuncDecl, consts map[string]string, parsed map[string]*ast.File, seen map[string]bool) []censusID {
	var out []censusID
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.AssignStmt:
			for i, l := range v.Lhs {
				if id, ok := l.(*ast.Ident); ok && id.Name == name && i < len(v.Rhs) {
					out = append(out, resolveID(v.Rhs[i], fd, consts, parsed, seen)...)
				}
			}
		case *ast.ValueSpec:
			for i, id := range v.Names {
				if id.Name == name && i < len(v.Values) {
					out = append(out, resolveID(v.Values[i], fd, consts, parsed, seen)...)
				}
			}
		}
		return true
	})
	if len(out) > 0 {
		return out
	}
	if out := closureParamIDs(name, fd, consts, parsed, seen); len(out) > 0 {
		return out
	}
	idx := -1
	for _, p := range fd.Type.Params.List {
		for _, n := range p.Names {
			idx++
			if n.Name == name {
				return callSiteIDs(fd.Name.Name, idx, consts, parsed, seen)
			}
		}
	}
	return nil
}

func callSiteIDs(fn string, idx int, consts map[string]string, parsed map[string]*ast.File, seen map[string]bool) []censusID {
	key := fn + "#" + strconv.Itoa(idx)
	if seen[key] {
		return nil
	}
	seen[key] = true
	var out []censusID
	for _, af := range parsed {
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				ce, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if id, ok := ce.Fun.(*ast.Ident); ok && id.Name == fn && idx < len(ce.Args) {
					out = append(out, resolveID(ce.Args[idx], fd, consts, parsed, seen)...)
				}
				return true
			})
		}
	}
	return out
}

func TestEveryDoctorFindingHasAShort(t *testing.T) {
	ids, prefixes, unresolved := doctorCensus(t)
	if len(ids) < 100 {
		t.Fatalf("the census found only %d IDs: it has stopped reading the source", len(ids))
	}
	for _, u := range unresolved {
		t.Errorf("the census cannot resolve an ID built in %s: name it as a literal, a constant or a declared prefix", u)
	}
	declared := map[string]bool{}
	for _, p := range doctorFmtIDPrefixes {
		declared[p] = true
	}
	var missing []string
	for id := range ids {
		if id == "spend-drift" {
			if _, ok := doctorShortFor(id); ok {
				t.Errorf("spend-drift must have no short (its line names the model)")
			}
			continue
		}
		if _, ok := doctorShortFor(id); !ok {
			missing = append(missing, id)
		}
	}
	for p := range declared {
		if !prefixes[p] {
			t.Errorf("doctorFmtIDPrefixes declares %q, which no check is built from any more", p)
		}
	}
	for p := range prefixes {
		if !declared[p] {
			t.Errorf("the census found an ID built from the prefix %q that doctorFmtIDPrefixes does not declare", p)
		}
		if _, ok := doctorShortFor(p + "x"); !ok {
			missing = append(missing, p+"*")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("%d findings have no short:\n%s", len(missing), strings.Join(missing, "\n"))
	}
}

// doctorShortEntries lists every short with a name for the failure message.
func doctorShortEntries() map[string]doctorShort {
	out := map[string]doctorShort{}
	for id, s := range doctorShorts {
		out[id] = s
	}
	for _, p := range doctorShortsByPrefix {
		out[p.prefix+"*"] = p.short
	}
	return out
}

func TestDoctorShortsAreLaconic(t *testing.T) {
	for id, s := range doctorShortEntries() {
		if s.problem == "" {
			if strings.HasPrefix(id, "image-config") {
				t.Errorf("%s: no title", id)
			}
			continue
		}
		if n := len([]rune(s.problem)); n > 100 {
			t.Errorf("%s: the title is %d characters, over 100: %q", id, n, s.problem)
		}
		if s.fix != "" {
			if n := len([]rune(s.fix)); n > 140 {
				t.Errorf("%s: the fix is %d characters, over 140: %q", id, n, s.fix)
			}
		}
	}
}

var doctorInternalName = regexp.MustCompile(`\bD\d{3,4}\b|\bCheck \d+|§|docs/|\bspec\b|\bSA\d|\bB\d\.\d`)

func TestDoctorShortsNameNoInternals(t *testing.T) {
	for id, s := range doctorShortEntries() {
		for _, text := range []string{s.problem, s.fix} {
			if m := doctorInternalName.FindString(text); m != "" {
				t.Errorf("%s: %q names the internal %q", id, text, m)
			}
		}
	}
}

// shortFixCommands counts the doctorCommandSpan commands in a fix.
var doctorCommandSpan = regexp.MustCompile("`[^`]*`")

func TestDoctorShortsHaveOneCommand(t *testing.T) {
	for id, s := range doctorShortEntries() {
		if n := len(doctorCommandSpan.FindAllString(s.fix, -1)); n > 1 {
			t.Errorf("%s: the fix names %d commands: %q", id, n, s.fix)
		}
		if strings.Contains(s.fix, "--delete") {
			t.Errorf("%s: a short keyed by the ID must not ship a deletion: %q", id, s.fix)
		}
		if strings.Contains(s.fix, " then ") || strings.Contains(s.fix, " && ") {
			t.Errorf("%s: the fix is a sequence: %q", id, s.fix)
		}
	}
	for id, f := range doctorUpdateFixes {
		if n := len(doctorCommandSpan.FindAllString(f, -1)); n > 1 && id != "cli-version" && id != "cli-below-required" {
			t.Errorf("%s: the update fix names %d commands: %q", id, n, f)
		}
	}
}

func TestDoctorProjectUpdateIDsHaveAManualCommand(t *testing.T) {
	if len(doctorProjectUpdateIDs) == 0 {
		t.Fatal("doctorProjectUpdateIDs is empty")
	}
	for _, id := range doctorProjectUpdateIDs {
		s, ok := doctorShortFor(id)
		// policy-rules-skew carries its command (fixCommand): its project is
		// the check's to know, and TestDoctorUpdateDidNotFixThis pins it.
		if !ok || s.fix == "" && !doctorOwnCommand(id) && id != "policy-rules-skew" {
			t.Errorf("%s: a project-wide update finding needs a manual command, in its short's fix or carried by the check", id)
		}
		if doctorHasPrefix(id, doctorUpdatePrefixes) == false {
			t.Errorf("%s: not an update-class ID", id)
		}
	}
	for _, id := range []string{"plugin-install", "orchestrator-unit", "base-image", "image-config-", "cli-version", "cli-below-required"} {
		for _, p := range doctorProjectUpdateIDs {
			if p == id {
				t.Errorf("%s is machine-local or rebuilt nightly, never project-wide", id)
			}
		}
	}
}

// closureParamIDs resolves a parameter of a function literal that the function
// binds to a name (skip := func(id, ...)): what each call of that name passes.
func closureParamIDs(name string, fd *ast.FuncDecl, consts map[string]string, parsed map[string]*ast.File, seen map[string]bool) []censusID {
	var out []censusID
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		fl, ok := as.Rhs[0].(*ast.FuncLit)
		bound, ok2 := as.Lhs[0].(*ast.Ident)
		if !ok || !ok2 {
			return true
		}
		idx := -1
		for _, p := range fl.Type.Params.List {
			for _, pn := range p.Names {
				idx++
				if pn.Name != name {
					continue
				}
				ast.Inspect(fd.Body, func(m ast.Node) bool {
					if ce, ok := m.(*ast.CallExpr); ok {
						if f, ok := ce.Fun.(*ast.Ident); ok && f.Name == bound.Name && idx < len(ce.Args) {
							out = append(out, resolveID(ce.Args[idx], fd, consts, parsed, seen)...)
						}
					}
					return true
				})
			}
		}
		return true
	})
	return out
}
