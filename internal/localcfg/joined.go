package localcfg

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
)

// joinedDir holds one file per project this machine joined, inside
// CheckoutsDir: its name is the project's, its content the GCP project ID. A
// file each, so two commands joining at once cannot lose either.
const joinedDir = "joined-projects"

func joinedPath(getenv func(string) string) (string, error) {
	d, err := configDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, CheckoutsDir, joinedDir), nil
}

// Joined is the GCP project ID of each project this machine joined, by name.
func Joined(getenv func(string) string) (map[string]string, error) {
	joined, bad, err := ReadJoined(getenv)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, bad[slices.Sorted(maps.Keys(bad))[0]]
	}
	return joined, nil
}

// BadJoinError is one project's join that cannot be read.
type BadJoinError struct{ err error }

func (e *BadJoinError) Error() string { return e.err.Error() }
func (e *BadJoinError) Unwrap() error { return e.err }

// joinedAs is the GCP project ID name was joined as, "" for none. Another
// project's unreadable join is not name's.
func joinedAs(getenv func(string) string, name string) (string, error) {
	joined, bad, err := ReadJoined(getenv)
	if err != nil {
		return "", err
	}
	return joined[name], bad[name]
}

// ReadJoined is Joined for a listing: a join that cannot be read is in bad by
// name and hides no other.
func ReadJoined(getenv func(string) string) (joined map[string]string, bad map[string]error, err error) {
	dir, err := joinedPath(getenv)
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	joined, bad = map[string]string{}, map[string]error{}
	for _, e := range entries {
		if !config.ProjectNameRE.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue // left since the listing
		}
		if err != nil {
			bad[e.Name()] = &BadJoinError{err}
			continue
		}
		gcp := strings.TrimSpace(string(b))
		if !config.GCPProjectRE.MatchString(gcp) {
			bad[e.Name()] = &BadJoinError{fmt.Errorf("%s does not hold a GCP project ID: remove it and join again", p)}
			continue
		}
		joined[e.Name()] = gcp
	}
	return joined, bad, nil
}

// SaveJoined records that this machine joined project name, whose GCP project
// is gcp. A name already known here with another GCP project is refused.
func SaveJoined(getenv func(string) string, name, gcp string) error {
	if !config.ProjectNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a project name (%s)", name, nameRule)
	}
	if !config.GCPProjectRE.MatchString(gcp) {
		return fmt.Errorf("%q is not a GCP project ID", gcp)
	}
	c, path, err := LoadProject(getenv, name)
	if err != nil && !errors.Is(err, ErrMissing) {
		return err
	}
	if err == nil && c.GCPProject != gcp {
		return fmt.Errorf("project %s is set up here as %s, not %s: if that is stale, remove %s", name, c.GCPProject, gcp, path)
	}
	joined, err := Joined(getenv)
	if err != nil {
		return err
	}
	dir, err := joinedPath(getenv)
	if err != nil {
		return err
	}
	p := filepath.Join(dir, name)
	switch was := joined[name]; was {
	case gcp:
		return nil
	case "":
		return writeCacheFile(p, []byte(gcp+"\n"))
	default:
		return fmt.Errorf("project %s was joined as %s, not %s: if that is stale, remove %s", name, was, gcp, p)
	}
}

// KnownProjects are the projects this machine has a config for or joined,
// sorted, with one whose join cannot be read: selecting that one says so.
func KnownProjects(getenv func(string) string) ([]string, error) {
	names, err := Projects(getenv)
	if err != nil {
		return nil, err
	}
	joined, bad, err := ReadJoined(getenv)
	if err != nil {
		return nil, err
	}
	names = slices.AppendSeq(names, maps.Keys(joined))
	names = slices.AppendSeq(names, maps.Keys(bad))
	slices.Sort(names)
	return slices.Compact(names), nil
}
