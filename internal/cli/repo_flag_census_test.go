package cli

//fugaro:labels repo

// repo_flag_census_test.go is UO4b: the sweep that follows UO4a's hiding of
// `update --repo`. Plain `fugaro update` covers every repository (UO2), so no
// non-test Go file may still name the hidden flag in a comment or a message:
// each one says `fugaro update` or drops the instruction. The census reads the
// tree rather than a list, so a mention written later fails the day it lands.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoFlagNeedle is the string a non-test Go file may no longer carry: the
// hidden flag spelled as a command. `--repo` alone is still a real (hidden)
// flag of update, and a file that defines it or reads it says so without this
// spelling.
const repoFlagNeedle = "update --repo"

// TestNoMessageNamesRepoFlag walks every non-test Go file under the repository
// and fails on each that still names `update --repo`. It is the sweep's own
// hold: the fix is to say `fugaro update` (which covers every repository) or to
// drop the instruction, never to add the file to a list.
func TestNoMessageNamesRepoFlag(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var offenders []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), repoFlagNeedle) {
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				rel = path
			}
			offenders = append(offenders, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range offenders {
		t.Errorf("%s names `%s`: plain `fugaro update` covers every repository, so say `fugaro update` or drop the instruction", path, repoFlagNeedle)
	}
}
