//go:build unix

package gcloudexec

import (
	"os/exec"
	"syscall"
)

// detach starts cmd in a session of its own, so it has no controlling terminal.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
