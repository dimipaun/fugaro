package gcp

// names_variant_test.go is job-model JX9's census: the per-account job variant
// is gone from the code that ships.
//
// Under the job model a job is (profile, catalog entry) and the Claude account
// a run uses is its identity, served by the credentials service and never a job
// axis (docs/job-model/spec.md items 2 and 4): the account selects a
// credential, not a job. WorkflowVariant — the name it joined out of a workflow
// and an account name, and the account, secret and service account derived from
// it — is retired by `fugaro update` (J5a). JX9 deletes the function from this
// package, and with it every other non-test caller.
//
// It is a source census and not a behaviour test because that is the property
// JX9 is: a behavioural test would show one caller still deriving the variant;
// this one shows there is no such caller left, in any package, including the
// ones nobody has written yet (the red step: it fails while names.go's
// WorkflowVariant and validWorkflowVariantToken exist).
//
// Each offence names the file that carries the name, so the fix is the file and
// not a guess.

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// variantCensusNames are the names that mean "this code derives the retired
// per-account job variant": WorkflowVariant itself and the token validator it
// is the only caller of.
var variantCensusNames = []string{
	"WorkflowVariant",
	"validWorkflowVariantToken",
}

func TestNoWorkflowVariant(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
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
		// A test names the variant on purpose (a fixture, or this census):
		// only the code that ships is the subject.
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
		for _, name := range variantCensusNames {
			if bytes.Contains(body, []byte(name)) {
				offences = append(offences, rel+" names "+name)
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
		t.Fatalf("the per-account job variant leaves both backends, the account config, the sweeper and the runner (job-model JX9: a job is a profile and a catalog entry, and a Claude account is a run's identity, not a job axis): these files still name it:\n  %s",
			strings.Join(offences, "\n  "))
	}
}
