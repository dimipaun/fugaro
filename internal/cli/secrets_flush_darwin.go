package cli

import "golang.org/x/sys/unix"

// flushPendingInput drops what the terminal has queued and nobody read (FREAD is 1), so
// the tail of a refused paste is not run by the shell afterwards. Best effort: an error is ignored.
func flushPendingInput(fd int) { _ = unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, 1) }
