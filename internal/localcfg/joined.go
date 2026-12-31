package localcfg

import (
	"errors"
	"fmt"
	"io/fs"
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
	dir, err := joinedPath(getenv)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	joined := map[string]string{}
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
			return nil, err
		}
		gcp := strings.TrimSpace(string(b))
		if !config.GCPProjectRE.MatchString(gcp) {
			return nil, fmt.Errorf("%s does not hold a GCP project ID: remove it and join again", p)
		}
		joined[e.Name()] = gcp
	}
	return joined, nil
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
// sorted.
func KnownProjects(getenv func(string) string) ([]string, error) {
	names, err := Projects(getenv)
	if err != nil {
		return nil, err
	}
	joined, err := Joined(getenv)
	if err != nil {
		return nil, err
	}
	for name := range joined {
		names = append(names, name)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}
