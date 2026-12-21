package config

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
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

// TestDropRetiredGradesWalksFirst: a merge key whose mapping holds itself,
// inside the grades and used nowhere else, passes yaml.v3's decode and needs
// no inlining; the walk before the inliner is what refuses it, so the fold
// never cuts it out and hands on a file that loads.
func TestDropRetiredGradesWalksFirst(t *testing.T) {
	doc := []byte("model_grades: &b {k: {k: 1, <<: *b}}\nversion: 1\n")
	if _, dropped, err := dropRetiredGradesBytes(doc, "model_grades"); !errors.Is(err, yamledit.ErrAliasCycle) || dropped {
		t.Errorf("dropped=%v err=%v, want the walk's cycle refusal", dropped, err)
	}
}

// TestDropRetiredGradesRefusesAnAliasItCannotWriteOut: an anchor in the grades
// the rest uses ten times passes the walk (finite, within its budget) but
// copies past the inliner's; the inliner's refusal is the fold's answer, never
// a block cut with the rest half inlined.
func TestDropRetiredGradesRefusesAnAliasItCannotWriteOut(t *testing.T) {
	doc := []byte(bigAnchorUsedOutside("model_grades: &b "))
	if _, dropped, err := dropRetiredGradesBytes(doc, "model_grades"); !errors.Is(err, yamledit.ErrAliasBudget) || dropped {
		t.Errorf("dropped=%v err=%v, want the inliner's budget refusal", dropped, err)
	}
}

// bigAnchorUsedOutside is head followed by a 600-key mapping, then ten uses of
// its anchor b outside it: about 12000 copied nodes.
func bigAnchorUsedOutside(head string) string {
	var b strings.Builder
	b.WriteString(head + "{")
	for i := range 600 {
		fmt.Fprintf(&b, "k%d: v, ", i)
	}
	b.WriteString("z: v}\n")
	for i := range 10 {
		fmt.Fprintf(&b, "u%d: *b\n", i)
	}
	return b.String()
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

// unhashableKeys are documents yaml.v3's decode into `any` panics on (a list
// as a mapping key, reached through a merge key) instead of answering an
// error.
var unhashableKeys = map[string]string{
	"merged list key": "a: {1: 2, <<: {? [x]: 1}}\n",
	"budget list key": "budget: {<<: [x, -3], test: {test: x, true: !custom v}, ? [a]: x}\n",
}

// TestUnhashableKeysAreRefusedNotAPanic: every reader of a repository file
// answers a refusal, never a panic that takes the process down.
func TestUnhashableKeysAreRefusedNotAPanic(t *testing.T) {
	for name, doc := range unhashableKeys {
		t.Run(name, func(t *testing.T) {
			if _, _, ps := Resolve([]byte(liftFileHead+doc), nil); len(ps) == 0 {
				t.Error("Resolve accepted it")
			}
			if _, ok := RepoOf([]byte(liftFileHead + doc)); ok {
				t.Error("RepoOf accepted it")
			}
			if _, err := PolicyOf([]byte(liftFileHead + doc)); err == nil && strings.HasPrefix(doc, "budget") {
				t.Error("PolicyOf accepted it")
			}
		})
	}
}

// TestALargeMappingIsReadInLinearTime: a file with one mapping of 60000 keys
// (under the expansion budget) is read as fast as its size allows. A probe
// that decodes it into `any` checks every pair of keys for a duplicate, which
// takes minutes on a 1.5 MB file: a read that cheap a file must not make slow.
func TestALargeMappingIsReadInLinearTime(t *testing.T) {
	var b strings.Builder
	b.WriteString(liftFileHead + "x:\n")
	for i := range 60000 {
		fmt.Fprintf(&b, "  k%d: v\n", i)
	}
	data := []byte(b.String())
	within(t, "RepoOf", 2*time.Second, func() { RepoOf(data) })
	within(t, "Resolve", 2*time.Second, func() { Resolve(data, nil) })
}
