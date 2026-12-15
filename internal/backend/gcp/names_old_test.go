package gcp

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoOldJobNames is job-model J5d's end state: the four names it deletes
// (JobName, ServiceAccountID, ProjectJobName, ProjectServiceAccountID) appear
// in no file that ships. A test may still say them in prose; a shipping Go
// file or Terraform comment may not, so a name a person greps for is gone.
func TestNoOldJobNames(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	const names = `(?:JobName|ServiceAccountID|ProjectJobName|ProjectServiceAccountID)`
	qualified := regexp.MustCompile(`\bgcp\.` + names + `\b`)
	bare := regexp.MustCompile(`\b` + names + `\(`) // this package only: other packages have their own JobName
	var offences []string
	scanned := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".terraform", "dist", "build":
				return fs.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if (ext != ".go" && ext != ".tf") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if qualified.Match(body) || (ext == ".go" && strings.HasPrefix(rel, "internal/backend/gcp/") && bare.Match(body)) {
			offences = append(offences, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("read %d shipping files, which is too few: the walk lost the tree", scanned)
	}
	if len(offences) > 0 {
		t.Fatalf("the four old job names are deleted (job-model J5d-b21) and these shipping files still carry one:\n  %s", strings.Join(offences, "\n  "))
	}
}
