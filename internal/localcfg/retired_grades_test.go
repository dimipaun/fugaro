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
