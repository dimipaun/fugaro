package cli

//fugaro:labels secrets,initsecrets

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStarRendererWrap(t *testing.T) {
	const prompt = "Paste: " // 7 columns
	g := func(w, h int) starGeom { return starGeom{w, h, prompt} }
	for _, c := range []struct {
		name          string
		g             starGeom
		before, after int
		want          string
	}{
		{"no change", g(20, 24), 3, 3, ""},
		{"inside the row", g(20, 24), 0, 5, "*****"},
		{"a star in the last column ends the row", g(20, 24), 0, 13, strings.Repeat("*", 13) + "\r\n"},
		{"across the wrap", g(20, 24), 12, 15, "*\r\n**"},
		{"erase inside the row, by column, never by backspace", g(20, 24), 5, 4, "\x1b[12G\x1b[K"},
		{"erase back over the row", g(20, 24), 13, 12, "\x1b[1A\x1b[20G\x1b[J"},
		{"Ctrl-U from two rows down", g(20, 24), 33, 0, "\x1b[2A\x1b[8G\x1b[J"},
		{"unknown width starts a fresh line", g(0, 0), 3, 2, "\r\nPaste: **"},
		{"a star above the top starts a fresh line", g(20, 2), 33, 0, "\r\nPaste: "},
		{"a fresh line keeps the stars that remain", g(20, 2), 33, 2, "\r\nPaste: **"},
	} {
		if got := string(starRender(c.g, c.before, c.after)); got != c.want {
			t.Errorf("%s: starRender(%d, %d) = %q, want %q", c.name, c.before, c.after, got, c.want)
		}
	}
}

// TestHiddenEngineCallers: the no-prompt lint sanctions the raw read by
// function name, so a new caller would be a read the lint cannot see.
func TestHiddenEngineCallers(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var got []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "readHiddenRaw" {
						got = append(got, fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	if want := []string{"readHiddenPEM", "readHiddenLine"}; !slices.Equal(got, want) {
		t.Fatalf("callers of readHiddenRaw = %v, want %v", got, want)
	}
}

func TestLineCountRenderer(t *testing.T) {
	const prompt = "Paste: " // 7 columns
	g := func(w, h int) starGeom { return starGeom{w, h, prompt} }
	for _, c := range []struct {
		name          string
		g             starGeom
		before, after int
		want          string
	}{
		{"no change", g(40, 24), 3, 3, ""},
		{"the first line", g(40, 24), 0, 1, "1 line"},
		{"9 to 10 erases and redraws only the count", g(40, 24), 9, 10, "\x1b[8G\x1b[K10 lines"},
		{"a count that wrapped is erased by row", g(10, 24), 9, 10, "\x1b[1A\x1b[8G\x1b[J10 \r\nlines"},
		{"a count ending in the last column ends the row", g(14, 24), 0, 2, "2 lines\r\n"},
		{"unknown width starts a fresh line", g(0, 0), 9, 10, "\r\nPaste: 10 lines"},
	} {
		if got := string(lineCountRender(c.g, c.before, c.after)); got != c.want {
			t.Errorf("%s: lineCountRender(%d, %d) = %q, want %q", c.name, c.before, c.after, got, c.want)
		}
	}
}
