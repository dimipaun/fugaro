package localcfg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/dimipaun/fugaro/internal/config"
)

var backupSuffixRE = regexp.MustCompile(`\.bak-\d{8}T\d{6}Z(-\d+)?$`)

// ForgetProject removes what this machine keeps for project name: its files in
// ProjectsDir and Fugaro's backups of them, and what ForgetJoin removes. The
// join and the project config go last, and only when all else went, so a
// failure leaves what a retry needs.
func ForgetProject(getenv func(string) string, name string) error {
	path, err := ProjectPath(getenv, name)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	files := map[string]bool{}
	for _, suffix := range []string{".yaml", ".local.yaml", ".repos.yaml", ".layer.yaml", ".pending.json"} {
		files[name+suffix] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var errs []error
	for _, e := range entries {
		base := backupSuffixRE.ReplaceAllString(e.Name(), "")
		if files[base] && e.Name() != name+".yaml" {
			errs = append(errs, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
	errs = append(errs, forgetCached(getenv, name))
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if err := removeJoin(getenv, name); err != nil {
		return err
	}
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ForgetJoin removes what this machine keeps for project name outside
// ProjectsDir: its entries in the state documents, its caches and its join.
// The join goes last, and only when all else went.
func ForgetJoin(getenv func(string) string, name string) error {
	if err := forgetCached(getenv, name); err != nil {
		return err
	}
	return removeJoin(getenv, name)
}

// forgetCached drops project name's state entries and caches.
func forgetCached(getenv func(string) string, name string) error {
	if !config.ProjectNameRE.MatchString(name) {
		return fmt.Errorf("%q is not a project name (%s)", name, nameRule)
	}
	errs := []error{forgetState(getenv, name)}
	cache, err := UserDir(getenv, runtime.GOOS, DirCache)
	if err != nil {
		errs = append(errs, err)
	} else {
		for _, kind := range []string{"shared-config", "project-repos", "project-check"} {
			if err := os.Remove(filepath.Join(cache, "fugaro", kind, name+".json")); !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		for _, kind := range []string{"recipes", "runs"} {
			errs = append(errs, os.RemoveAll(filepath.Join(cache, "fugaro", kind, name)))
		}
	}
	return errors.Join(errs...)
}

func removeJoin(getenv func(string) string, name string) error {
	joined, err := joinedPath(getenv)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(joined, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// forgetState drops project name from checkouts.json, update.json and
// default-project.json. A document that is not there is left alone.
func forgetState(getenv func(string) string, name string) error {
	if !config.ProjectNameRE.MatchString(name) {
		return nil
	}
	c, err := LoadCheckouts(getenv)
	if err != nil {
		return err
	}
	if _, ok := c.Projects[name]; ok {
		delete(c.Projects, name)
		if err := writeCheckouts(getenv, c); err != nil {
			return err
		}
	}
	u, err := LoadUpdateRecord(getenv)
	if err != nil {
		return err
	}
	if _, ok := u.Projects[name]; ok {
		delete(u.Projects, name)
		p, err := UpdateRecordPath(getenv)
		if err != nil {
			return err
		}
		data, err := json.MarshalIndent(u, "", "  ")
		if err != nil {
			return err
		}
		if err := writeCacheFile(p, append(data, '\n')); err != nil {
			return err
		}
	}
	def, err := ReadDefaultProject(getenv)
	if err != nil || def != name {
		return err
	}
	p, err := DefaultProjectPath(getenv)
	if err != nil {
		return err
	}
	return os.Remove(p)
}
