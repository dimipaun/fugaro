//go:build unix

package testutil

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// ProcessGone reports whether pid is no longer running, and a zombie counts as
// gone: the kernel has finished it and only its exit status is left.
//
// A killed grandchild is the case this exists for. In a job container PID 1 is
// the engine, which reaps nothing, so a process a process group killed stays a
// zombie for the life of the container and syscall.Kill(pid, 0) answers "still
// there" forever — ESRCH is only for a pid the kernel has retired. A test that
// waited on that answer failed in the container and passed everywhere a shell
// or launchd reaps for it (internal/procgroup's TestReapsLeakedDaemon,
// internal/headroomproc's TestStopKillsTheWholeProcessGroup).
//
// /proc/<pid>/stat carries the state where /proc is mounted; where it is not
// (macOS) only the signal probe decides, which is right there because the
// reaper makes a killed process vanish.
func ProcessGone(pid int) bool {
	if state, ok := procState(pid); ok {
		return state == 'Z' || state == 'X' || state == 'x'
	}
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// procState is the letter /proc/<pid>/stat gives as the process's state. The
// second field is the command name in parentheses and may itself hold
// parentheses, so the state is the first character after the last ')'.
func procState(pid int) (byte, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	i := strings.LastIndexByte(string(data), ')')
	if i < 0 || i+2 >= len(data) {
		return 0, false
	}
	return data[i+2], true
}
