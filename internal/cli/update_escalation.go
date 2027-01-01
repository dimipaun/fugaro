package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

const (
	escalationLine = "removed the escalation settings: landing_policy decides merges (backup %s)"
	escalationWarn = "the local config keeps escalation, ignored: %s; no action needed"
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
		warn(oneLineCLI(err.Error()))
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
	fmt.Fprintf(r.w, escalationLine+"\n", filepath.Base(backup))
}
