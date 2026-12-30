package runner

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
)

// The run kinds layOutSkills skips have no published skills on disk, so none
// of their stages may be told to load one.
func TestCraftSkillsNotToldInRunsWithoutSkills(t *testing.T) {
	for name, tc := range map[string]struct {
		run  *run
		want bool
	}{
		"implement": {&run{}, true},
		"review":    {&run{review: true}, false},
		"artifact":  {&run{artifact: true}, false},
		"evaluate":  {&run{evaluate: true}, false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.run.cfg = &config.Config{}
			tc.run.cfg.Agent.CraftSkills = map[string][]string{config.CraftCoder: {"go-style"}}
			var req agent.Request
			listed := tc.run.tellCraftSkills("implement", &req)
			if got := len(listed) > 0; got != tc.want || (req.AppendSystemPrompt != "") != tc.want {
				t.Errorf("told = %v, words %q; want told = %v", listed, req.AppendSystemPrompt, tc.want)
			}
		})
	}
}
