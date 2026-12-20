package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// hostileMerges are documents yaml.v3's own decode accepts (it skips a merged
// key the mapping sets itself) whose merge keys a reader that expands them
// follows forever, or into billions of nodes.
func hostileMerges() map[string]string {
	bomb := "l0: &l0 {v: 0}\n"
	for i := 1; i <= 8; i++ {
		bomb += fmt.Sprintf("l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("{v: 0, <<: {v: *l%d}}, ", i-1), 10), ", "))
	}
	return map[string]string{
		"merge cycle":          "a: &b {k: {k: 1, <<: *b}}\n",
		"merge cycle in a seq": "a: [&b {k3: {k3: true, <<: *b}}]\n",
		"merge bomb":           bomb,
	}
}

// within fails t when f takes longer than d; a hang is killed by the test
// binary's own timeout, a stack overflow by the runtime.
func within(t *testing.T, name string, d time.Duration, f func()) {
	t.Helper()
	start := time.Now()
	f()
	if took := time.Since(start); took > d {
		t.Errorf("%s: took %s", name, took)
	}
}

// TestResolveRefusesHostileMerges: every repository-file read builds the
// merged tree, so a merge cycle or a merge bomb is refused fast.
func TestResolveRefusesHostileMerges(t *testing.T) {
	for name, doc := range hostileMerges() {
		within(t, name, 2*time.Second, func() {
			if _, _, ps := Resolve([]byte(liftFileHead+doc), nil); len(ps) == 0 {
				t.Errorf("%s: accepted", name)
			} else if !strings.Contains(ps[0].Message, "alias") {
				t.Errorf("%s: refused as %q, which does not name the alias", name, ps[0].Message)
			}
		})
	}
}

// TestNodeTreeRefusesHostileMergesOnItsOwn: the tree walk is safe without the
// check docTree runs first, for a mapping and for a sequence (plainNode).
func TestNodeTreeRefusesHostileMergesOnItsOwn(t *testing.T) {
	for name, doc := range hostileMerges() {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(doc), &n); err != nil {
			t.Fatal(err)
		}
		within(t, name, 2*time.Second, func() {
			if _, p := nodeTree("", n.Content[0]); p == nil {
				t.Errorf("%s: accepted", name)
			}
		})
	}
}

// TestStrictDecodeRefusesHostileMerges: the policy block's strict decode
// expands its aliases first, and refuses what would not end.
func TestStrictDecodeRefusesHostileMerges(t *testing.T) {
	for name, doc := range hostileMerges() {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(doc), &n); err != nil {
			t.Fatal(err)
		}
		within(t, name, 2*time.Second, func() {
			var v any
			if strictDecode(n.Content[0], &v) == nil {
				t.Errorf("%s: accepted", name)
			}
		})
	}
}

// TestResolveKeepsHeavyFiniteReuse: a file that merges one anchor into many
// workflows, and anchors that use anchors, resolves to what the same file
// written out does.
func TestResolveKeepsHeavyFiniteReuse(t *testing.T) {
	var withAnchors, writtenOut strings.Builder
	withAnchors.WriteString(liftFileHead + "workflows:\n  w0: &wf\n    commands: &cmds {build: b, test: t}\n")
	writtenOut.WriteString(liftFileHead + "workflows:\n  w0:\n    commands: {build: b, test: t}\n")
	for i := 1; i < 40; i++ {
		fmt.Fprintf(&withAnchors, "  w%d:\n    <<: *wf\n    commands: *cmds\n", i)
		fmt.Fprintf(&writtenOut, "  w%d:\n    commands: {build: b, test: t}\n", i)
	}
	a, _, psA := Resolve([]byte(withAnchors.String()), nil)
	b, _, psB := Resolve([]byte(writtenOut.String()), nil)
	if len(psA) > 0 || len(psB) > 0 {
		t.Fatalf("refused: with anchors %v, written out %v", psA, psB)
	}
	if !reflect.DeepEqual(a.Workflows, b.Workflows) || len(a.Workflows) != 40 {
		t.Errorf("the two files resolve differently")
	}
}

// TestDropRetiredGradesProbesFirst: a cycle yaml.v3 refuses, held inside the
// grades and used nowhere else, is left for the strict decode to refuse: the
// fold does not cut it out and hand on a file that then loads.
func TestDropRetiredGradesProbesFirst(t *testing.T) {
	out, dropped, err := dropRetiredGradesBytes([]byte("model_grades: &x {a: *x}\nversion: 1\n"), "model_grades")
	if dropped || err != nil || !strings.Contains(string(out), "model_grades") {
		t.Errorf("dropped=%v err=%v: the fold cut a block yaml.v3 refuses", dropped, err)
	}
}

// TestDropRetiredGradesRefusesAnAliasItCannotWriteOut: a merge key whose
// mapping holds itself passes yaml.v3's decode; the inliner's refusal is the
// fold's answer, never a block cut with the rest half inlined.
func TestDropRetiredGradesRefusesAnAliasItCannotWriteOut(t *testing.T) {
	doc := []byte("model_grades: &b {k: {k: 1, <<: *b}}\nzzz: *b\n")
	var probe any
	if err := yaml.Unmarshal(doc, &probe); err != nil {
		t.Fatalf("the fixture must pass yaml.v3's own decode: %v", err)
	}
	if _, dropped, err := dropRetiredGradesBytes(doc, "model_grades"); err == nil || dropped {
		t.Errorf("dropped=%v err=%v, want the inliner's refusal", dropped, err)
	}
}

// TestHostileMergesRefusedBeforeExpanding: docTree and strictDecode walk the
// aliases before they expand or copy anything, so a bomb costs a walk, not a
// million-node tree on the way to its refusal.
func TestHostileMergesRefusedBeforeExpanding(t *testing.T) {
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(hostileMerges()["merge bomb"]), &n); err != nil {
		t.Fatal(err)
	}
	const most = 20000
	if a := testing.AllocsPerRun(1, func() { docTree(&n) }); a > most {
		t.Errorf("docTree allocated %.0f times on its way to the refusal, want under %d", a, most)
	}
	if a := testing.AllocsPerRun(1, func() {
		var v any
		_ = strictDecode(n.Content[0], &v)
	}); a > most {
		t.Errorf("strictDecode allocated %.0f times on its way to the refusal, want under %d", a, most)
	}
}
