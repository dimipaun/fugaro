//go:build linux

package fence

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEntryReapsAnOrphanedDescendant: the entry is the fence's PID namespace
// init, so a descendant whose own parent has exited is reparented to it and
// the kernel offers its status to no one else. A run kills process groups,
// leaving exactly such orphans; an init that waits only for its direct child
// leaves each one a zombie for the namespace's whole life. The child here
// reports whether the kernel still holds the orphan after it has exited, which
// only a reaping entry makes false.
func TestEntryReapsAnOrphanedDescendant(t *testing.T) {
	skipWithoutFence(t)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "orphan.pid")
	verdict := filepath.Join(dir, "verdict")
	// The inner sh backgrounds a sleep and exits at once, so the sleep is
	// reparented to the entry (PID 1). The outer sh waits past the sleep's own
	// exit and then checks whether it is still in /proc — a zombie, rather than
	// a process the entry has reaped.
	script := fmt.Sprintf(
		"sh -c 'sleep 0.5 & echo $! > %[1]s'\n"+
			"sleep 3\n"+
			"if [ -e /proc/$(cat %[1]s) ]; then echo zombie > %[2]s; else echo reaped > %[2]s; fi",
		pidFile, verdict)
	if code := runEntry(t, []string{"--", "sh", "-c", script}, os.Getenv("PATH"), filepath.Join(dir, "log")); code != 0 {
		t.Fatalf("the entry exited %d, want 0", code)
	}
	if got := strings.TrimSpace(readLog(t, verdict)); got != "reaped" {
		t.Fatalf("the orphaned descendant reads %q, want reaped: the fence init left it a zombie", got)
	}
}
