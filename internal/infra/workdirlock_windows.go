//go:build windows

package infra

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockWorkdirFile takes the lock of the file's first byte without waiting —
// exclusive, or shared when the caller is LockRoots taking the project's own
// file (workdirlock.go has the rule) — and reports errWorkdirLockHeld when
// another process holds it. A byte-range lock is conflict-checked against the
// other handles' ranges, so a shared holder refuses an exclusive request and
// the other way round, which is what fences a binary a release behind.
//
// LockFileEx is Windows' flock: the lock belongs to the file handle, so the
// system releases it when the process ends however it ends, and a run killed
// with no chance to clean up leaves no lock for a later run to judge stale.
// The lock is what holds the workdirs together; the file's own contents are
// only what the refusal prints.
func lockWorkdirFile(f *os.File, shared bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errWorkdirLockHeld
	}
	return err
}

// unlockWorkdirFile gives the lock back (closing the handle does this too).
func unlockWorkdirFile(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}
