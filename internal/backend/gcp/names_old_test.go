package gcp

// names_old_test.go is job-model J5d's census: the old job-name functions are
// gone from every file in the repository.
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
// Test files are scanned too. The acceptance is that the functions go "with
// their last callers", and a test file is a caller: 121 of them call the four
// functions today, and every one of them stops compiling the moment the
// functions are deleted. A census that skipped _test.go would pass while the
// tree was unbuildable, and the plan's command (go build ./... && go test
// ./internal/backend/gcp/ -run TestNoOldJobNames) compiles no test file outside
// this package, so nothing else in it would catch that. A test that genuinely
// needs an old name — a fixture, or this census — spells it itself, without the
// gcp qualifier (identitywire.JobName, the full resource name of one Cloud
// Batch job, is a different type and none of this census's business).
//
// Each offence names the file that carries the name, so the fix is the file and
// not a guess.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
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

// oldNameCensusSource is this file — the one exemption, because it spells the
// four names itself in the patterns below. It is taken from the runtime rather
// than written as a string literal so that the census owes no path its own
// reader would have to be told about (docs/ci-affected-tests/read-map.json).
var _, oldNameCensusSource, _, _ = runtime.Caller(0)

func TestNoOldJobNames(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(root, "internal", "backend", "gcp")
	byFile := map[string][]string{}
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
		if filepath.Ext(path) != ".go" || path == oldNameCensusSource {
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
				byFile[rel] = append(byFile[rel], re.String())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// A walk that silently lost the tree would pass by looking at nothing: the
	// repository holds hundreds of .go files, tests included, so a small count
	// means the walk went wrong.
	if scanned < 100 {
		t.Fatalf("the census read %d .go files, which is too few for this repository", scanned)
	}
	if len(byFile) > 0 {
		files := make([]string, 0, len(byFile))
		for f := range byFile {
			files = append(files, f)
		}
		sort.Strings(files)
		offences := make([]string, 0, len(files))
		for _, f := range files {
			offences = append(offences, f+" names "+strings.Join(byFile[f], ", "))
		}
		t.Fatalf("the old job names go (job-model J5d: a job is a profile and a catalog entry, and the per-repository and per-account jobs are retired): %d files still name one:\n  %s",
			len(files), strings.Join(offences, "\n  "))
	}
}
