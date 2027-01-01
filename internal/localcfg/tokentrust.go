package localcfg

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dimipaun/fugaro/internal/config"
)

// tokenTrustDir holds one empty file per GCP project this machine sends a
// person's Google ID token to on a checkout's word, inside CheckoutsDir. A
// file each, so two commands recording at once cannot lose either.
const tokenTrustDir = "token-projects"

// linkProjectsDir holds one empty file per GCP project whose config a sign-in link
// wrote here. Such a config is the link's word and not the person's.
const linkProjectsDir = "link-projects"

// loginProjectsDir holds one empty file per GCP project whose config `fugaro login`
// wrote here, from a link or not, which `fugaro project leave` may take back.
const loginProjectsDir = "login-projects"

func tokenTrustPath(getenv func(string) string) (string, error) {
	return stateDir(getenv, tokenTrustDir)
}

func stateDir(getenv func(string) string, name string) (string, error) {
	d, err := configDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, CheckoutsDir, name), nil
}

// recordProject leaves gcp's file in one of the two directories.
func recordProject(getenv func(string) string, dir, gcp string) error {
	if !config.GCPProjectRE.MatchString(gcp) {
		return fmt.Errorf("%q is not a GCP project ID", gcp)
	}
	d, err := stateDir(getenv, dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d, gcp), nil, 0o600)
}

// NoteLinkWritten records that a sign-in link writes gcp's config here.
func NoteLinkWritten(getenv func(string) string, gcp string) error {
	return recordProject(getenv, linkProjectsDir, gcp)
}

// LinkWritten reports whether a sign-in link wrote gcp's config here.
func LinkWritten(getenv func(string) string, gcp string) (bool, error) {
	return projectRecorded(getenv, linkProjectsDir, gcp)
}

// NoteLoginWritten records that a sign-in writes gcp's config here.
func NoteLoginWritten(getenv func(string) string, gcp string) error {
	return recordProject(getenv, loginProjectsDir, gcp)
}

// LoginWritten reports whether a sign-in wrote gcp's config here.
func LoginWritten(getenv func(string) string, gcp string) (bool, error) {
	return projectRecorded(getenv, loginProjectsDir, gcp)
}

// ForgetLoginWritten drops both records of gcp, whose config is gone.
func ForgetLoginWritten(getenv func(string) string, gcp string) error {
	return errors.Join(forgetProject(getenv, linkProjectsDir, gcp), forgetProject(getenv, loginProjectsDir, gcp))
}

// ForgetGoneLogins drops both records of every GCP project no config here names. A
// config that does not load may be any project's, so it keeps them all.
func ForgetGoneLogins(getenv func(string) string) error {
	names, err := Projects(getenv)
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, name := range names {
		c, _, err := LoadProject(getenv, name)
		if err != nil {
			return nil
		}
		kept[c.GCPProject] = true
	}
	var errs []error
	for _, dir := range []string{linkProjectsDir, loginProjectsDir} {
		d, err := stateDir(getenv, dir)
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(d)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		for _, e := range entries {
			if gcp := e.Name(); config.GCPProjectRE.MatchString(gcp) && !kept[gcp] {
				errs = append(errs, forgetProject(getenv, dir, gcp))
			}
		}
	}
	return errors.Join(errs...)
}

func projectRecorded(getenv func(string) string, dir, gcp string) (bool, error) {
	if !config.GCPProjectRE.MatchString(gcp) {
		return false, nil
	}
	d, err := stateDir(getenv, dir)
	if err != nil {
		return false, nil // no config directory, so nothing wrote one there
	}
	_, err = os.Stat(filepath.Join(d, gcp))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// CheckLinkedCheckout refuses to act on c, a config a sign-in link wrote, for a
// checkout that names it by its project name alone, or names another GCP project:
// anyone can take a name. flag is --gcp-project as typed.
func CheckLinkedCheckout(getenv func(string) string, co *Checkout, c *Config, flag string) error {
	if co == nil || c == nil || co.GCPProject == c.GCPProject || flag == c.GCPProject {
		return nil
	}
	switch linked, err := LinkWritten(getenv, c.GCPProject); {
	case err != nil:
		return fmt.Errorf("checking how %s's config got here: %w", c.Name, err)
	case linked && co.GCPProject != "":
		return &SelectError{Msg: fmt.Sprintf("fugaro.yaml says gcp_project %s, but a sign-in link says %s is %s: fix the wrong one", co.GCPProject, c.Name, c.GCPProject)}
	case linked:
		return &SelectError{Msg: fmt.Sprintf("a sign-in link says %s is GCP project %s: if that is right, add `gcp_project: %s` to fugaro.yaml", c.Name, c.GCPProject, c.GCPProject)}
	}
	return nil
}

// TrustTokenProject records that the person named gcp, or used it first.
func TrustTokenProject(getenv func(string) string, gcp string) error {
	return recordProject(getenv, tokenTrustDir, gcp)
}

// TokenProjectTrusted reports whether a person's token may go to gcp when only
// a checkout names it: gcp is recorded or a local config names it, or this
// machine knows no project yet, and then gcp is recorded as its first (#6691).
// The shared-config cache is no evidence: any read in the checkout writes it.
func TokenProjectTrusted(getenv func(string) string, gcp string) (bool, error) {
	dir, err := tokenTrustPath(getenv)
	if err != nil {
		return false, err
	}
	// One listing answers both questions, so a concurrent first use of the same
	// project cannot be read as another project's.
	known, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	for _, e := range known {
		if e.Name() == gcp {
			return true, nil
		}
	}
	// Its local config is the link's word, so it is no evidence here.
	if linked, err := LinkWritten(getenv, gcp); err != nil || linked {
		return false, err
	}
	names, err := Projects(getenv)
	if err != nil {
		return false, err
	}
	first := len(known) == 0 && len(names) == 0
	for _, name := range names {
		if c, _, err := LoadProject(getenv, name); err == nil && c.GCPProject == gcp {
			return true, nil
		}
	}
	if path := getenv("FUGARO_CONFIG"); path != "" {
		c, err := load(getenv, path)
		if err == nil && c.GCPProject == gcp {
			return true, nil
		}
		first = first && errors.Is(err, ErrMissing)
	}
	if !first {
		return false, nil
	}
	return true, TrustTokenProject(getenv, gcp)
}

// ForgetTokenProject drops the record of gcp; with none there is nothing to do.
func ForgetTokenProject(getenv func(string) string, gcp string) error {
	return forgetProject(getenv, tokenTrustDir, gcp)
}

func forgetProject(getenv func(string) string, dir, gcp string) error {
	if !config.GCPProjectRE.MatchString(gcp) {
		return fmt.Errorf("%q is not a GCP project ID", gcp)
	}
	d, err := stateDir(getenv, dir)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(d, gcp)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
