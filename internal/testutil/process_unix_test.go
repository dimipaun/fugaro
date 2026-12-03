//go:build unix

package testutil

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestProcessGoneReadsAZombieAsGone pins the case the container fix exists for:
// the kernel has finished the process but nobody has waited for it, so it is
// still a pid and syscall.Kill(pid, 0) still answers. No test in CI reproduces
// it — the container's own PID 1 is what makes a killed process stay a zombie,
// and elsewhere a shell or launchd reaps it — so without this the zombie branch
// could be dropped again with every test still green. The child is left
// unwaited on purpose, which is exactly what makes it that zombie. Where /proc
// is absent the state letter cannot be read and ProcessGone has only the signal
// probe, so the case cannot be reproduced and the test skips.
func TestProcessGoneReadsAZombieAsGone(t *testing.T) {
	if _, err := os.ReadFile("/proc/self/stat"); err != nil {
		t.Skipf("no /proc here: a zombie's state letter is unreadable (%v)", err)
	}
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start a child to become a zombie: %v", err)
	}
	defer cmd.Wait()
	pid := cmd.Process.Pid
	deadline := time.Now().Add(5 * time.Second)
	for {
		state, ok := procState(pid)
		if ok && (state == 'Z' || state == 'X' || state == 'x') {
			if !ProcessGone(pid) {
				t.Fatalf("pid %d is a zombie (%c) yet ProcessGone says it runs", pid, state)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d never became a zombie (state %q, readable %v)", pid, state, ok)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
