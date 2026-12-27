package cli

import (
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const (
	accountAliasesLine = "claude_account_aliases is retired: each key now names its account (the file this run replaced is at %s)"
	accountAliasesWarn = "claude_account_aliases is still in the local config, and read as before: %s"
)

// removeLocalAccountAliases takes the retired block out of the local config
// and writes its targets into the keys that named it. The load already reads
// the file that way, so nothing a run uses changes, and it runs in an agent
// session like the other rewrites of retired keys.
func (e *initEngine) removeLocalAccountAliases() {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || e.lc == nil || e.path == "" {
		return
	}
	cur, err := localcfg.ReadConfigFile(e.path)
	if err != nil {
		return
	}
	out, err := localcfg.RetireAccountAliases(cur)
	if err == nil && string(out) == string(cur) {
		return
	}
	if o.planOnly {
		r.warn(fmt.Sprintf(accountAliasesWarn, "--plan-only writes nothing"))
		return
	}
	var backup string
	if err == nil {
		backup, err = backupConfigFile(e.path, time.Now())
	}
	if err == nil {
		err = localcfg.WriteConfigFile(e.path, out)
	}
	if err != nil {
		r.warn(fmt.Sprintf(accountAliasesWarn, oneLineCLI(err.Error())))
		return
	}
	// The run's later write builds on e.old.
	e.reloadOld()
	fmt.Fprintf(r.w, accountAliasesLine+"\n", backup)
}
