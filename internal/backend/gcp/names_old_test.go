package gcp

// names_old_test.go is job-model J5d's census: the old job-name functions are
// gone from the code that ships.
//
// Under the job model a job is (profile, catalog entry) and its name is
// ProfileJobName (docs/job-model/spec.md items 2 and 5); the per-repository
// jobs, their service accounts and the per-account project jobs and their
// service accounts are retired by `fugaro update` (J5a) and planned by nothing
// (J5c, JX7). J5d deletes the functions that named them — JobName,
// ServiceAccountID, ProjectJobName and ProjectServiceAccountID — and with them
// the project module (internal/infra/projectjobs.go and
// deploy/terraform/gcp/modules/project) and every last caller.
//
// It is a source census and not a behaviour test because that is the property
// J5d is: a behavioural test would show one caller still naming an old job;
// this one shows there is no such caller left, in any package, including the
// ones nobody has written yet (the red step: it fails while names.go's four
// functions exist).
//
// The census names the old names as this package's callers spell them — gcp's
// package is the only one that may call them — and reads the bare names only
// inside this package, where the definitions live. identitywire.JobName is a
// different type (the full resource name of one Cloud Batch job) and is none of
// this census's business, so a bare JobName outside internal/backend/gcp is
// never an offence.
//
// Each offence names the file that carries the name, so the fix is the file and
// not a guess.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// oldNameCensusREs match the four functions as a caller in another package
// writes them: the package qualifier, then the name as a whole word.
var oldNameCensusREs = []*regexp.Regexp{
	regexp.MustCompile(`\bgcp\.JobName\b`),
	regexp.MustCompile(`\bgcp\.ServiceAccountID\b`),
	regexp.MustCompile(`\bgcp\.ProjectJobName\b`),
	regexp.MustCompile(`\bgcp\.ProjectServiceAccountID\b`),
}

// oldNameCensusBareREs match the same four as this package writes them: the
// bare name, whole-word, so that a definition or an in-package call is an
// offence and ProfileJobName, ProjectJobName, BuildServiceAccountID and their
// neighbours (whose names contain these as a suffix) are not.
var oldNameCensusBareREs = []*regexp.Regexp{
	regexp.MustCompile(`\bJobName\b`),
	regexp.MustCompile(`\bServiceAccountID\b`),
	regexp.MustCompile(`\bProjectJobName\b`),
	regexp.MustCompile(`\bProjectServiceAccountID\b`),
}

func TestNoOldJobNames(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(root, "internal", "backend", "gcp")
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
		// A test names an old job on purpose (a fixture, or this census): only
		// the code that ships is the subject.
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		scanned++
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		res := oldNameCensusREs
		if filepath.Dir(path) == pkgDir {
			res = append(res, oldNameCensusBareREs...)
		}
		for _, re := range res {
			if re.Match(body) {
				offences = append(offences, rel+" names "+re.String())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A walk that silently lost the tree would pass by looking at nothing: the
	// repository holds hundreds of non-test .go files, so a small count means
	// the walk went wrong.
	if scanned < 100 {
		t.Fatalf("the census read %d non-test .go files, which is too few for this repository", scanned)
	}
	if len(offences) > 0 {
		t.Fatalf("the old job names go (job-model J5d: a job is a profile and a catalog entry, and the per-repository and per-account jobs are retired): these files still name one:\n  %s",
			strings.Join(offences, "\n  "))
	}
}
