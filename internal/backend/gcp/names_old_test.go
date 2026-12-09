package gcp

// names_old_test.go is job-model J5d-b's check: JobName, ServiceAccountID,
// ProjectJobName and ProjectServiceAccountID are deleted, and with them
// internal/infra/projectjobs.go and deploy/terraform/gcp/modules/project/.
//
// It cannot hold today. The names are still reached by code that ships — 33
// call sites in 13 files, every one of them a task the plan lists separately
// and that is not merged — so the four functions cannot go, and the plan's own
// edge for J5d-b ("Depends on: J5d-a, behaviour: nothing calls the names")
// does not hold: J5d-a left the launcher's reporting, the credentials service,
// internal/infra/spec.go and the cli fixtures behind. What the test does
// instead is hold the surface and arm itself: the file list below is the whole
// of the callers left, a file that joins it fails the test, a file that leaves
// it fails too, and the day the list is empty the test asserts the deletions
// themselves. It is a budget and not a census like names_variant_test.go,
// which is the shape JX6, JX7 and JX9's own checks carry.
//
// Each offence names the file and the name it carries, so the fix is the file
// and not a guess.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// oldJobNameFiles is the whole surface of the names J5d deletes: for each one,
// every non-test .go file that still names it, either as gcp.<name> or — in
// this package, where the name needs no qualifier — as <name>(. It is sorted
// so the diff of a shrinking list reads as one.
var oldJobNameFiles = map[string][]string{
	"JobName": {
		"internal/backend/batch/batch.go",
		"internal/backend/codec.go",
		"internal/backend/deployedjob.go",
		"internal/backend/gcp/names.go",
		"internal/backend/gcp/run.go",
		"internal/budget/sweep.go",
		"internal/cli/doctor_brokering.go",
		"internal/cli/history.go",
		"internal/infra/spec.go",
		"internal/runner/projectjob.go",
	},
	"ServiceAccountID": {
		"internal/backend/batch/account.go",
		"internal/backend/batch/batch.go",
		"internal/backend/gcp/names.go",
		"internal/cli/credentials_serve.go",
		"internal/cli/doctor.go",
		"internal/cli/doctor_brokering.go",
		"internal/cli/doctor_secret_readers.go",
		"internal/cli/project_status.go",
		"internal/cli/run.go",
		"internal/credsvc/review.go",
		"internal/credsvc/server.go",
		"internal/infra/spec.go",
		"internal/infra/tf/cover.go",
		"internal/infra/tfvars.go",
	},
	"ProjectJobName": {
		"internal/backend/backend.go",
		"internal/backend/batch/account.go",
		"internal/backend/batch/batch.go",
		"internal/backend/deployedjob.go",
		"internal/backend/gcp/names.go",
		"internal/cli/project_job.go",
		"internal/config/claude_accounts.go",
		"internal/credsvc/review.go",
		"internal/gcpfake/run.go",
		"internal/infra/projectjobs.go",
		"internal/infra/tfvars.go",
		"internal/runner/projectjob.go",
		"internal/sharedjob/sharedjob.go",
		"internal/watch/facts.go",
	},
	"ProjectServiceAccountID": {
		"internal/backend/gcp/names.go",
		"internal/cli/doctor_secret_readers.go",
		"internal/cli/project_job.go",
		"internal/cli/run.go",
		"internal/cli/tell.go",
		"internal/credsvc/review.go",
		"internal/credsvc/server.go",
		"internal/infra/projectjobs.go",
		"internal/infra/tf/cover.go",
		"internal/infra/tfvars.go",
		"internal/sharedjob/sharedjob.go",
	},
}

// oldJobNameNames is the four names themselves, written out and not read from
// oldJobNameFiles: the map below is the callers left, and it is empty in
// exactly the state the deletion half of the test runs in, so a loop over its
// keys would check nothing the day the last caller goes.
var oldJobNameNames = []string{
	"JobName",
	"ProjectJobName",
	"ProjectServiceAccountID",
	"ServiceAccountID",
}

// oldJobNameRE matches one name the way another package carries it. The word
// boundaries are what keep the four apart: ProjectServiceAccountID does not
// name ServiceAccountID, and ProjectJobName does not name JobName.
func oldJobNameRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`\bgcp\.` + name + `\b`)
}

// oldJobNameBareRE matches one name as this package carries it, where the
// qualifier would be a self-reference. It is scoped to this package and never
// applied to another: identitywire.JobName is another package's function, and
// a comment elsewhere that writes the name bare is prose about this one, not a
// caller.
func oldJobNameBareRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`\b` + name + `\(`)
}

// oldJobNamePaths are the two things J5d-b deletes beside the names, checked
// the moment the last caller goes: the per-account deployer and the Terraform
// module every installation's root still sources.
var oldJobNamePaths = []string{
	"internal/infra/projectjobs.go",
	"deploy/terraform/gcp/modules/project",
}

// oldJobNameDefinitionRE matches one name's own declaration in this package,
// which is what the deletion removes.
func oldJobNameDefinitionRE(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^func ` + name + `\(`)
}

func TestNoOldJobNames(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string][]string, len(oldJobNameFiles))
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
		// A test names the old names on purpose (a fixture, or this census):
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
		inThisPackage := strings.HasPrefix(rel, "internal/backend/gcp/")
		for _, name := range oldJobNameNames {
			if oldJobNameRE(name).Match(body) || (inThisPackage && oldJobNameBareRE(name).Match(body)) {
				found[name] = append(found[name], rel)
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

	var offences []string
	for _, name := range oldJobNameNames {
		want := oldJobNameFiles[name]
		got := found[name]
		sort.Strings(got)
		wantSet := make(map[string]bool, len(want))
		for _, f := range want {
			wantSet[f] = true
		}
		gotSet := make(map[string]bool, len(got))
		for _, f := range got {
			gotSet[f] = true
		}
		for _, f := range got {
			if !wantSet[f] {
				offences = append(offences, f+" now names "+name+", which J5d deletes: the surface may only shrink, so a new caller is a defect")
			}
		}
		for _, f := range want {
			if !gotSet[f] {
				offences = append(offences, f+" no longer names "+name+": delete it from oldJobNameFiles, which is the list J5d is emptying")
			}
		}
	}
	if len(offences) > 0 {
		t.Fatalf("the old job names leave with their last callers (job-model J5d, F1, F11, F30: a job is a profile and a catalog entry, and a Claude account is a run's identity, not a job axis). JobName, ServiceAccountID and ProjectJobName's triple are still reached, on purpose, until every installation has run the job model's migration; the list in oldJobNameFiles is the whole of that surface and may only shrink:\n  %s",
			strings.Join(offences, "\n  "))
	}

	// The surface is not empty yet, so the names cannot go: say what is left
	// rather than report a deletion that has not happened.
	left := 0
	for _, files := range oldJobNameFiles {
		left += len(files)
	}
	if left > 0 {
		t.Logf("the four old job names are still reached by %d files; J5d-b's deletion waits on the callers that ship, and this test asserts it the moment the list is empty", left)
		return
	}

	// The last caller is gone: nothing may be left of the old model.
	var owed []string
	namesSrc, err := os.ReadFile(filepath.Join(root, "internal", "backend", "gcp", "names.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range oldJobNameNames {
		if oldJobNameDefinitionRE(name).Match(namesSrc) {
			owed = append(owed, "internal/backend/gcp/names.go still defines "+name)
		}
	}
	for _, rel := range oldJobNamePaths {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			owed = append(owed, rel+" still exists")
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if len(owed) > 0 {
		t.Fatalf("no caller names the old job names any more, so the old model goes with them (job-model J5d-b):\n  %s",
			strings.Join(owed, "\n  "))
	}
}
