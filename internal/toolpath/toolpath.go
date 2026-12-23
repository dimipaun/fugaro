// Package toolpath finds the tools the runner itself starts only where the
// agent, which runs as the same user, cannot replace them (#6464): the file
// (after symlinks), its directory and every ancestor owned by root and
// writable by no group or other user.
package toolpath

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Mark is the file a job image carries to say its tools are root-owned. An
// image built before it keeps some in the run's user's home, and a newer runner
// meets such an image until `fugaro update` rebuilds it (the runner upgrades
// itself at job start), so without the mark nothing is refused. A variable for
// tests.
var Mark = "/etc/fugaro/root-tools"

var enforced bool

// Enforce turns the check on for this process when the image carries Mark, and
// reports whether it did. Only `fugaro exec` in the cloud calls it: a person's
// own machine keeps its tools wherever it likes.
func Enforce() bool {
	_, err := os.Stat(Mark)
	enforced = err == nil
	return enforced
}

type ownerFunc func(path string) (uid uint32, mode fs.FileMode, err error)

// Look is what to start for the tool name. With the check off, for a path (the
// caller vouches for it: the checksummed install) and for a tool PATH does not
// hold, it is name itself. A tool held only where the run's user can write is
// an error.
func Look(name string) (string, error) {
	if !enforced || strings.ContainsRune(name, filepath.Separator) {
		return name, nil
	}
	return look(name, os.Getenv("PATH"), owner)
}

func look(name, path string, own ownerFunc) (string, error) {
	untrusted := ""
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if !filepath.IsAbs(dir) || err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		if real, ok := trusted(p, own); ok {
			return real, nil
		}
		if untrusted == "" {
			untrusted = p
		}
	}
	if untrusted != "" {
		return "", fmt.Errorf("%s is only at %s, which this run's user can write: the image must keep it owned by root", name, untrusted)
	}
	return name, nil
}

// trusted follows path one component at a time and reports whether only root
// can change where it leads: every directory passed through, the ones holding
// each link included, and the file at the end. It returns the resolved path.
func trusted(path string, own ownerFunc) (string, bool) {
	safe := func(p string) bool {
		uid, mode, err := own(p)
		return err == nil && uid == 0 && mode.Perm()&0o022 == 0
	}
	sep := string(filepath.Separator)
	real, rest, hops := sep, strings.Split(path, sep), 0
	if !safe(real) {
		return "", false
	}
	for len(rest) > 0 {
		next := filepath.Join(real, rest[0]) // "", "." and ".." resolve here
		rest = rest[1:]
		if target, err := os.Readlink(next); err == nil {
			if hops++; hops > 40 {
				return "", false
			}
			// The link is as safe as the directory holding it, checked above.
			if filepath.IsAbs(target) {
				real = sep
			}
			rest = append(strings.Split(target, sep), rest...)
			continue
		}
		if !safe(next) {
			return "", false
		}
		real = next
	}
	return real, true
}

// Filter is the PATH list with only the directories Look would search, or the
// list itself with the check off.
func Filter(path string) string {
	if !enforced {
		return path
	}
	return filter(path, owner)
}

func filter(path string, own ownerFunc) string {
	var keep []string
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if real, ok := trusted(dir, own); ok {
			keep = append(keep, real)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}
