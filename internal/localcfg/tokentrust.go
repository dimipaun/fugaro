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

func tokenTrustPath(getenv func(string) string) (string, error) {
	d, err := configDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, CheckoutsDir, tokenTrustDir), nil
}

// TrustTokenProject records that the person named gcp, or used it first.
func TrustTokenProject(getenv func(string) string, gcp string) error {
	if !config.GCPProjectRE.MatchString(gcp) {
		return fmt.Errorf("%q is not a GCP project ID", gcp)
	}
	dir, err := tokenTrustPath(getenv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, gcp), nil, 0o600)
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
	if !config.GCPProjectRE.MatchString(gcp) {
		return fmt.Errorf("%q is not a GCP project ID", gcp)
	}
	dir, err := tokenTrustPath(getenv)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, gcp)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
