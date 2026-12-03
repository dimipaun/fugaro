//go:build linux

package fence

import (
	"fmt"
	"os/exec"
	"syscall"
)

// waitChild waits for the fenced command as the PID namespace's init: it reaps
// every child the kernel hands this process, not the direct child alone. A
// descendant whose own parent has exited is reparented to this process, and
// the kernel offers its exit status to no one else — waited for only through
// the direct child, it stays a zombie for the namespace's whole life, which is
// what a process group the runner kills leaves behind.
func waitChild(cmd *exec.Cmd) (int, error) {
	pid := cmd.Process.Pid
	for {
		var ws syscall.WaitStatus
		wpid, err := syscall.Wait4(-1, &ws, 0, nil)
		switch {
		case err == syscall.EINTR:
			continue
		case err != nil:
			return 0, fmt.Errorf("wait for %d: %w", pid, err)
		case wpid == pid:
			_ = cmd.Process.Release()
			if ws.Signaled() {
				return 128 + int(ws.Signal()), nil
			}
			return ws.ExitStatus(), nil
		}
	}
}
