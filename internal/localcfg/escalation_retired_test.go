package localcfg

import (
	"strings"
	"testing"
)

// TestEscalationSettingsRetiredLoad: a file with the ladder's block loads
// whatever the block holds, by the strict decode too. It warns of nothing, as
// fugaro update says when the block goes, and no marshalled config carries it.
func TestEscalationSettingsRetiredLoad(t *testing.T) {
	for _, block := range []string{
		"escalation:\n  enabled: true\n  merge_rules: [A docs change may merge.]\n  modes: {pro: {r3_after_hours: 20}}\n",
		"escalation:\n  r3_after_hours: 0\n  modes: {nope: {}}\n  a_key_nobody_wrote: 1\n",
		"escalation: {r2_coder: x, <<: {? [x]: 1}}\n",
		"escalation:\n",
	} {
		for name, parse := range map[string]func([]byte) (*Config, error){"Parse": Parse, "ParseJoined": ParseJoined} {
			c, err := parse([]byte(sample + block))
			if err != nil {
				t.Errorf("%s refuses %q: %v", name, block, err)
				continue
			}
			if w := c.Warnings(); len(w) > 0 {
				t.Errorf("%s: warnings = %q", name, w)
			}
			if out, err := c.Marshal(); err != nil || strings.Contains(string(out), "escalation") {
				t.Errorf("%s: Marshal carries the block (%v):\n%s", name, err, out)
			}
		}
	}
}
