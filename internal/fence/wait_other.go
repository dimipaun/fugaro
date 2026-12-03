//go:build !linux

package fence

import (
	"errors"
	"os/exec"
	"syscall"
)

// waitChild waits for the fenced command on a platform with no process
// namespaces: there is no namespace init to be, so the command's own status is
// the only one to read.
func waitChild(cmd *exec.Cmd) (int, error) {
	err := cmd.Wait()
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		if st, ok := ee.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			return 128 + int(st.Signal()), nil
		}
		return ee.ExitCode(), nil
	case err != nil:
		return 0, err
	}
	return 0, nil
}
