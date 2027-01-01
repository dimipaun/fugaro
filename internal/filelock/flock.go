//go:build unix && (!solaris || illumos) && !aix

package filelock

import (
	"os"
	"syscall"
)

// Lock waits for the exclusive lock of f.
func Lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

// Unlock gives it back. Closing f does too.
func Unlock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
