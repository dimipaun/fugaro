//go:build !linux && !darwin

package cli

// flushPendingInput has no mechanism here; the read never fails for it.
func flushPendingInput(fd int) {}
