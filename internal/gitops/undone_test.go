package gitops

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// lineEdit is lines with some replaced, by their number from 1.
func lineEdit(lines []string, edits map[int]string) []string {
	out := slices.Clone(lines)
	for n, l := range edits {
		out[n-1] = l
	}
	return out
}

func numbered(n int) (out []string) {
	for i := range n {
		out = append(out, strconv.Itoa(i+1))
	}
	return out
}

func fileOf(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func goFunc(name string, body ...string) []string {
	return append(append([]string{"func " + name + "() {"}, body...), "}", "")
}

// tree is the files of a commit. A path not named is not there.
type tree map[string]string

// commitTree makes the next commit hold exactly files and returns its name.
func commitTree(t *testing.T, dir string, files tree) string {
	t.Helper()
	testutil.Git(t, dir, "rm", "-rqf", "--ignore-unmatch", ".")
	testutil.WriteFiles(t, dir, files)
	testutil.Git(t, dir, "add", "-A", "-f")
	testutil.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "c")
	return testutil.Git(t, dir, "rev-parse", "HEAD")
}

// TestUndone holds the cases the rule was settled on (docs/persons-commits,
// F19). Each history starts at the base; "p" commits are the person's.
func TestUndone(t *testing.T) {
	type commit struct {
		person bool
		files  tree
	}
	f := func(lines []string) tree { return tree{"f": fileOf(lines)} }
	p := func(files tree) commit { return commit{true, files} }
	r := func(files tree) commit { return commit{false, files} }
	base := numbered(40)
	e := func(edits map[int]string) []string { return lineEdit(base, edits) }
	with := func(lines []string, at int, more ...string) []string {
		return slices.Insert(slices.Clone(lines), at, more...)
	}
	without := func(lines []string, part string) []string {
		return slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.Contains(l, part) })
	}

	two := e(map[int]string{10: "ten", 30: "thirty"})
	stacked := []commit{
		p(f(e(map[int]string{10: "a"}))), p(f(e(map[int]string{10: "b"}))), p(f(e(map[int]string{10: "b", 11: "c"}))),
		p(f(e(map[int]string{10: "b", 11: "c", 25: "d"}))),
	}
	between := []commit{
		p(f(e(map[int]string{10: "ten"}))), r(f(e(map[int]string{10: "ten", 20: "run"}))), p(f(e(map[int]string{10: "ten", 20: "run", 30: "x"}))),
	}
	src := slices.Concat(goFunc("a", "  x()"), goFunc("b", "  y()"), goFunc("c", "  z()"))
	mid := with(src, 4, goFunc("mine", "  one()", "  two()", "  three()")...)
	fixed := slices.Clone(mid)
	fixed[slices.Index(fixed, "  two()")] = "  TWO()"
	noB := slices.Concat(goFunc("a", "  x()"), goFunc("c", "  z()"))
	bin := func(s string) string { return "\x00" + s }
	added := func(content string) tree { return tree{"f": fileOf(base), "new": content} }
	imports := func(names ...string) []string {
		out := []string{"import ("}
		for _, n := range names {
			out = append(out, "  "+strconv.Quote(n))
		}
		return append(out, ")", "", "func main() {}")
	}
	// stanzas are alike but for a name two lines above the value.
	stanzas := func(values ...string) (out []string) {
		for i, v := range values {
			out = append(out, fmt.Sprintf("s%d:", i), "  image: x", "  retries: "+v, "  restart: y")
		}
		return out
	}
	guard := func(name string) []string { return []string{"  if " + name + " == nil {", "    return", "  }"} }
	// calls are two functions, each with a guard or none.
	calls := func(inA, inB []string) []string {
		return slices.Concat([]string{"func a() {"}, inA, []string{"  x()", "}", "", "func b() {"}, inB, []string{"  y()", "}", ""})
	}
	// methods is calls in a class, its braces on their own lines.
	methods := func(inA, inB []string) []string {
		return slices.Concat([]string{"class C", "{", "  a()", "  {"}, inA, []string{"    x()", "  }", "", "  b()", "  {"}, inB, []string{"    y()", "  }", "}"})
	}
	deep := []string{"    if u == nil", "    {", "      return", "    }"}
	testFile := func(name string, body ...string) string {
		return fileOf(slices.Concat([]string{"package p", "", `import "testing"`, ""}, goFunc("Test"+name+"(t *testing.T)", append([]string{"  t.Helper()"}, body...)...)))
	}
	// small is a tree of a file there before, whose boilerplate others share.
	small := func(files tree) tree {
		out := tree{"f": testFile("F", "  f(t)")}
		maps.Copy(out, files)
		return out
	}
	mine := testFile("Mine", "  mine(t)")
	// sections are two of a TOML file, each with keys.
	sections := func(inA, inB string) tree {
		return tree{"f.toml": "[a]\nx = 1\n" + inA + "\n[b]\ny = 2\n" + inB}
	}
	// tables and items are alike but for their names.
	tables := func(names ...string) tree {
		return tree{"f.toml": "[[tool]]\nname = " + strings.Join(names, "\non = true\n\n[[tool]]\nname = ") + "\non = true\n"}
	}
	items := func(names ...string) tree {
		return f([]string{"list = [{", "  name: " + strings.Join(names, ",\n  on: true,\n}, {\n  name: ") + ",", "  on: true,", "}]"})
	}
	// servers are two of a .conf, each with an indented section, whose first and
	// last lines edge says; settings an indented .ini.
	servers := func(edge, inA, inB string) string {
		return "server a {\n  first " + edge + "\n  [x]\n  last " + edge + "\n" + inA + "}\nserver b {\n  begin\n  [x]\n  end\n" + inB + "}\n"
	}
	settings := func(inA, inB string) string {
		return "[a]\n  x = 1\n" + inA + "  y = 2\n[b]\n  z = 3\n" + inB + "  w = 4\n"
	}
	nested := func(first, last string) tree {
		return tree{"f.toml": "[a]\n" + first + "x = [\n  [1,2],\n  [3,4]\n]\n" + last + "\n[b]\ny = 2\n"}
	}
	// branches is an if and its else, twices a function with two loops alike,
	// and bounded two Rust functions.
	branches := func(inIf, inElse string) tree {
		return f(slices.Concat([]string{"func a() {", "  if x {", "    one()", inIf, "  } else {", "    two()", inElse, "  }", "}"}))
	}
	twices := func(in1, in2 string) tree {
		return f([]string{"func a() {", "  one()", "  for range n {", in1, "    two()", "  }", "  three()", "  for range n {", in2, "    four()", "  }", "}"})
	}
	bounded := func(inA, inB string) tree {
		return f([]string{"fn a<T>(t: T)", "where", "  T: A,", "{", inA, "  one()", "}", "", "fn b<T>(t: T)", "where", "  T: B,", "{", inB, "  two()", "}"})
	}
	// pair is a file of the person's and another with what more says.
	pair := func(theirs, other []string) tree { return tree{"f": fileOf(theirs), "g": fileOf(other)} }
	check := []string{"  check()", "  verify()"}
	line := func(l string) tree { return f(e(map[int]string{10: l})) }
	onOneLine := []commit{p(line("a")), r(line("b")), p(line("c"))}
	onNewLine := []commit{p(f(with(base, 10, "a"))), r(f(with(base, 10, "b"))), p(f(with(base, 10, "c")))}

	for _, tc := range []struct {
		name    string
		base    tree
		commits []commit
		head    tree
		want    bool
	}{
		// The prototype's cases.
		{"one of two hunks", f(base), []commit{p(f(two))}, f(lineEdit(two, map[int]string{10: "10"})), true},
		{"the line improved", f(base), []commit{p(f(two))}, f(lineEdit(two, map[int]string{10: "ten!"})), false},
		{"an edit elsewhere", f(base), []commit{p(f(two))}, f(lineEdit(two, map[int]string{20: "x"})), false},
		{"an undo with the neighbour edited (limit)", f(base), []commit{p(f(two))}, f(lineEdit(two, map[int]string{10: "10", 11: "x"})), false},
		{"an undo two lines from an earlier run's edit", f(base), []commit{p(f(two)), r(f(lineEdit(two, map[int]string{12: "run"})))},
			f(lineEdit(two, map[int]string{12: "run", 10: "10"})), true},
		{"an undo beside an earlier run's edit", f(base), []commit{p(f(two)), r(f(lineEdit(two, map[int]string{11: "run"})))},
			f(lineEdit(two, map[int]string{11: "run", 10: "10"})), true},
		{"a run's own commit between, changed by the run", f(base), between, f(e(map[int]string{10: "ten", 30: "x"})), false},
		{"a run's own commit between, the person's undone", f(base), between, f(e(map[int]string{20: "run", 30: "x"})), true},
		{"all four stacked undone", f(base), stacked, f(base), true},
		{"the last three undone", f(base), stacked, f(e(map[int]string{10: "a"})), true},
		{"the middle two undone", f(base), stacked, f(e(map[int]string{10: "a", 25: "d"})), true},
		{"a stacked line improved", f(base), stacked, f(e(map[int]string{10: "z", 11: "c", 25: "d"})), false},
		{"an inserted line deleted", f(base), []commit{p(f(with(base, 10, "new")))}, f(base), true},
		{"an inserted line reindented", f(base), []commit{p(f(with(base, 10, "new")))}, f(with(base, 10, "  new")), false},
		{"a function added mid-file, deleted", f(src), []commit{p(f(mid))}, f(src), true},
		{"a function added mid-file, its body fixed", f(src), []commit{p(f(mid))}, f(fixed), false},
		{"a line added in it", f(src), []commit{p(f(mid))}, f(with(mid, 6, "  more()")), false},
		{"one of its lines removed", f(src), []commit{p(f(mid))}, f(without(mid, "two")), false},
		{"a function deleted, another added elsewhere", f(src), []commit{p(f(mid))}, f(slices.Concat(src, goFunc("z", "  q()"))), true},
		{"a look-alike function deleted", f(src), []commit{p(f(with(src, 4, goFunc("a2", "  x()")...)))}, f(src), true},
		{"a person's deletion restored", f(src), []commit{p(f(without(src, "y()")))}, f(src), true},
		{"a person's deletion, an edit elsewhere", f(src), []commit{p(f(without(src, "y()")))}, f(lineEdit(without(src, "y()"), map[int]string{8: "  zz()"})), false},

		// The spec's table, and what the prototype left out.
		{"two commits on adjacent lines", f(base), []commit{p(f(e(map[int]string{10: "a"}))), p(f(e(map[int]string{10: "a", 11: "b"})))}, f(base), true},
		{"a whole function's deletion restored", f(src), []commit{p(f(noB))}, f(src), true},
		{"two hunks close together, both undone", f(src), []commit{p(f(lineEdit(mid, map[int]string{2: "  xx()"})))}, f(src), true},
		{"a dropped last line", f(base), []commit{p(f(with(base, 40, "last")))}, f(base), true},
		{"a removed last line restored", f(base), []commit{p(f(base[:39]))}, f(base), true},
		{"a new first line dropped", f(base), []commit{p(f(with(base, 0, "first")))}, f(base), true},
		{"a line added after the person's last", f(base), []commit{p(f(with(base, 40, "last")))}, f(with(base, 40, "last", "more")), false},
		{"already undone at the start", f(base), []commit{p(f(two)), r(f(base))}, f(e(map[int]string{5: "x"})), false},
		{"a formatter takes blank lines back", f(src), []commit{p(f(with(src, 3, "", " ")))}, f(src), false},
		{"an indentation restored", f(src), []commit{p(f(lineEdit(src, map[int]string{2: "x()"})))}, f(src), true},
		{"a new file deleted", f(base), []commit{p(added("one\n"))}, f(base), true},
		{"a new file emptied", f(base), []commit{p(added("one\n"))}, added(""), true},
		{"a new file edited", f(base), []commit{p(added("one\ntwo\n"))}, added("one\nTWO\n"), false},
		{"a new file added then edited, deleted", f(base), []commit{p(added("one\n")), p(added("two\n"))}, f(base), true},
		{"a new file a run edited, deleted", f(base), []commit{p(added("one\n")), r(added("two\n"))}, f(base), true},
		{"a deleted file restored", added("one\n"), []commit{p(f(base))}, added("one\n"), true},
		{"a deleted file restored with an edit", added("one\ntwo\n"), []commit{p(f(base))}, added("one\n2\n"), true},
		{"a binary file restored", tree{"f": bin("a")}, []commit{p(tree{"f": bin("b")})}, tree{"f": bin("a")}, true},
		{"a binary file changed again", tree{"f": bin("a")}, []commit{p(tree{"f": bin("b")})}, tree{"f": bin("c")}, false},
		{"a file marked binary is read all the same", tree{"f": fileOf(base), ".gitattributes": "f binary\n"},
			[]commit{p(tree{"f": fileOf(two), ".gitattributes": "f binary\n"})}, tree{"f": fileOf(lineEdit(two, map[int]string{10: "10"})), ".gitattributes": "f binary\n"}, true},
		{"a file with no last newline", tree{"f": "a\nb"}, []commit{p(tree{"f": "a\nc"})}, tree{"f": "a\nb"}, true},
		{"a path git quotes", tree{"a \"é\"\n.txt": "a\n", "b": "b\n"}, []commit{p(tree{"a \"é\"\n.txt": "x\n", "b": "b\n"})}, tree{"a \"é\"\n.txt": "a\n", "b": "b\n"}, true},

		// The person's lines moved within the file (#7429).
		{"an appended import sorted", f(imports("a", "c", "d")), []commit{p(f(imports("a", "c", "d", "b")))}, f(imports("a", "b", "c", "d")), false},
		{"two appended imports sorted apart", f(imports("b", "d")), []commit{p(f(imports("b", "d", "a", "c")))}, f(imports("a", "b", "c", "d")), false},
		{"one of two appended imports dropped, the other sorted", f(imports("b", "d")), []commit{p(f(imports("b", "d", "a", "c")))}, f(imports("a", "b", "d")), true},
		{"a function moved up", f(src), []commit{p(f(mid))}, f(slices.Concat(goFunc("mine", "  one()", "  two()", "  three()"), src)), false},
		{"a function moved up beside new code", f(src), []commit{p(f(mid))},
			f(slices.Concat(goFunc("z", "  q()"), goFunc("mine", "  one()", "  two()", "  three()"), src)), false},
		{"the person's own move put back", f(imports("a", "b", "c")), []commit{p(f(imports("c", "a", "b")))}, f(imports("a", "b", "c")), true},
		{"a value put back, the same one set elsewhere", f(base), []commit{p(f(e(map[int]string{10: "ten"})))}, f(e(map[int]string{30: "ten"})), true},
		// Moved to where it does not do what it did (#7492).
		{"a guard dropped, the same added to another function", f(calls(nil, nil)), []commit{p(f(calls(nil, guard("u"))))}, f(calls(guard("u"), nil)), true},
		{"the same, a guard like it there already", f(slices.Concat(calls(nil, nil), goFunc("c", guard("u")...))),
			[]commit{p(f(slices.Concat(calls(nil, guard("u")), goFunc("c", guard("u")...))))}, f(slices.Concat(calls(guard("u"), nil), goFunc("c", guard("u")...))), true},
		{"the same, braces on their own lines", f(methods(nil, nil)), []commit{p(f(methods(nil, deep)))}, f(methods(deep, nil)), true},
		{"a common line dropped, the same added elsewhere", f(with(base, 5, "new")), []commit{p(f(with(with(base, 10, "new"), 5, "new")))}, f(with(with(base, 30, "new"), 5, "new")), true},
		{"a guard moved within its function", f(calls(nil, nil)), []commit{p(f(calls(nil, guard("u"))))},
			f(slices.Concat([]string{"func a() {", "  x()", "}", "", "func b() {", "  y()"}, guard("u"), []string{"}", ""})), false},
		{"a guard moved to a new function", f(calls(nil, nil)), []commit{p(f(calls(nil, guard("u"))))},
			f(slices.Concat(calls(nil, []string{"  check()"}), []string{"func check() {"}, guard("u"), []string{"}", ""})), false},

		{"a key moved to another section", sections("", ""), []commit{p(sections("", "safe = true\n"))}, sections("safe = true\n", ""), true},
		{"a key moved within its section", sections("", ""), []commit{p(sections("", "safe = true\n"))}, tree{"f.toml": "[a]\nx = 1\n\n[b]\nsafe = true\ny = 2\n"}, false},
		{"a key moved past a nested array in its section", nested("", "z = 1\n"), []commit{p(nested("", "z = 1\nsafe = true\n"))}, nested("safe = true\n", "z = 1\n"), false},
		{"a key moved to the section after a nested array", nested("", ""), []commit{p(nested("", "safe = true\n"))},
			tree{"f.toml": nested("", "")["f.toml"] + "safe = true\n"}, true},
		{"a key moved to a section after an array closed behind its last item", sections("list = [\n  \"p\",\n  \"q\"]\n", ""), []commit{p(sections("list = [\n  \"p\",\n  \"q\"]\nsafe = true\n", ""))},
			sections("list = [\n  \"p\",\n  \"q\"]\n", "safe = true\n"), true},
		{"a key moved to a section after an array with an indented end", sections("list = [\n  \"q\",\n  ]\n", ""), []commit{p(sections("list = [\n  \"q\",\n  ]\nsafe = true\n", ""))},
			sections("list = [\n  \"q\",\n  ]\n", "safe = true\n"), true},
		{"a key moved to a section after a comment that ends in a bracket", sections("# see [\n", ""), []commit{p(sections("# see [\nsafe = true\n", ""))}, sections("# see [\n", "safe = true\n"), true},
		{"a key moved to a section after a quoted value with a bracket", sections("open = \"a[\"\n", ""), []commit{p(sections("open = \"a[\"\nsafe = true\n", ""))}, sections("open = \"a[\"\n", "safe = true\n"), true},
		{"a key moved to a section after a bare value that ends in a bracket", sections("open = a[\n", ""), []commit{p(sections("open = a[\nsafe = true\n", ""))}, sections("open = a[\n", "safe = true\n"), true},
		{"a key moved past an array closed behind its last item, in its section", sections("list = [\n  \"p\",\n  \"q\"]\n", ""), []commit{p(sections("list = [\n  \"p\",\n  \"q\"]\nsafe = true\n", ""))},
			sections("safe = true\nlist = [\n  \"p\",\n  \"q\"]\n", ""), false},
		{"a key moved past rows with no indent, in its section", sections("m = [\n[1, 2], # [\n['a', \"]\"],\n[\"b\"]\n]\n", ""), []commit{p(sections("m = [\n[1, 2], # [\n['a', \"]\"],\n[\"b\"]\n]\nsafe = true\n", ""))},
			sections("safe = true\nm = [\n[1, 2], # [\n['a', \"]\"],\n[\"b\"]\n]\n", ""), false},
		{"a line moved to the second of two like headers", f([]string{"func f1() {", "func f1() {", "  x()"}), []commit{p(f([]string{"func f1() {", "  mine()", "func f1() {", "  x()"}))},
			f([]string{"func f1() {", "func f1() {", "  x()", "  mine()"}), true},
		{"a section moved", sections("", ""), []commit{p(sections("", "\n[c]\nsafe = true\n"))}, sections("\n[c]\nsafe = true\n", ""), false},
		{"a table moved among others with its header", tables("one", "two"), []commit{p(tables("one", "two", "mine"))}, tables("one", "mine", "two"), false},
		{"an item moved among others in brackets", items("one", "two"), []commit{p(items("one", "two", "mine"))}, items("one", "mine", "two"), false},
		{"an item moved before the others in brackets", items("one", "two"), []commit{p(items("one", "two", "mine"))}, items("mine", "one", "two"), false},
		{"a table moved before the others", tables("one", "two"), []commit{p(tables("one", "two", "mine"))}, tables("mine", "one", "two"), false},
		{"a line moved from an if to its else", branches("", ""), []commit{p(branches("    guard()", ""))}, branches("", "    guard()"), true},
		{"a line moved from an else to its if", branches("", ""), []commit{p(branches("", "    guard()"))}, branches("    guard()", ""), true},
		{"a line moved within an else", branches("", ""), []commit{p(branches("", "    guard()"))},
			f([]string{"func a() {", "  if x {", "    one()", "", "  } else {", "    guard()", "    two()", "", "  }", "}"}), false},
		{"a line moved to another loop with the same header", twices("", ""), []commit{p(twices("    guard()", ""))}, twices("", "    guard()"), true},
		{"a line moved within such a loop", twices("", ""), []commit{p(twices("    guard()", ""))},
			f([]string{"func a() {", "  one()", "  for range n {", "", "    two()", "    guard()", "  }", "  three()", "  for range n {", "", "    four()", "  }", "}"}), false},
		{"a line moved into a new loop with that header", twices("", ""), []commit{p(twices("    guard()", ""))},
			f(append(strings.Split(strings.TrimSuffix(twices("", "")["f"], "\n"), "\n"), "func z() {", "  for range n {", "    guard()", "  }", "}")), false},
		{"a line moved to another Rust function", bounded("", ""), []commit{p(bounded("  guard()", ""))}, bounded("", "  guard()"), true},

		// A path the person deleted, in use again.
		{"a shim where the person deleted", tree{"f": fileOf(base), "old": fileOf(src)}, []commit{p(f(base))}, tree{"f": fileOf(base), "old": "func a() { b.A() }\n"}, false},
		{"a shim where the person renamed", tree{"old": fileOf(src)}, []commit{p(tree{"new": fileOf(src)})}, tree{"new": fileOf(src), "old": "func a() { b.A() }\n"}, false},
		{"the person's rename put back", tree{"old": fileOf(src)}, []commit{p(tree{"new": fileOf(src)})}, tree{"old": fileOf(src)}, true},
		{"most of a deleted file restored", tree{"f": fileOf(base), "old": fileOf(src)}, []commit{p(f(base))}, tree{"f": fileOf(base), "old": fileOf(noB)}, true},
		{"a deleted file restored in a longer one", tree{"f": fileOf(base), "old": fileOf(src)}, []commit{p(f(base))}, tree{"f": fileOf(base), "old": fileOf(slices.Concat(base, src))}, true},
		{"a deleted empty file, written anew", added(""), []commit{p(f(base))}, added("one\n"), false},

		// The whole file gone.
		{"an edited file deleted", tree{"f": fileOf(base), "g": "g\n"}, []commit{p(tree{"f": fileOf(two), "g": "g\n"})}, tree{"g": "g\n"}, true},
		{"an edited file deleted, another written", f(base), []commit{p(f(two))}, tree{"g": fileOf(src)}, true},
		{"an edited file renamed", f(base), []commit{p(f(two))}, tree{"g": fileOf(two)}, false},
		{"an edited file renamed, the line improved", f(base), []commit{p(f(two))}, tree{"g": fileOf(lineEdit(two, map[int]string{10: "ten!"}))}, false},
		{"an edited file renamed, a line moved to another server", tree{"f.conf": servers("1", "", "")}, []commit{p(tree{"f.conf": servers("1", "", "  safe on\n")})},
			tree{"g.conf": servers("2", "  safe on\n", "")}, true},
		{"an edited file renamed, a key moved to another section", tree{"f.ini": settings("", "")}, []commit{p(tree{"f.ini": settings("", "  safe = true\n")})},
			tree{"g.ini": settings("  safe = true\n", "")}, true},
		{"an edited file renamed, one hunk undone", f(base), []commit{p(f(two))}, tree{"g": fileOf(lineEdit(two, map[int]string{10: "10"}))}, true},
		{"an edited file split in two", f(src), []commit{p(f(mid))}, tree{"g": fileOf(slices.Concat(goFunc("a", "  x()"), goFunc("c", "  z()"))),
			"h": fileOf(slices.Concat(goFunc("b", "  y()"), goFunc("mine", "  one()", "  two()", "  three()")))}, false},
		{"an edited file joined to another", tree{"f": fileOf(src), "g": fileOf(base)}, []commit{p(tree{"f": fileOf(mid), "g": fileOf(base)})},
			tree{"g": fileOf(slices.Concat(base, mid))}, false},
		{"a new file renamed", f(base), []commit{p(added("one\ntwo\n"))}, tree{"f": fileOf(base), "newer": "one\ntwo\n"}, false},
		{"a new file renamed and edited", f(base), []commit{p(added("one\ntwo\nthree\n"))}, tree{"f": fileOf(base), "newer": "one\ntwo\n3\n"}, false},
		{"a new file deleted, a long one with its common lines written", f(base), []commit{p(added(fileOf(goFunc("mine", "  t.Helper()", "  return nil"))))},
			tree{"f": fileOf(base), "g": fileOf(slices.Concat(goFunc("a", "  t.Helper()", "  x()"), goFunc("b", "  y()", "  z()", "  return nil"), goFunc("c", "  q()")))}, true},
		{"a small file deleted, another with its boilerplate written", small(nil), []commit{p(small(tree{"mine": mine}))}, small(tree{"other": testFile("Other", "  other(t)")}), true},
		{"a small file renamed, its test renamed too", small(nil), []commit{p(small(tree{"mine": mine}))}, small(tree{"other": testFile("Other", "  mine(t)")}), false},
		{"a small file renamed, a line added", small(nil), []commit{p(small(tree{"mine": mine}))}, small(tree{"other": testFile("Mine", "  mine(t)", "  more(t)")}), false},
		{"a small file renamed, under half of its own lines kept", small(nil), []commit{p(small(tree{"mine": testFile("Mine", "  one(t)", "  two(t)")}))},
			small(tree{"other": testFile("Other", "  one(t)", "  2(t)")}), true},
		{"a small file renamed, half of its own lines kept", small(nil), []commit{p(small(tree{"mine": testFile("Mine", "  one(t)", "  two(t)", "  three(t)")}))},
			small(tree{"other": testFile("Other", "  one(t)", "  two(t)", "  3(t)")}), false},
		{"an edited file deleted, another changed that had its lines", pair(src, slices.Concat(base, check)), []commit{p(pair(with(src, 1, check...), slices.Concat(base, check)))},
			tree{"g": fileOf(slices.Concat(e(map[int]string{1: "x"}), check))}, true},
		{"a new file deleted, another changed that had its lines", tree{"g": fileOf(base)}, []commit{p(tree{"g": fileOf(base), "f": "10\n11\n"})}, tree{"g": fileOf(e(map[int]string{1: "x"}))}, true},
		{"an edited file deleted, another gained its lines once more", pair(src, slices.Concat(base, check)), []commit{p(pair(with(src, 1, check...), slices.Concat(base, check)))},
			tree{"g": fileOf(slices.Concat(base, check, []string{"more"}, check))}, false},
		{"an edited file joined to another that had one of its changes", pair(src, slices.Concat(check, base)),
			[]commit{p(pair(slices.Concat(check, src, goFunc("mine", "  one()")), slices.Concat(check, base)))},
			tree{"g": fileOf(slices.Concat(check, base, src, goFunc("mine", "  one()")))}, false},
		{"a changed binary file deleted", tree{"f": bin("a"), "g": "g\n"}, []commit{p(tree{"f": bin("b"), "g": "g\n"})}, tree{"g": "g\n"}, true},
		{"a changed binary file renamed", tree{"f": bin("a")}, []commit{p(tree{"f": bin("b")})}, tree{"g": bin("b")}, false},
		{"a file deleted whose change was gone at the start", tree{"f": fileOf(base), "g": "g\n"},
			[]commit{p(tree{"f": fileOf(two), "g": "g\n"}), r(tree{"f": fileOf(base), "g": "g\n"})}, tree{"g": "g\n"}, false},

		// An earlier run edited inside the person's hunk.
		{"a function a run edited, deleted", f(src), []commit{p(f(mid)), r(f(fixed))}, f(src), true},
		{"a function a run edited, edited again", f(src), []commit{p(f(mid)), r(f(fixed))}, f(without(fixed, "three")), false},
		{"a function a run edited, its edit put back", f(src), []commit{p(f(mid)), r(f(fixed))}, f(mid), false},
		{"a function a run edited, moved", f(src), []commit{p(f(mid)), r(f(fixed))}, f(slices.Concat(goFunc("mine", "  one()", "  TWO()", "  three()"), src)), false},
		{"a function a run edited, its file deleted", f(src), []commit{p(f(mid)), r(f(fixed))}, tree{"g": "g\n"}, true},
		{"a function a run replaced, deleted", f(src), []commit{p(f(mid)), r(f(with(src, 4, goFunc("runs", "  r()", "  s()", "  t()")...)))}, f(src), false},
		{"three lines, one edited by a run, put back", f(base), []commit{p(f(e(map[int]string{10: "a", 11: "b", 12: "c"}))), r(f(e(map[int]string{10: "a", 11: "B", 12: "c"})))}, f(base), true},
		{"three lines, one edited by a run, improved", f(base), []commit{p(f(e(map[int]string{10: "a", 11: "b", 12: "c"}))), r(f(e(map[int]string{10: "a", 11: "B", 12: "c"})))},
			f(e(map[int]string{10: "a!", 11: "B", 12: "c"})), false},

		// A run's commit between two of the person's on one line.
		{"a run's commit between on the line, all undone", f(base), onOneLine, f(base), true},
		{"a run's commit between on the line, improved", f(base), onOneLine, f(e(map[int]string{10: "z"})), false},
		{"a run's commit between on a new line, deleted", f(base), onNewLine, f(base), true},
		{"a run's commit between on a new line, improved", f(base), onNewLine, f(with(base, 10, "z")), false},
		{"a line a run replaced since, deleted", f(base), onNewLine[:2], f(base), false},

		// The limits the reconciliation states.
		{"a function moved to another file (limit)", f(src), []commit{p(f(mid))}, tree{"f": fileOf(src), "g": fileOf(goFunc("mine", "  one()", "  two()", "  three()"))}, true},
		{"a line dropped and the same added elsewhere (limit)", f(base), []commit{p(f(with(base, 10, "new")))}, f(with(base, 30, "new")), false},
		{"a change in a file a run renamed, undone (limit)", f(base), []commit{p(f(two)), r(tree{"g": fileOf(two)})}, tree{"g": fileOf(base)}, false},
		{"a line a run rewrote with its neighbours, undone (limit)", f(base), []commit{p(f(two)), r(f(lineEdit(two, map[int]string{9: "r", 10: "r", 11: "r"})))}, f(lineEdit(two, map[int]string{10: "10"})), false},

		{"a small file replaced, its boilerplate in no other (limit)", f(base), []commit{p(added(mine))}, tree{"f": fileOf(base), "other": testFile("Other", "  other(t)")}, false},
		{"a line moved under another heading (limit)", tree{"f.md": "# a\nx\n# b\ny\n"}, []commit{p(tree{"f.md": "# a\nx\n# b\ny\nmine\n"})}, tree{"f.md": "# a\nx\nmine\n# b\ny\n"}, false},
		{"a guard moved to a function whose header changed too (limit)", f(calls(nil, nil)), []commit{p(f(calls(nil, guard("u"))))},
			f(lineEdit(calls(guard("u"), nil), map[int]string{1: "func a(n int) {"})), false},
		{"a line moved into a block comment (limit)", f([]string{"/*", "old", "*/", "one()", "two()"}), []commit{p(f([]string{"/*", "old", "*/", "one()", "guard()", "two()"}))},
			f([]string{"/*", "old", "guard()", "*/", "one()", "two()"}), false},
		{"two files with one change joined, it in a helper (limit)", pair(with(src, 1, "  x()"), with(noB, 1, "  x()")), []commit{p(pair(with(src, 1, check...), with(noB, 1, check...)))},
			tree{"g": fileOf(slices.Concat(goFunc("a", "  h()"), goFunc("b", "  h()"), goFunc("h", check...)))}, true},
		{"a file deleted, another that had its lines renamed (limit)", pair(src, slices.Concat(base, check)), []commit{p(pair(with(src, 1, check...), slices.Concat(base, check)))},
			tree{"h": fileOf(slices.Concat(base, check))}, false},

		// Identical hunks.
		{"one of two identical hunks undone", f(stanzas("1", "1", "3")), []commit{p(f(stanzas("2", "2", "3")))}, f(stanzas("2", "1", "3")), true},
		{"both identical hunks undone", f(stanzas("1", "1", "3")), []commit{p(f(stanzas("2", "2", "3")))}, f(stanzas("1", "1", "3")), true},
		{"one of two identical hunks improved", f(stanzas("1", "1", "3")), []commit{p(f(stanzas("2", "2", "3")))}, f(stanzas("2", "4", "3")), false},
		{"a hunk like code that was there, undone", f(stanzas("2", "1", "3")), []commit{p(f(stanzas("2", "2", "3")))}, f(stanzas("2", "1", "3")), true},
		{"the code that was there changed to the same", f(stanzas("2", "1", "3")), []commit{p(f(stanzas("2", "2", "3")))}, f(stanzas("1", "2", "3")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := setup(t)
			// Settings that change what a diff looks like or a patch applies to.
			for _, kv := range [][2]string{{"apply.ignoreWhitespace", "change"}, {"diff.noprefix", "true"}, {"diff.context", "9"}, {"diff.interHunkContext", "30"}, {"diff.external", "false"}, {"color.ui", "always"}} {
				testutil.Git(t, repo.Dir, "config", kv[0], kv[1])
			}
			start := commitTree(t, repo.Dir, tc.base)
			var persons []string
			for _, c := range tc.commits {
				if start = commitTree(t, repo.Dir, c.files); c.person {
					persons = append(persons, start)
				}
			}
			head := commitTree(t, repo.Dir, tc.head)
			got, err := repo.Undone(ctx, persons, start, head)
			if err != nil || (len(got) > 0) != tc.want {
				t.Fatalf("undone = %+v, err = %v; want %v", got, err, tc.want)
			}
			for _, u := range got {
				if !slices.Contains(persons, u.Commit) || u.Path == "" {
					t.Fatalf("undone = %+v names no commit of %q", u, persons)
				}
			}
			// A run that changed nothing undid nothing.
			if got, err := repo.Undone(ctx, persons, start, start); err != nil || len(got) > 0 {
				t.Fatalf("undone against the start itself = %+v, err = %v", got, err)
			}
		})
	}

	t.Run("an executable bit taken back", func(t *testing.T) {
		repo, _ := setup(t)
		commitTree(t, repo.Dir, f(base))
		chmod := func(mode os.FileMode) string {
			if err := os.Chmod(filepath.Join(repo.Dir, "f"), mode); err != nil {
				t.Fatal(err)
			}
			testutil.Git(t, repo.Dir, "commit", "--quiet", "-am", "chmod")
			return testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
		}
		start := chmod(0o644)
		if got, err := repo.Undone(ctx, []string{start}, start, chmod(0o755)); err != nil || len(got) != 1 {
			t.Fatalf("undone = %+v, err = %v", got, err)
		}
	})
	t.Run("a commit that is not there", func(t *testing.T) {
		repo, _ := setup(t)
		start := commitTree(t, repo.Dir, f(base))
		head := commitTree(t, repo.Dir, f(two))
		for _, c := range []string{strings.Repeat("a", 40), "HEAD"} {
			if got, err := repo.Undone(ctx, []string{c}, start, head); err == nil {
				t.Fatalf("undone(%s) = %+v and no error", c, got)
			}
		}
	})
	t.Run("a file of the result whose size git cannot read", func(t *testing.T) {
		repo, _ := setup(t)
		testutil.Git(t, repo.Dir, "config", "gc.auto", "0")
		commitTree(t, repo.Dir, f(base))
		start := commitTree(t, repo.Dir, added("one\ntwo\nthree\n"))
		head := commitTree(t, repo.Dir, tree{"f": fileOf(base), "newer": "one\ntwo\n3\n"})
		if got, err := repo.Undone(ctx, []string{start}, start, head); err != nil || len(got) > 0 {
			t.Fatalf("undone = %+v, err = %v; want a rename", got, err)
		}
		// A submodule has no size, and its commit is not here.
		testutil.Git(t, repo.Dir, "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("a", 40)+",sub")
		testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "submodule")
		if got, err := repo.Undone(ctx, []string{start}, start, testutil.Git(t, repo.Dir, "rev-parse", "HEAD")); err != nil || len(got) > 0 {
			t.Fatalf("undone beside a submodule = %+v, err = %v; want a rename", got, err)
		}
		id := testutil.Git(t, repo.Dir, "rev-parse", head+":f")
		if err := os.Remove(filepath.Join(repo.Dir, ".git", "objects", id[:2], id[2:])); err != nil {
			t.Fatal(err)
		}
		if got, err := repo.Undone(ctx, []string{start}, start, head); err == nil {
			t.Fatalf("undone = %+v and no error", got)
		}
	})
	t.Run("the working tree as the start", func(t *testing.T) {
		repo, _ := setup(t)
		commitTree(t, repo.Dir, f(base))
		person := commitTree(t, repo.Dir, added("one\n"))
		person2 := commitTree(t, repo.Dir, tree{"f": fileOf(two), "new": "one\n"})
		// The stage took one hunk back and deleted the file, committing neither.
		half := fileOf(lineEdit(two, map[int]string{10: "10"}))
		testutil.WriteFiles(t, repo.Dir, map[string]string{"f": half, "untracked": "u\n"})
		if err := os.Remove(filepath.Join(repo.Dir, "new")); err != nil {
			t.Fatal(err)
		}
		status := testutil.Git(t, repo.Dir, "status", "--porcelain")
		start, err := repo.WorktreeTree(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := testutil.Git(t, repo.Dir, "status", "--porcelain"); got != status {
			t.Fatalf("the checkout's index moved:\n%s\nwas\n%s", got, status)
		}
		if got := testutil.Git(t, repo.Dir, "ls-tree", "--name-only", start); got != "f\nuntracked" {
			t.Fatalf("the tree holds %q", got)
		}
		persons := []string{person, person2}
		same := commitTree(t, repo.Dir, tree{"f": half})
		if got, err := repo.Undone(ctx, persons, start, same); err != nil || len(got) > 0 {
			t.Fatalf("what the stage undid is held against the run: %+v, err = %v", got, err)
		}
		all := commitTree(t, repo.Dir, f(base))
		if got, err := repo.Undone(ctx, persons, start, all); err != nil || !slices.Equal(got, []UndoneChange{{Commit: person2, Path: "f"}}) {
			t.Fatalf("undone = %+v, err = %v; want the second hunk", got, err)
		}
	})
}

// What the implement stage undid stands; what it only touched does not go with it.
func TestUndoneSince(t *testing.T) {
	base := numbered(40)
	e := func(edits map[int]string) tree { return tree{"f": fileOf(lineEdit(base, edits))} }
	fn := func(body ...string) tree {
		return tree{"f": fileOf(slices.Insert(slices.Clone(base), 20, goFunc("p", body...)...))}
	}
	plain := tree{"f": fileOf(base)}
	with := func(content string) tree { return tree{"f": fileOf(base), "new": content} }
	two := e(map[int]string{10: "ten", 30: "thirty"})
	toml := func(inA, inB string) tree {
		return tree{"f.toml": "[a]\nx = 1\n" + inA + "\n[b]\ny = 2\n" + inB}
	}
	rows := func(top, end, q string) tree {
		return tree{"f.toml": "[p]\n" + top + "m = [\n  [true]\n]\n" + end + "\n[q]\nw = 3\n" + q}
	}
	list := func(a, b, z string) tree {
		return tree{"f.toml": "[a]\nlist = [\n  \"q\"]\n" + a + "\n[b]\ny = [\n  2\n]\n" + b + "\n[z]\nw = 3\n" + z}
	}
	for _, tc := range []struct {
		name                       string
		before, start, asked, head tree
		want                       bool
	}{
		{"the undo alone", plain, two, plain, plain, false},
		{"the undo, then an edit elsewhere", plain, two, plain, e(map[int]string{20: "x"}), false},
		{"one hunk undone, the other later", plain, two, e(map[int]string{30: "thirty"}), plain, true},
		{"one hunk undone and one edited, that one gone later", plain, two, e(map[int]string{30: "30!"}), plain, true},
		{"one hunk undone and one edited", plain, two, e(map[int]string{30: "30!"}), e(map[int]string{30: "30!!"}), false},
		{"a function edited, then deleted", plain, fn("  one()", "  two()"), fn("  one()", "  2()"), plain, true},
		{"a function edited, then put back", plain, fn("  one()", "  two()"), fn("  one()", "  2()"), fn("  one()", "  two()"), false},
		{"an undo half done, then finished", plain, fn("  one()", "  two()"), fn("  one()"), plain, true},
		{"a neighbour edited, then the hunk undone", plain, two, e(map[int]string{10: "ten", 11: "x", 30: "thirty"}), e(map[int]string{11: "x", 30: "thirty"}), true},
		{"a key moved to another section, then deleted", toml("", ""), toml("", "safe = true\n"), toml("safe = true\n", ""), toml("", ""), true},
		{"a key moved to another section, then an edit elsewhere", toml("", ""), toml("", "safe = true\n"), toml("safe = true\n", ""), toml("safe = true\nz = 3\n", ""), false},
		{"a key moved past a row of one word, then to another section", rows("", "", ""), rows("", "safe = true\n", ""), rows("safe = true\n", "", ""), rows("", "", "safe = true\n"), true},
		{"a key moved to a section after an array closed behind its last item, then to a third", list("", "", ""), list("safe = true\n", "", ""), list("", "safe = true\n", ""), list("", "", "safe = true\n"), true},
		{"a new file deleted", plain, with("one\n"), plain, plain, false},
		{"a new file edited, then deleted", plain, with("one\n"), with("two\n"), plain, true},
		{"a deleted file restored, then edited", with("one\n"), plain, with("one\n"), with("two\n"), false},
		{"a deleted file restored later", with("one\n"), plain, e(map[int]string{1: "x"}), with("one\n"), true},
		{"a binary file restored", with("a\x00"), with("b\x00"), with("a\x00"), with("a\x00"), false},
		{"a binary file changed, then restored", with("a\x00"), with("b\x00"), with("c\x00"), with("a\x00"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := setup(t)
			commitTree(t, repo.Dir, tc.before)
			start := commitTree(t, repo.Dir, tc.start)
			asked := commitTree(t, repo.Dir, tc.asked)
			head := commitTree(t, repo.Dir, tc.head)
			if got, err := repo.UndoneSince(t.Context(), []string{start}, start, asked, head); err != nil || (len(got) > 0) != tc.want {
				t.Fatalf("undone = %+v, err = %v; want %v", got, err, tc.want)
			}
		})
	}
}

// An earlier run's edit beside the person's line hides it at the start, until
// the implement stage takes that edit back.
func TestUndoneSinceCountsWhatAskedHas(t *testing.T) {
	repo, _ := setup(t)
	base := numbered(40)
	at := func(edits map[int]string) string {
		return commitTree(t, repo.Dir, tree{"f": fileOf(lineEdit(base, edits))})
	}
	at(nil)
	person := at(map[int]string{10: "ten"})
	start, asked, head := at(map[int]string{10: "ten", 11: "run"}), at(map[int]string{10: "ten", 20: "x"}), at(map[int]string{20: "x"})
	if got, err := repo.UndoneSince(t.Context(), []string{person}, start, asked, head); err != nil || len(got) != 1 {
		t.Fatalf("undone = %+v, err = %v; want the person's line", got, err)
	}
}

func TestUndoneNotOnTheBase(t *testing.T) {
	repo, _ := setup(t)
	dir := repo.Dir
	base := numbered(40)
	root := commitTree(t, dir, tree{"f": fileOf(base)})
	one := commitTree(t, dir, tree{"f": fileOf(lineEdit(base, map[int]string{10: "ten"}))})
	two := commitTree(t, dir, tree{"f": fileOf(lineEdit(base, map[int]string{10: "ten", 30: "thirty"}))})
	three := commitTree(t, dir, tree{"f": fileOf(lineEdit(base, map[int]string{10: "ten", 30: "thirty"})), "new": "n\n"})
	persons := []string{one, two, three}

	testutil.Git(t, dir, "checkout", "--quiet", "--detach", root)
	testutil.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "the base's own")
	testutil.Git(t, dir, "cherry-pick", one)
	// Picked, and changed since; the second's hunk came in another commit; the
	// third is not there.
	baseTip := commitTree(t, dir, tree{"f": fileOf(lineEdit(base, map[int]string{10: "ten more", 30: "thirty", 1: "0"}))})
	if got, err := repo.NotOn(ctx, persons, baseTip, three); err != nil || !slices.Equal(got, []string{three}) {
		t.Fatalf("not on the base = %q, err = %v; want %q", got, err, three)
	}
	if got, err := repo.NotOn(ctx, persons, root, three); err != nil || !slices.Equal(got, persons) {
		t.Fatalf("not on the root = %q, err = %v; want all", got, err)
	}
	if got, err := repo.NotOn(ctx, persons, three, three); err != nil || len(got) > 0 {
		t.Fatalf("not on their own branch = %q, err = %v", got, err)
	}
}

// A rebase can keep a commit and lose one of its hunks to the base's side of a
// conflict. "ten" is the person's line 10, and 30 is a hunk that comes along.
func TestUndonePartlyLostInARewrite(t *testing.T) {
	base := numbered(40)
	e := func(edits map[int]string) []string { return lineEdit(base, edits) }
	both := e(map[int]string{10: "ten", 30: "thirty"})
	inserted := slices.Insert(e(map[int]string{30: "thirty"}), 10, "new")
	cut := func(lines []string, from, to int) []string { return slices.Delete(slices.Clone(lines), from-1, to) }
	for _, tc := range []struct {
		name                          string
		theirs, base, carried, onward []string // onward is a later commit, or nil
		want                          bool
	}{
		{"both hunks kept", both, e(map[int]string{1: "0"}), e(map[int]string{1: "0", 10: "ten", 30: "thirty"}), nil, false},
		{"the base's side taken", both, e(map[int]string{10: "base"}), e(map[int]string{10: "base", 30: "thirty"}), nil, true},
		{"the base's side taken, other lines edited", both, e(map[int]string{10: "base"}), e(map[int]string{10: "base", 30: "thirty"}), e(map[int]string{10: "base", 20: "x", 30: "thirty"}), true},
		{"the two sides joined", both, e(map[int]string{10: "base"}), e(map[int]string{10: "base and ten", 30: "thirty"}), nil, false},
		{"the person's side taken", both, e(map[int]string{10: "base"}), both, nil, false},
		{"on the base already", both, e(map[int]string{10: "ten", 11: "base"}), e(map[int]string{10: "ten", 11: "base", 30: "thirty"}), nil, false},
		{"lost, then put back", both, e(map[int]string{10: "base"}), e(map[int]string{10: "base", 30: "thirty"}), both, false},
		{"the base took the line away", both, cut(base, 10, 10), cut(e(map[int]string{30: "thirty"}), 10, 10), nil, false},
		{"the base took the code away", both, cut(base, 5, 15), cut(e(map[int]string{30: "thirty"}), 5, 15), nil, false},
		{"the base rewrote around it (limit)", both, e(map[int]string{9: "b", 10: "base", 11: "b"}), e(map[int]string{9: "b", 10: "base", 11: "b", 30: "thirty"}), nil, false},
		{"an added line lost", inserted, slices.Insert(slices.Clone(base), 10, "base"), slices.Insert(e(map[int]string{30: "thirty"}), 10, "base"), nil, true},
		{"an added line and the base's both kept", inserted, slices.Insert(slices.Clone(base), 10, "base"), slices.Insert(e(map[int]string{30: "thirty"}), 10, "base", "new"), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, _ := setup(t)
			at := func(lines []string) string { return commitTree(t, repo.Dir, tree{"f": fileOf(lines)}) }
			root := at(base)
			theirs := at(tc.theirs)
			testutil.Git(t, repo.Dir, "checkout", "--quiet", "--detach", root)
			at(tc.base)
			carried := at(tc.carried)
			head := carried
			if tc.onward != nil {
				head = at(tc.onward)
			}
			got, err := repo.PartlyLost(t.Context(), map[string][]string{theirs: {carried}}, theirs, head)
			if want := []UndoneChange{{Commit: theirs, Path: "f"}}; err != nil || len(got) > 0 != tc.want || tc.want && !slices.Equal(got, want) {
				t.Fatalf("partly lost = %+v, err = %v; want %v", got, err, tc.want)
			}
		})
	}
	t.Run("the person's own later commit replaced it", func(t *testing.T) {
		repo, _ := setup(t)
		at := func(edits map[int]string) string { return commitTree(t, repo.Dir, tree{"f": fileOf(e(edits))}) }
		root := at(nil)
		one, two := at(map[int]string{10: "ten", 30: "thirty"}), at(map[int]string{10: "TEN", 30: "thirty"})
		testutil.Git(t, repo.Dir, "checkout", "--quiet", "--detach", root)
		at(map[int]string{10: "base"})
		one2, two2 := at(map[int]string{10: "base", 30: "thirty"}), at(map[int]string{10: "TEN", 30: "thirty"})
		if got, err := repo.PartlyLost(t.Context(), map[string][]string{one: {one2}, two: {two2}}, two, two2); err != nil || len(got) > 0 {
			t.Fatalf("partly lost = %+v, err = %v; want nothing", got, err)
		}
	})
}

// A path is the base's to remove only where a branch that had it merged that.
func TestUndoneRemovedOnTheBase(t *testing.T) {
	repo, _ := setup(t)
	dir := repo.Dir
	root := commitTree(t, dir, tree{"f": "f\n", "g": "g\n"})
	start := commitTree(t, dir, tree{"f": "F\n", "g": "g\n", "run": "r\n"})
	testutil.Git(t, dir, "checkout", "--quiet", "--detach", root)
	base := commitTree(t, dir, tree{"g": "g\n"})
	testutil.Git(t, dir, "checkout", "--quiet", "--detach", start)
	testutil.Git(t, dir, "merge", "--quiet", "-s", "ours", "--no-edit", base)
	merged := commitTree(t, dir, tree{"g": "g\n"})
	if got, err := repo.RemovedOn(t.Context(), base, start, merged); err != nil || len(got) != 1 || !got["f"] {
		t.Fatalf("removed = %v, err = %v; want f, and not the branch's own file", got, err)
	}
	if got, err := repo.RemovedOn(t.Context(), base, start, start); err != nil || len(got) > 0 {
		t.Fatalf("removed without the merge = %v, err = %v", got, err)
	}
}

// A long list on one busy file is the check's worst case, and it shares the
// push's two minutes.
func TestUndoneIsQuickOnALongList(t *testing.T) {
	repo, _ := setup(t)
	lines := numbered(5000)
	files := func() tree {
		out := tree{"f": fileOf(lines)}
		for i := range 20 {
			out[fmt.Sprintf("other%d", i)] = lines[i] + "\n"
		}
		return out
	}
	commitTree(t, repo.Dir, files())
	var persons []string
	for i := range 60 {
		for j := range 5 {
			lines[(i*83+j*7)%5000] = fmt.Sprintf("edit %d.%d", i, j)
		}
		persons = append(persons, commitTree(t, repo.Dir, files()))
	}
	start := persons[59]
	lines[59*83%5000] = "undone"
	lines[(30*83)%5000] = strconv.Itoa(30*83%5000 + 1)
	head := commitTree(t, repo.Dir, files())
	began := time.Now()
	got, err := repo.Undone(ctx, persons, start, head)
	took := time.Since(began)
	t.Logf("60 commits: %s", took)
	if err != nil || len(got) == 0 || got[0].Commit != persons[30] {
		t.Fatalf("undone = %+v, err = %v; want commit 30 first", got, err)
	}
	if took > 30*time.Second {
		t.Fatalf("the check took %s", took)
	}

	// The file gone, and many written: each may be where its lines went.
	gone := tree{}
	for i := range 1000 {
		gone[fmt.Sprintf("d%d/new%d", i%50, i)] = strings.Repeat(fmt.Sprintf("line %d\n", i), 200)
	}
	head = commitTree(t, repo.Dir, gone)
	began = time.Now()
	got, err = repo.Undone(ctx, persons, start, head)
	took = time.Since(began)
	t.Logf("60 commits, the file gone: %s", took)
	if err != nil || len(got) == 0 || !got[0].Gone {
		t.Fatalf("undone = %+v, err = %v; want the file's commits", got, err)
	}
	if took > 30*time.Second {
		t.Fatalf("the check took %s", took)
	}
}

// A hunk that is gone is known to be from its least context: one that widened
// to the whole file took minutes on a rewritten lockfile. Each wider context
// allocates its blocks, so the count shows it.
func TestUndoneLooksOnceForAHunkThatIsGone(t *testing.T) {
	const n = 60000
	from, to := numbered(n), numbered(n)
	to[n/2] = "theirs"
	was, theirs, now := newText([]byte(fileOf(from))), newText([]byte(fileOf(to))), newText([]byte("rewritten\n"))
	h := hunk{oldAt: n / 2, oldN: 1, newAt: n / 2, newN: 1}
	if _, ok := h.place(was, theirs, theirs, false, math.MaxInt); !ok {
		t.Fatal("the hunk is not in place in its own file")
	}
	if allocs := testing.AllocsPerRun(1, func() {
		if _, ok := h.place(was, theirs, now, false, math.MaxInt); ok {
			t.Error("the hunk is in place in a file without it")
		}
	}); allocs > 10 {
		t.Fatalf("%v allocations for a hunk that is gone, want those of one context", allocs)
	}
}
