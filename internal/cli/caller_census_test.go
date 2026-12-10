package cli

//fugaro:labels unplaced

// caller_census_test.go is job-model JX6's census: no command and no doctor
// report derives a job, an account or a secret per named Claude account.
//
// It is a source census and not a behaviour test because that is the property
// JX6 is. Under the job model a run's job is (profile, catalog entry) and the
// Claude account a run uses is its identity, served by the credentials service
// and never a job axis (docs/job-model/spec.md items 2 and 4): the account
// selects a credential, not a job. The per-account job — the variant
// gcp.WorkflowVariant joins out of a workflow and an account name, and the
// account and secret derived from it — is retired by `fugaro update` (J5a). A
// behavioural test would show one launch still deriving it; this one shows
// there is no such launch, doctor report or command left, including the ones
// nobody has written yet (the red step: it fails while cloud.go's jobWorkflow
// and its callers exist).
//
// Each offence names the file and the name it carries, so the fix is the file
// and not a guess.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// callerCensusDerivations are the names that mean "this code derives a job, an
// account or a secret per named Claude account": gcp.WorkflowVariant itself,
// and the CLI's own wrapper around it. WorkflowVariant is JX9's to delete from
// the backends; this census is what keeps the CLI from reaching for it while
// it is still defined.
var callerCensusDerivations = []string{
	"WorkflowVariant",
	"jobWorkflow",
}

func TestNoCallerDerivesAJobPerAccount(t *testing.T) {
	root := consoleBoundaryRoot(t)
	files, err := consoleBoundaryWalk(root, consoleBoundaryIgnoredDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	var offences []string
	scanned := 0
	for _, rel := range files {
		// Only this package's product is the census's subject: a test stubs a
		// per-account job on purpose (a fixture), and another package's caller
		// is JX7's and JX9's to remove.
		if !strings.HasPrefix(rel, "internal/cli/") || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading %s: %v", rel, err)
		}
		scanned++
		for _, name := range callerCensusDerivations {
			if bytes.Contains(body, []byte(name)) {
				offences = append(offences, rel+" names "+name)
			}
		}
	}
	// A scan that silently lost the package would pass by looking at nothing:
	// internal/cli holds hundreds of non-test .go files (many of them command
	// families), and it found few only if the walk went wrong.
	if scanned < 100 {
		t.Fatalf("the census read %d non-test .go files under internal/cli, which is too few for this package", scanned)
	}
	if len(offences) > 0 {
		t.Fatalf("no command or doctor report derives a job per named Claude account (job-model JX6, spec items 2 and 4): the account selects a credential, not a job, and these files still derive one:\n  %s",
			strings.Join(offences, "\n  "))
	}
}
