//go:build unix && (!solaris || illumos) && !aix

package infra

import (
	"errors"
	"os"
	"syscall"
)

// The constraint is not the whole of unix, and workdirlock_other.go is what is
// left out and why: syscall.Flock is not in every unix's syscall package
// (solaris and aix have no such call there), while GOOS=illumos carries the
// solaris build tag beside its own and does have it, so illumos is named back
// in where solaris is not.
//
// lockWorkdirFile takes f's lock without waiting — exclusive, or shared when
// the caller is LockRoots taking the project's own file (workdirlock.go has
// the rule) — and reports errWorkdirLockHeld when another holder stands in
// its way. A shared request is refused by an exclusive holder and the other
// way round, which is what fences a binary a release behind from a run that
// holds the roots.
//
// flock is what makes the lock survive the holder: it is held on the open
// file description, so the kernel drops it when that description closes —
// when the process exits, and when it is killed with no chance to clean up.
// Nothing here leaves a record a later run has to decide is stale, which is
// the whole reason it is flock and not a created-exclusively PID file.
func lockWorkdirFile(f *os.File, shared bool) error {
	how := syscall.LOCK_EX
	if shared {
		how = syscall.LOCK_SH
	}
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errWorkdirLockHeld
	}
	return err
}

// unlockWorkdirFile gives the lock back. Closing the file does this too; the
// explicit unlock is what makes Release's promise readable at the call site.
func unlockWorkdirFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
