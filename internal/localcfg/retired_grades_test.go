package localcfg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// TestRetiredGradesSurviveAWriteWithAnAlias: the retired block is written back
// as plain values, so an alias to an anchor elsewhere in the file still reads
// on the next Parse.
func TestRetiredGradesSurviveAWriteWithAnAlias(t *testing.T) {
	doc := strings.Replace(sample, "gcp_project: ", "gcp_project: &gp ", 1) +
		"model_grades:\n  strong: {model: *gp}\n"
	c, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("the fixture does not read: %v", err)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatalf("the written file does not read back: %v\n%s", err, out)
	}
	if again.retiredGrades == nil {
		t.Errorf("the write lost the retired grades:\n%s", out)
	}
}

// TestALoadedConfigCarriesNoRetiredGrades: the config a project file loads
// into (ParseJoined) holds no model_grades, so what a publish writes from it
// never carries the block, even before fugaro update takes it out of the file.
func TestALoadedConfigCarriesNoRetiredGrades(t *testing.T) {
	c, err := ParseJoined([]byte(sample + "model_grades:\n  strong: {model: anthropic/claude-sonnet-5.5}\n"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "model_grades") {
		t.Errorf("the project part carries model_grades:\n%s", out)
	}
}

// TestRetiredFoldsKeepAnAnchorTheRestUses: an anchor defined inside a block
// the fold drops and used elsewhere still reads, for the retired grades and
// the retired escalation keys alike.
func TestRetiredFoldsKeepAnAnchorTheRestUses(t *testing.T) {
	for name, tail := range map[string]string{
		"model_grades": "model_grades:\n  strong: {model: &gp my-project}\n",
		"escalation":   "escalation:\n  r2_coder: &gp my-project\n",
	} {
		doc := tail + strings.Replace(sample, "gcp_project: my-project", "gcp_project: *gp", 1)
		c, err := Parse([]byte(doc))
		if err != nil {
			t.Errorf("%s: the file does not read: %v", name, err)
			continue
		}
		if c.GCPProject != "my-project" {
			t.Errorf("%s: gcp_project = %q, want the anchor's value", name, c.GCPProject)
		}
	}
}

// TestRetiredFoldsRefuseHostileAliases: a local config whose folded block
// (model_grades, or a retired escalation key) holds an alias cycle or an alias
// bomb is refused quickly, never a crash or an expansion.
func TestRetiredFoldsRefuseHostileAliases(t *testing.T) {
	bomb := func(block string) string {
		s := block + "\n  l0: &l0 [x, x, x, x, x, x, x, x, x, x]\n"
		for i := 1; i <= 6; i++ {
			s += fmt.Sprintf("  l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*l%d, ", i-1), 10), ", "))
		}
		return s + "zzz: *l6\n"
	}
	for name, doc := range map[string]string{
		"grades cycle":     "model_grades: &x\n  a: *x\nzzz: *x\n",
		"grades bomb":      bomb("model_grades:"),
		"escalation cycle": "escalation:\n  r2_coder: &x\n    a: *x\nzzz: *x\n",
		"escalation bomb":  strings.Replace(bomb("escalation:\n  r2_coder:"), "\n  l", "\n    l", -1),
	} {
		start := time.Now()
		if _, err := Parse([]byte(sample + doc)); err == nil {
			t.Errorf("%s: the file was accepted", name)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: took %s", name, d)
		}
	}
}

// TestRetiredFoldsWalkFirst: a merge key whose mapping holds itself, inside a
// folded block and used nowhere else, passes yaml.v3's decode and needs no
// inlining; the walk before the inliner refuses it, so the fold never cuts it
// out and hands on a file that loads.
func TestRetiredFoldsWalkFirst(t *testing.T) {
	if _, block, err := foldRetiredGrades([]byte("model_grades: &b {k: {k: 1, <<: *b}}\nversion: 1\n")); block != nil || !errors.Is(err, yamledit.ErrAliasCycle) {
		t.Errorf("grades: block=%v err=%v, want the walk's cycle refusal", block != nil, err)
	}
	if _, dropped, err := foldRetiredEscalation([]byte("escalation:\n  r2_coder: &b {k: {k: 1, <<: *b}}\nversion: 1\n")); dropped || !errors.Is(err, yamledit.ErrAliasCycle) {
		t.Errorf("escalation: dropped=%v err=%v, want the walk's cycle refusal", dropped, err)
	}
}

// TestRetiredFoldsRefuseAnAliasTheyCannotWriteOut: an anchor in a folded block
// the rest uses ten times passes the walk but copies past the inliner's
// budget; that refusal is the fold's answer, and Parse says what is wrong with
// the file in one line, for the walk's refusal too.
func TestRetiredFoldsRefuseAnAliasTheyCannotWriteOut(t *testing.T) {
	big := func(head string) string {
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
	if _, _, err := foldRetiredGrades([]byte(big("model_grades: &b "))); !errors.Is(err, yamledit.ErrAliasBudget) {
		t.Errorf("grades: %v, want the inliner's budget refusal", err)
	}
	if _, _, err := foldRetiredEscalation([]byte(big("escalation:\n  r2_coder: &b "))); !errors.Is(err, yamledit.ErrAliasBudget) {
		t.Errorf("escalation: %v, want the inliner's budget refusal", err)
	}
	for name, doc := range map[string]string{
		"grades walk":     "model_grades: &b {k: {k: 1, <<: *b}}\nzzz: *b\n",
		"escalation walk": "escalation:\n  r2_coder: &b {k: {k: 1, <<: *b}}\nzzz: *b\n",
		"grades copy":     big("model_grades: &b "),
	} {
		_, err := Parse([]byte(sample + doc))
		if err == nil || !strings.Contains(err.Error(), "cyclic or oversized YAML alias") || len(err.Error()) > 140 {
			t.Errorf("%s: Parse said %v", name, err)
		}
	}
}

// TestParseRefusesHostileMerges: merge keys yaml.v3 accepts that hold
// themselves, or nest into billions of nodes, are refused fast.
func TestParseRefusesHostileMerges(t *testing.T) {
	bomb := "l0: &l0 {v: 0}\n"
	for i := 1; i <= 8; i++ {
		bomb += fmt.Sprintf("l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("{v: 0, <<: {v: *l%d}}, ", i-1), 10), ", "))
	}
	for name, doc := range map[string]string{
		"merge cycle":          "a: &b {k: {k: 1, <<: *b}}\n",
		"merge cycle in a seq": "a: [&b {k3: {k3: true, <<: *b}}]\n",
		"merge bomb":           bomb,
	} {
		start := time.Now()
		if _, err := Parse([]byte(sample + doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: took %s", name, d)
		}
	}
}

// TestParseRefusesUnhashableKeysNotAPanic: a list as a mapping key reached
// through a merge key, which yaml.v3's decode into `any` panics on, never
// panics: in escalation the strict decode refuses it, and the retired grades
// block, which nothing reads, is written back as it came.
func TestParseRefusesUnhashableKeysNotAPanic(t *testing.T) {
	if _, err := Parse([]byte(sample + "escalation: {r2_coder: x, <<: {? [x]: 1}}\n")); err == nil {
		t.Error("escalation: accepted")
	}
	c, err := Parse([]byte(sample + "model_grades: {1: 2, <<: {? [x]: 1}}\n"))
	if err != nil {
		t.Fatalf("grades: %v", err)
	}
	out, err := c.Marshal()
	if err != nil || !strings.Contains(string(out), "model_grades") {
		t.Errorf("grades: Marshal = %v, %q", err, out)
	}
}

// TestParseReadsALargeMappingInLinearTime: as config's: a probe that decodes
// the file into `any` checks every pair of keys of a mapping.
func TestParseReadsALargeMappingInLinearTime(t *testing.T) {
	var b strings.Builder
	b.WriteString(sample + "model_grades: {strong: {model: m}}\nx:\n")
	for i := range 60000 {
		fmt.Fprintf(&b, "  k%d: v\n", i)
	}
	start := time.Now()
	_, _ = Parse([]byte(b.String()))
	// 30s: the race detector turns a 0.3s parse into 4-16s on a loaded runner; a quadratic read takes minutes.
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("Parse took %s", d)
	}
}

// TestRetiredGradesHaveNoKeyHome: model_grades is not a key of either file of
// a project's config (one-project-file's split): a file that still holds it
// keeps it as a key this release does not know, until fugaro update moves the
// grades to engines and removes it.
func TestRetiredGradesHaveNoKeyHome(t *testing.T) {
	if home, ok := KeyHome("model_grades"); ok {
		t.Errorf("model_grades has a key home: %s", home)
	}
	c, err := ParseJoined([]byte(sample + "model_grades:\n  strong: {model: m}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(c.Warnings(), func(w string) bool { return strings.Contains(w, "model_grades") }) {
		t.Errorf("no warning names model_grades: %q", c.Warnings())
	}
}

// TestParseJoinedRefusesAListKeyNotAPanic: setting an unknown key aside
// re-renders the file, and a list as a merged key elsewhere in it panics a
// decode: the read is a one-line refusal instead.
func TestParseJoinedRefusesAListKeyNotAPanic(t *testing.T) {
	for _, doc := range []string{
		"escalation: {1: 2, <<: {? [x]: 1}}\nmodel_grades: {strong: {model: m}}\n",
		"escalation: {1: 2, <<: {? [x]: 1}}\nfoo: 1\n",
	} {
		_, err := ParseJoined([]byte(sample + doc))
		if err == nil || !strings.Contains(err.Error(), "cannot be read as YAML") || len(err.Error()) > 140 {
			t.Errorf("%q: %v", doc, err)
		}
	}
}

// TestAListKeyUnderAKnownKeyRefusesNotAPanic: with model_grades set aside, a
// list as a key beside a merge key under a key this release knows reaches the
// strict decode and the halves' comparisons; each refuses or says no, never
// panics.
func TestAListKeyUnderAKnownKeyRefusesNotAPanic(t *testing.T) {
	for _, bad := range []string{
		"engines: {? [x] : 1, <<: {y: 2}}\n",
		"escalation: {modes: {? [x] : 1, <<: {y: 2}}}\n",
		"repos: {? {x: 1} : 1, <<: {y: 2}}\n",
	} {
		doc := []byte(sample + bad + "model_grades: {strong: {model: m}}\n")
		if _, err := ParseJoined(doc); err == nil || len(err.Error()) > 140 {
			t.Errorf("ParseJoined(%q) = %v", bad, err)
		}
		if _, err := Parse(doc); err == nil {
			t.Errorf("Parse(%q) accepted it", bad)
		}
		dir := t.TempDir()
		path := filepath.Join(dir, "belong.yaml")
		if err := os.WriteFile(path, doc, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("Load(%q) accepted it", bad)
		}
		if p, l, err := SplitLocal(doc, NeverWritten); err == nil {
			_, _ = JoinLocal(p, l, NeverWritten)
		}
	}
}

// TestTheHalvesComparisonsSayNoToAListKey: readsAs and sameDoc decode both
// sides into `any`; a merged mapping with a list key is "not the same", never
// a panic.
func TestTheHalvesComparisonsSayNoToAListKey(t *testing.T) {
	bad := []byte("a: {1: 2, <<: {? [x]: 1}}\n")
	var n yaml.Node
	if err := yaml.Unmarshal(bad, &n); err != nil {
		t.Fatal(err)
	}
	if readsAs(bad, n.Content[0]) {
		t.Error("readsAs said yes")
	}
	if readsAs([]byte("a: 1\n"), n.Content[0]) {
		t.Error("readsAs said yes to an unreadable want")
	}
	if sameDoc(bad, bad) || sameDoc([]byte("a: 1\n"), bad) {
		t.Error("sameDoc said yes")
	}
}
