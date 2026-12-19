package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// removeProxyKey takes project_secrets.bitbucket-token.proxy out of this
// machine's local config (D3905): admission is not a switch, the node derives
// its block without the key and no reader looks at it. Update door only; it
// never fails the update.
func (e *initEngine) removeProxyKey() {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || e.lc == nil || e.path == "" {
		return
	}
	cur, err := os.ReadFile(e.path)
	if err != nil {
		return
	}
	lc, err := localcfg.Parse(cur)
	if err != nil || !lc.ProjectSecrets[config.BitbucketSecret].ProxyStated() {
		return
	}
	const key = "project_secrets.bitbucket-token.proxy"
	if o.planOnly {
		r.warn(fmt.Sprintf("%s: this run would remove it from %s (--plan-only writes nothing)", key, e.path))
		return
	}
	out, err := yamledit.RemoveKey(cur, []string{secretsBlockProject, config.BitbucketSecret, "proxy"})
	if err != nil || !yamledit.Changed(cur, out) {
		r.warn(fmt.Sprintf("%s: not removed from %s, delete the line by hand", key, e.path))
		return
	}
	backup, err := backupFile(e.path, cur, time.Now())
	if err == nil {
		err = writeFileAtomic(e.path, out)
	}
	if err != nil {
		r.warn(fmt.Sprintf("%s: not removed from %s (%s), delete the line by hand", key, e.path, oneLineCLI(err.Error())))
		return
	}
	// The run's later write builds on e.old: left stale, it would take the
	// file as changed behind its back and drop what only e.lc holds.
	if joined, err := localcfg.ReadConfigFile(e.path); err == nil {
		e.old = joined
	}
	if entry, ok := e.lc.ProjectSecrets[config.BitbucketSecret]; ok {
		entry.Proxy = nil
		e.lc.ProjectSecrets[config.BitbucketSecret] = entry
	}
	fmt.Fprintf(r.w, "%s: removed from %s, admission is not a switch (backup at %s)\n", key, e.path, backup)
}
