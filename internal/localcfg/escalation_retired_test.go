package localcfg

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/escalation"
)

// TestRetiredEscalationKeysWarnOnce: escalation.r2_coder and merge_judge are
// retired (docs/grade-engines, D4577). A file that still writes them, with any
// value, loads with one warning, and the rows stay the rigor defaults.
func TestRetiredEscalationKeysWarnOnce(t *testing.T) {
	c, err := Parse([]byte(sample + "escalation:\n  r2_coder: tier2\n  merge_judge: strongest\n  modes:\n    pro:\n      r2_coder: sonnet\n"))
	if err != nil {
		t.Fatalf("a file with the retired keys is refused: %v", err)
	}
	n := 0
	for _, w := range c.Warnings() {
		if strings.Contains(w, "r2_coder") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("warnings = %q, want one line naming r2_coder", c.Warnings())
	}
	want := escalation.DefaultThresholds()
	for mode, row := range c.EscalationThresholds().Rows {
		if row != want.Rows[mode] {
			t.Errorf("%s: row = %+v, want the rigor default %+v", mode, row, want.Rows[mode])
		}
	}
	plain, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range plain.Warnings() {
		if strings.Contains(w, "r2_coder") {
			t.Errorf("a file with no retired key warns %q", w)
		}
	}
}
