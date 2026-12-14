//go:build linux

package fence

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// passwdPath is what every passwd reader inside the fence opens.
const passwdPath = "/etc/passwd"

// bindPasswdHome rewrites a copy of /etc/passwd so the run user's line carries $HOME
// and bind-mounts it over the original, so the child's passwd agrees with its
// home (R4). The copy lives in dir, the fence's own temporary directory, for
// the fence's life.
//
// It never fails the fence: it returns any failure for the entry to warn with,
// and the child then runs with the passwd it already has (F17).
func bindPasswdHome(dir string, uid int) error {
	data, err := os.ReadFile(passwdPath)
	if err != nil {
		return fmt.Errorf("fence: passwd: %w", err)
	}
	rewritten, err := rewritePasswdHome(data, uid, os.Getenv("HOME"))
	if err != nil {
		return err
	}
	copy := filepath.Join(dir, "passwd")
	if err := os.WriteFile(copy, rewritten, 0o644); err != nil {
		return fmt.Errorf("fence: passwd: %w", err)
	}
	if err := unix.Mount(copy, passwdPath, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("fence: passwd: %w", err)
	}
	return nil
}
