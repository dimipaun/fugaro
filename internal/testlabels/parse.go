package testlabels

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strings"
)

// labelRE is the shape of a label: a lowercase letter, then lowercase letters,
// digits and hyphens.
var labelRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// ParseFile returns the labels a test file carries, sorted and without
// duplicates; a file with no directive carries none. A directive that is not a
// line of its own between the package clause and the first declaration is
// refused, above the package clause included.
func ParseFile(path string) ([]string, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parse(path, src)
}

func parse(path string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	pkgLine := fset.Position(f.Package).Line
	// The region a directive may stand in is the one between the package clause
	// and the first declaration; beyond it the comment belongs to a declaration.
	// The package clause's own line is not in it either: a trailing comment there
	// is not a line of its own.
	firstDecl := 1 << 30
	for _, d := range f.Decls {
		if line := fset.Position(d.Pos()).Line; line < firstDecl {
			firstDecl = line
		}
	}
	var (
		rest  string
		found bool
	)
	for _, group := range f.Comments {
		for _, c := range group.List {
			r, ok := directiveRest(c.Text)
			if !ok {
				continue
			}
			line := fset.Position(c.Pos()).Line
			switch {
			case line < pkgLine:
				return nil, fmt.Errorf("%s:%d: %s must follow the package clause", path, line, Directive)
			case line >= firstDecl || line == pkgLine || !ownLine(src, fset.Position(c.Pos()).Offset):
				return nil, fmt.Errorf("%s:%d: %s must stand on its own line after the package clause", path, line, Directive)
			case found:
				return nil, fmt.Errorf("%s:%d: a second %s directive", path, line, Directive)
			}
			rest, found = r, true
		}
	}
	if !found {
		return nil, nil
	}
	return parseLabels(path, rest)
}

// directiveRest is what follows the directive's marker on a comment line, and
// whether the comment is a directive at all: the marker whole, and then a space
// or the end of the line.
func directiveRest(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, Directive)
	if !ok {
		return "", false
	}
	if rest == "" {
		return "", true
	}
	if rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	return rest, true
}

// ownLine reports whether only whitespace precedes the byte at offset on its
// line: a comment sharing a line with code is not a directive.
func ownLine(src []byte, offset int) bool {
	start := bytes.LastIndexByte(src[:offset], '\n') + 1
	return len(bytes.TrimSpace(src[start:offset])) == 0
}

func parseLabels(path, rest string) ([]string, error) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil, fmt.Errorf("%s: %s names no label", path, Directive)
	}
	var labels []string
	for _, part := range strings.Split(rest, ",") {
		label := strings.TrimSpace(part)
		if !labelRE.MatchString(label) {
			return nil, fmt.Errorf("%s: %q is not a label", path, label)
		}
		labels = append(labels, label)
	}
	slices.Sort(labels)
	return slices.Compact(labels), nil
}
