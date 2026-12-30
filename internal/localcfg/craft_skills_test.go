package localcfg

import (
	"strings"
	"testing"
)

// TestLocalConfigRefusesCraftSkills: the local config is neither the project
// layer nor the repository, so a skill list written there is refused with the
// two places it belongs rather than dropped in silence (A2, R1).
func TestLocalConfigRefusesCraftSkills(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"a craft":           {"crafts: {coder: {skills: [edge-review]}}\n", "crafts.coder.skills"},
		"an engine's craft": {"engines: {e: {crafts: {review: {skills: [edge-review]}}}}\n", "engines.e.crafts.review.skills"},
		"a one-call craft":  {"crafts: {merge-judge: {skills: [edge-review]}}\n", "crafts.merge-judge.skills"},
		"an empty list":     {"crafts: {coder: {skills: []}}\n", "crafts.coder.skills"},
		"beside a model":    {"crafts: {coder: {model: x/a, skills: [edge-review]}}\n", "crafts.coder.skills"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(listProvider + tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want+": is not read here") {
				t.Errorf("err = %v, want %s refused as not read here", err, tc.want)
			}
		})
	}
}
