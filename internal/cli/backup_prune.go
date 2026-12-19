package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
)

// keptBackups is how many of its own backups of one file Fugaro keeps (R11).
const keptBackups = 10

// ownBackupRE matches only the names backupFile writes, so a hand-named
// `.bak-before-x` or `.bak` is never a candidate for removal.
var ownBackupRE = regexp.MustCompile(`^(.+)\.bak-(\d{8}T\d{6}Z)(?:-(\d+))?$`)

type ownBackup struct {
	name, stamp string
	n           int
}

// pruneBackups removes all but the newest keptBackups of Fugaro's own
// backups in dir, per backed-up file; only names the file base when given.
// It returns one line per failed removal.
func pruneBackups(dir, only string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	groups := map[string][]ownBackup{}
	for _, e := range entries {
		m := ownBackupRE.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() || (only != "" && m[1] != only) {
			continue
		}
		n, _ := strconv.Atoi(m[3])
		groups[m[1]] = append(groups[m[1]], ownBackup{e.Name(), m[2], n})
	}
	var warnings []string
	for _, g := range groups {
		if len(g) <= keptBackups {
			continue
		}
		// The suffix is a number: -10 is newer than -9, which a name sort gets wrong.
		sort.Slice(g, func(i, j int) bool {
			if g[i].stamp != g[j].stamp {
				return g[i].stamp > g[j].stamp
			}
			return g[i].n > g[j].n
		})
		for _, b := range g[keptBackups:] {
			if err := os.Remove(filepath.Join(dir, b.name)); err != nil && !os.IsNotExist(err) {
				// The PathError's own text carries the whole path, which can run past a line.
				var pe *fs.PathError
				if errors.As(err, &pe) {
					err = pe.Err
				}
				warnings = append(warnings, fmt.Sprintf("old backup %s not removed: %v", b.name, err))
			}
		}
	}
	return warnings
}
