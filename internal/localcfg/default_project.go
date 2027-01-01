package localcfg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// DefaultProjectFile is the saved default's name, inside CheckoutsDir.
const DefaultProjectFile = "default-project.json"

type defaultProject struct {
	Project string `json:"project"`
}

// DefaultProjectPath is the saved default project's file:
// <config home>/state/default-project.json.
func DefaultProjectPath(getenv func(string) string) (string, error) {
	d, err := configDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, CheckoutsDir, DefaultProjectFile), nil
}

// ReadDefaultProject is the saved default's name, "" when none is saved.
func ReadDefaultProject(getenv func(string) string) (string, error) {
	p, err := DefaultProjectPath(getenv)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var d defaultProject
	if err := json.Unmarshal(b, &d); err != nil {
		return "", fmt.Errorf("%s: %w", p, err)
	}
	return d.Project, nil
}

// WriteDefaultProject saves name as the default; it refuses a project this
// machine does not know.
func WriteDefaultProject(getenv func(string) string, name string) error {
	names, err := KnownProjects(getenv)
	if err != nil {
		return err
	}
	if !slices.Contains(names, name) {
		return fmt.Errorf("%q has no project config", name)
	}
	p, err := DefaultProjectPath(getenv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(defaultProject{Project: name})
	return os.WriteFile(p, append(b, '\n'), 0o600)
}
