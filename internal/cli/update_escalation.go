package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

const (
	escalationLine = "removed the escalation settings: landing_policy decides merges (backup %s)"
	escalationWarn = "the local config keeps escalation, ignored: %s; no action needed"

	costCeilingLine = "escalation.cost_ceiling is gone: orchestrator_runs_per_task and the budget caps limit a task now"
	readyDraftsLine = "escalation.ready_drafts: false is gone: the daemon may ready a draft to land it; landing_policy: manual stops that"
)

// removeLocalEscalation takes the ladder's settings out of the local config.
// Nothing reads them, so it runs in an agent session too.
func (e *initEngine) removeLocalEscalation() {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || e.lc == nil || e.path == "" {
		return
	}
	warn := func(why string) { r.warn(fmt.Sprintf(escalationWarn, why)) }
	// The block sits in the project half. It is cut from those bytes, not through
	// WriteConfigFile, which carries a key this release does not know.
	old, err := os.ReadFile(e.path)
	if err != nil {
		return
	}
	out, err := cutKey(old, []string{localcfg.RetiredEscalationKey})
	if err != nil {
		why := "another key uses a YAML alias into it"
		if r := yamledit.ReasonOf(err); r == yamledit.ReasonMultiDocument || r == yamledit.ReasonMalformed {
			why = "the file is " + string(r)
		}
		warn(why)
		return
	}
	if !yamledit.Changed(old, out) {
		return
	}
	if o.planOnly {
		warn("--plan-only writes nothing")
		return
	}
	backup, err := backupConfigFile(e.path, time.Now())
	if err == nil {
		err = writeFileAtomic(e.path, out)
	}
	if err != nil {
		warn(oneLineCLI(err.Error()))
		return
	}
	e.reloadOld()
	fmt.Fprintf(r.screen(), escalationLine+"\n", filepath.Base(backup))
	for _, line := range endedEscalationLimits(projectKeyNodes(old)[localcfg.RetiredEscalationKey]) {
		fmt.Fprintln(r.screen(), line)
	}
}

// endedEscalationLimits names each limit the cut block set that no longer
// holds, and what limits the same thing now.
func endedEscalationLimits(block *yaml.Node) []string {
	if block != nil && block.Kind == yaml.AliasNode {
		block = block.Alias
	}
	if block == nil || block.Kind != yaml.MappingNode {
		return nil
	}
	var lines []string
	for i := 0; i+1 < len(block.Content); i += 2 {
		v := block.Content[i+1]
		switch block.Content[i].Value {
		case "cost_ceiling":
			if v.Tag != "!!null" {
				lines = append(lines, costCeilingLine)
			}
		case "ready_drafts":
			var on bool
			if v.Decode(&on) == nil && v.Tag != "!!null" && !on {
				lines = append(lines, readyDraftsLine)
			}
		}
	}
	return lines
}
