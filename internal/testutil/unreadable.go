package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// Unreadable makes path impossible for the process running the test to read,
// and leaves it that way for the test's life.
//
// os.Chmod is the usual way, and 0 is what it takes on a developer's own
// account. root ignores the mode bits — a job container has no DAC to bind it
// — so there the file is replaced by a link to itself, which a read refuses as
// a loop. Either way the read fails with something that is not ErrNotExist,
// which is the distinction the callers make: one test wants a run object that
// is unreadable rather than absent, another a checkout that cannot be edited.
//
// Both ways put the file back when the test ends: the mode is restored where
// the mode bits bind, and under root the link is taken down and the bytes are
// written again, so a later read in the same test sees the file it started with.
func Unreadable(t *testing.T, path string) {
	t.Helper()
	if os.Geteuid() != 0 {
		mode := os.FileMode(0o600)
		if fi, err := os.Lstat(path); err == nil {
			mode = fi.Mode().Perm()
		}
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, mode) })
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(path)
		_ = os.WriteFile(path, data, fi.Mode().Perm())
	})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(path), path); err != nil {
		t.Skipf("this filesystem has no symlinks: %v", err)
	}
}
