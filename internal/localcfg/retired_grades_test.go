package localcfg

import (
	"fmt"
	"strings"
	"testing"
	"time"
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

// TestRetiredFoldsProbeFirst: a cycle yaml.v3 refuses, held inside a folded
// block and used nowhere else, is left in place for the strict decode to
// refuse, never cut out so the file loads.
func TestRetiredFoldsProbeFirst(t *testing.T) {
	if out, block, err := foldRetiredGrades([]byte("model_grades: &x {a: *x}\nversion: 1\n")); block != nil || err != nil || !strings.Contains(string(out), "model_grades") {
		t.Errorf("grades: block=%v err=%v: the fold cut a block yaml.v3 refuses", block != nil, err)
	}
	if out, dropped, err := foldRetiredEscalation([]byte("escalation:\n  r2_coder: &x {a: *x}\nversion: 1\n")); dropped || err != nil || !strings.Contains(string(out), "r2_coder") {
		t.Errorf("escalation: dropped=%v err=%v: the fold cut a key yaml.v3 refuses", dropped, err)
	}
}

// TestRetiredFoldsRefuseAnAliasTheyCannotWriteOut: a merge key whose mapping
// holds itself passes yaml.v3's decode; the inliner's refusal is the fold's
// answer, and Parse says what is wrong with the file in one line.
func TestRetiredFoldsRefuseAnAliasTheyCannotWriteOut(t *testing.T) {
	grades := "model_grades: &b {k: {k: 1, <<: *b}}\nzzz: *b\n"
	escalation := "escalation:\n  r2_coder: &b {k: {k: 1, <<: *b}}\nzzz: *b\n"
	if _, _, err := foldRetiredGrades([]byte(grades)); err == nil {
		t.Error("grades: the fold took an alias it cannot write out")
	}
	if _, _, err := foldRetiredEscalation([]byte(escalation)); err == nil {
		t.Error("escalation: the fold took an alias it cannot write out")
	}
	for name, doc := range map[string]string{"grades": grades, "escalation": escalation} {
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
