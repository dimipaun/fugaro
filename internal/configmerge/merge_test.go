package configmerge

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestDifferentKeysMerge(t *testing.T) {
	base := "a: 1\nb: 1\n"
	ours := "a: 2\nb: 1\n"
	theirs := "a: 1\nb: 3\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}
	if got := doc(t, res.Merged); got["a"] != "2" || got["b"] != "3" {
		t.Fatalf("merged: %s", res.Merged)
	}
}

func TestSameKeySameValueMerges(t *testing.T) {
	base := "a: 1\n"
	ours := "a: 2\n"
	theirs := "a: 2\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}
	if got := doc(t, res.Merged); got["a"] != "2" {
		t.Fatalf("merged: %s", res.Merged)
	}
}

func TestSameKeyDifferentValuesConflicts(t *testing.T) {
	base := "a: 1\n"
	ours := "a: 2\n"
	theirs := "a: 3\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 1 {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}
	c := res.Conflicts[0]
	if c.Key() != "a" || c.Base != "1" || c.Ours != "2" || c.Theirs != "3" {
		t.Fatalf("conflict: %+v", c)
	}
	// The merged document still keeps ours, so a caller that shows it is
	// showing something valid.
	if got := doc(t, res.Merged); got["a"] != "2" {
		t.Fatalf("merged: %s", res.Merged)
	}
}

func TestDeleteAgainstEditConflicts(t *testing.T) {
	base := "a: 1\nb: 1\n"
	ours := "b: 1\n"
	theirs := "a: 2\nb: 1\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0].Key() != "a" {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}
	if res.Conflicts[0].Ours != "" || res.Conflicts[0].Theirs != "2" {
		t.Fatalf("conflict: %+v", res.Conflicts[0])
	}
}

// A key a side holds as an explicit null or an empty string must not read as a
// key the side does not hold: the empty string is the absent-key marker.
func TestExplicitEmptyValueIsNotAnAbsentKey(t *testing.T) {
	cases := []struct {
		name                           string
		base, ours, theirs             string
		baseText, oursText, theirsText string
	}{
		{"null against a delete", "a: 1\nb: 1\n", "a:\nb: 1\n", "b: 1\n", "1", "null", ""},
		{"empty string against a delete", "a: 1\nb: 1\n", "a: \"\"\nb: 1\n", "b: 1\n", "1", `""`, ""},
		{"a delete against null", "a: 1\nb: 1\n", "b: 1\n", "a:\nb: 1\n", "1", "", "null"},
		{"a null base against an edit and a delete", "a:\nb: 1\n", "a: 1\nb: 1\n", "b: 1\n", "null", "1", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Merge3([]byte(tc.base), []byte(tc.ours), []byte(tc.theirs))
			if err != nil {
				t.Fatalf("Merge3: %v", err)
			}
			if len(res.Conflicts) != 1 || res.Conflicts[0].Key() != "a" {
				t.Fatalf("conflicts: %+v", res.Conflicts)
			}
			c := res.Conflicts[0]
			if c.Base != tc.baseText || c.Ours != tc.oursText || c.Theirs != tc.theirsText {
				t.Fatalf("conflict: %+v", c)
			}
			// The merged document stays valid YAML with ours' value in place.
			doc(t, res.Merged)
		})
	}
}

func TestDiffRendersAnExplicitNull(t *testing.T) {
	changes, err := Diff([]byte("a: 1\n"), []byte("a:\n"))
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if len(changes) != 1 || changes[0].Base != "1" || changes[0].Ours != "null" {
		t.Fatalf("changes: %+v", changes)
	}
}

func TestDeletionMerges(t *testing.T) {
	base := "a: 1\nb: 1\n"
	ours := "a: 1\n"
	theirs := "a: 1\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}
	if got := doc(t, res.Merged); len(got) != 1 || got["a"] != "1" {
		t.Fatalf("merged: %s", res.Merged)
	}
}

func TestListIsOneValue(t *testing.T) {
	base := "a:\n  - x\n"
	ours := "a:\n  - x\n  - y\n"
	theirs := "a:\n  - x\n  - z\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 1 {
		t.Fatalf("a list changed on both sides is one conflict: %+v", res.Conflicts)
	}
	// A list changed on one side only takes that side whole.
	one, err := Merge3([]byte(base), []byte(ours), []byte(base))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(one.Conflicts) != 0 {
		t.Fatalf("conflicts: %+v", one.Conflicts)
	}
	var out struct {
		A []string `yaml:"a"`
	}
	if err := yaml.Unmarshal(one.Merged, &out); err != nil {
		t.Fatalf("merged is not valid YAML: %v", err)
	}
	if len(out.A) != 2 || out.A[1] != "y" {
		t.Fatalf("merged: %s", one.Merged)
	}
}

func TestNestedKeysMerge(t *testing.T) {
	base := "budget:\n  firebase_project: p\n  mode: warn\n"
	ours := "budget:\n  firebase_project: p\n  mode: enforce\n"
	theirs := "budget:\n  firebase_project: q\n  mode: warn\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 0 {
		t.Fatalf("different sub-keys merge: %+v", res.Conflicts)
	}
	var out struct {
		Budget struct {
			FirebaseProject string `yaml:"firebase_project"`
			Mode            string `yaml:"mode"`
		} `yaml:"budget"`
	}
	if err := yaml.Unmarshal(res.Merged, &out); err != nil {
		t.Fatalf("merged is not valid YAML: %v", err)
	}
	if out.Budget.FirebaseProject != "q" || out.Budget.Mode != "enforce" {
		t.Fatalf("merged: %s", res.Merged)
	}
}

func TestCommentsAndOrderKept(t *testing.T) {
	base := "a: 1\nb: 1\n"
	ours := "# why a\n# second line\na: 1\nb: 1\n"
	theirs := "a: 1\nb: 2\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	got := string(res.Merged)
	if !strings.Contains(got, "# why a") || !strings.Contains(got, "# second line") {
		t.Fatalf("comments lost: %s", got)
	}
	if strings.Index(got, "a:") > strings.Index(got, "b:") {
		t.Fatalf("order lost: %s", got)
	}
	if !strings.HasSuffix(got, "b: 2\n") {
		t.Fatalf("theirs' change lost: %s", got)
	}
}

func TestAliasesRefused(t *testing.T) {
	cases := map[string]string{
		"anchor":    "a: &x 1\nb: *x\n",
		"merge key": "base: &b\n  a: 1\nout:\n  <<: *b\n",
		"tag":       "a: !!str 1\n",
		"repeated":  "a: 1\na: 2\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Merge3([]byte(doc), []byte("a: 1\n"), []byte("a: 1\n")); err == nil {
				t.Fatal("expected a refusal")
			}
		})
	}
}

func TestMerge3RefusesAMissingDocument(t *testing.T) {
	// A nil document is a caller that passed nothing, not a document a side
	// does not hold: it is refused by name, never dereferenced.
	for _, which := range []string{"base", "ours", "theirs"} {
		t.Run(which, func(t *testing.T) {
			base, ours, theirs := []byte("a: 1\n"), []byte("a: 1\n"), []byte("a: 1\n")
			switch which {
			case "base":
				base = nil
			case "ours":
				ours = nil
			case "theirs":
				theirs = nil
			}
			if _, err := Merge3(base, ours, theirs); err == nil || !strings.Contains(err.Error(), which) {
				t.Fatalf("expected a refusal naming %s, got %v", which, err)
			}
		})
	}
}

func TestResolveOursAndTheirs(t *testing.T) {
	base := "a: 1\nb: 1\n"
	ours := "a: 2\nb: 4\n"
	theirs := "a: 3\nb: 5\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 2 {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}

	allTheirs, err := Resolve(res, Resolution{All: SideTheirs})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := doc(t, allTheirs); got["a"] != "3" || got["b"] != "5" {
		t.Fatalf("all theirs: %s", allTheirs)
	}

	one, err := Resolve(res, Resolution{Keys: map[string]Side{"a": SideOurs, "b": SideTheirs}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := doc(t, one); got["a"] != "2" || got["b"] != "5" {
		t.Fatalf("per key: %s", one)
	}
}

func TestDottedKeyIsNotAmbiguous(t *testing.T) {
	base := "a:\n  b: 1\n\"a.b\": 1\n"
	ours := "a:\n  b: 2\n\"a.b\": 2\n"
	theirs := "a:\n  b: 3\n\"a.b\": 3\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if len(res.Conflicts) != 2 {
		t.Fatalf("conflicts: %+v", res.Conflicts)
	}
	keys := map[string]bool{}
	for _, c := range res.Conflicts {
		keys[c.Key()] = true
	}
	if !keys["a.b"] || !keys[`a\.b`] {
		t.Fatalf("the nested a->b and the literal key a.b must spell differently: %+v", res.Conflicts)
	}
	// Naming one spelling settles only that key; the other stays unresolved.
	if _, err := Resolve(res, Resolution{Keys: map[string]Side{"a.b": SideOurs}}); err == nil ||
		!strings.Contains(err.Error(), `a\.b`) {
		t.Fatalf("resolving the nested key must leave the literal one unresolved: %v", err)
	}
	both, err := Resolve(res, Resolution{Keys: map[string]Side{"a.b": SideOurs, `a\.b`: SideTheirs}})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var out struct {
		A struct {
			B string `yaml:"b"`
		} `yaml:"a"`
		Dot string `yaml:"a.b"`
	}
	if err := yaml.Unmarshal(both, &out); err != nil {
		t.Fatalf("merged is not valid YAML: %v", err)
	}
	if out.A.B != "2" || out.Dot != "3" {
		t.Fatalf("each key took its own side: %s", both)
	}
}

func TestResolveRefusesAnUnresolvedConflict(t *testing.T) {
	base := "a: 1\nb: 1\n"
	ours := "a: 2\nb: 4\n"
	theirs := "a: 3\nb: 5\n"

	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	if _, err := Resolve(res, Resolution{Keys: map[string]Side{"a": SideOurs}}); err == nil ||
		!strings.Contains(err.Error(), "b") {
		t.Fatalf("expected a refusal naming b, got %v", err)
	}
}

func TestDiffIsKeyLevel(t *testing.T) {
	base := "a: 1\nb:\n  c: 1\n  d: 1\ngone: 1\n"
	ours := "a: 2\nb:\n  c: 1\n  d: 2\nadded: 1\n"

	changes, err := Diff([]byte(base), []byte(ours))
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	got := map[string]Change{}
	for _, c := range changes {
		got[c.Key()] = c
	}
	if len(got) != 4 {
		t.Fatalf("changes: %+v", changes)
	}
	if c := got["a"]; c.Kind != ChangeChanged || c.Base != "1" || c.Ours != "2" {
		t.Fatalf("a: %+v", c)
	}
	if c := got["b.d"]; c.Kind != ChangeChanged || c.Ours != "2" {
		t.Fatalf("b.d: %+v", c)
	}
	if c := got["added"]; c.Kind != ChangeAdded || c.Base != "" {
		t.Fatalf("added: %+v", c)
	}
	if c := got["gone"]; c.Kind != ChangeRemoved || c.Ours != "" {
		t.Fatalf("gone: %+v", c)
	}
}

func TestDiffIsEmptyForTheSameDocument(t *testing.T) {
	changes, err := Diff([]byte("a: 1\n"), []byte("a: 1\n"))
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("changes: %+v", changes)
	}
}

// doc reads a merged document back into a flat map of its top-level scalars.
func doc(t *testing.T, data []byte) map[string]string {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatalf("merged is not valid YAML: %v\n%s", err, data)
	}
	out := map[string]string{}
	for k, v := range m {
		if v == nil {
			out[k] = ""
			continue
		}
		out[k] = fmt.Sprint(v)
	}
	return out
}

// TestMergeKeepsAFoldedValue: yaml re-emits a keep-folded scalar holding a
// tab and a more-indented line with a different value; the merge must not.
func TestMergeKeepsAFoldedValue(t *testing.T) {
	theirs := "a: 1\nb: >+\n  first\n    deeper2\n  \tTAB\n"
	var want map[string]any
	if err := yaml.Unmarshal([]byte(theirs), &want); err != nil {
		t.Fatal(err)
	}
	res, err := Merge3([]byte("a: 1\n"), []byte("a: 2\n"), []byte(theirs))
	if err != nil {
		t.Fatalf("Merge3: %v", err)
	}
	var got map[string]any
	if err := yaml.Unmarshal(res.Merged, &got); err != nil || got["b"] != want["b"] || got["a"] != 2 {
		t.Errorf("merged b = %q, want %q (%v):\n%s", got["b"], want["b"], err, res.Merged)
	}
	out, err := Resolve(res, Resolution{All: SideOurs})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got = nil
	if err := yaml.Unmarshal(out, &got); err != nil || got["b"] != want["b"] {
		t.Errorf("resolved b = %q, want %q (%v):\n%s", got["b"], want["b"], err, out)
	}
}

// TestMergeRefusesAValueNoRenderKeeps: a document yaml re-emits with another
// value even written literal is refused, not merged with the value changed.
func TestMergeRefusesAValueNoRenderKeeps(t *testing.T) {
	base := "registry_host: r\nscheduler_region: us-east5\n# note\nmax_parallel: 20\nname: belong\nzz_bs1: >-\n  first\n  alpha2\n\n\nversion: 3\nzz_fold: >\n    folded\n    text\nregion: us-east5\nzz_endbs: |+2\n  first\n  \tTAB\n\n\n# after zz_endbs\n\n"
	theirs := strings.Replace(base, "max_parallel: 20", "max_parallel: 30", 1)
	ours := strings.Replace(base, "us-east5\n# note", "us-west1\n# note", 1)
	res, err := Merge3([]byte(base), []byte(ours), []byte(theirs))
	if err == nil || !strings.Contains(err.Error(), "would not read back") {
		t.Errorf("Merge3 = %v, want a refusal:\n%s", err, res.Merged)
	}
}

// TestMarshalKeepsABlockScalarItemThatStartsBlank: yaml writes a block scalar
// that starts with a space or a blank line, as a list item, with an indent
// that reads back as another value. The file is rendered, not refused.
func TestMarshalKeepsABlockScalarItemThatStartsBlank(t *testing.T) {
	for name, in := range map[string]string{
		"a leading space":         "preflight:\n  - |1\n     echo hi\nengines: {a: 1}\n",
		"a leading blank line":    "preflight:\n  - |\n\n    echo hi\nengines: {a: 1}\n",
		"a folded, leading space": "preflight:\n  - >1\n     echo hi\n     there\nengines: {a: 1}\n",
	} {
		var doc yaml.Node
		var want, got any
		if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
			t.Fatal(err)
		}
		if err := doc.Decode(&want); err != nil {
			t.Fatal(err)
		}
		out, err := Marshal(&doc)
		if err != nil {
			t.Errorf("%s: Marshal: %v", name, err)
			continue
		}
		if err := yaml.Unmarshal(out, &got); err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: reads back as %v, want %v (%v):\n%s", name, got, want, err, out)
		}
	}
}

// TestMarshalAndReadsAsRefuseHostileYAML: an alias cycle, an alias bomb (a few
// hundred bytes, a million nodes) and a key yaml.v3 panics on are answered
// quickly, never a crash or an expansion.
func TestMarshalAndReadsAsRefuseHostileYAML(t *testing.T) {
	bomb := "l0: &l0 [x, x, x, x, x, x, x, x, x, x]\n"
	for i := 1; i <= 6; i++ {
		bomb += fmt.Sprintf("l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*l%d, ", i-1), 10), ", "))
	}
	for name, in := range map[string]string{
		"bomb":            bomb,
		"cycle":           "a: &b {k: {k: 1, <<: *b}}\n",
		"merged list key": "a: {1: 2, <<: {? [x]: 1}}\n",
	} {
		var doc yaml.Node
		if err := yaml.Unmarshal([]byte(in), &doc); err != nil {
			t.Fatal(err)
		}
		const most = 20000
		if a := testing.AllocsPerRun(1, func() { _, _ = Marshal(&doc) }); a > most {
			t.Errorf("%s: Marshal allocated %.0f times, want under %d", name, a, most)
		}
		if a := testing.AllocsPerRun(1, func() {
			if readsAs([]byte(in), nil) {
				t.Errorf("%s: read as a null", name)
			}
		}); a > most {
			t.Errorf("%s: readsAs allocated %.0f times, want under %d", name, a, most)
		}
	}
	start := time.Now()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(bomb), &doc); err != nil {
		t.Fatal(err)
	}
	if _, err := Marshal(&doc); err == nil {
		t.Error("Marshal rendered an alias bomb")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %s", d)
	}
}
