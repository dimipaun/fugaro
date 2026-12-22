//go:build unix && (!solaris || illumos) && !aix

package localrelay

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// lock takes f exclusively. It tries for a second, past a reader's momentary
// shared lock (held).
func lock(f *os.File) bool {
	for range 20 {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// held reports whether a relay holds f.
func held(f *os.File) bool {
	if syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// detach keeps the relay alive past the launch and its terminal's signals.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
