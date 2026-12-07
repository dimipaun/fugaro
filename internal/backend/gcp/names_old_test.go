package gcp

// names_old_test.go is job-model J5d's ratchet over the names J5d deletes:
// JobName, ServiceAccountID and ProjectJobName's triple.
//
// It is a *budget* and not a census like names_variant_test.go, because the
// property J5d is — no caller left — does not hold yet: all four functions are
// still reached by code that ships, each for a reason that is deliberate and
// not a leftover. The deletion follows the job switch's drain by one release: a
// job with a run executing on it is never retired (internal/cli's
// rootRetireHolds), and a kept job is carried whole into the document the plan
// is made from (carryKeptProjectJobs), so the module that declares it and the
// names it is declared by have to outlive the switch — a release that removed
// them would plan the delete of a protected job and refuse the update
// (internal/infra's RefuseProjectJobDeletes). What this test does is hold the
// surface: the file list below is the whole of it, a file that joins it fails
// the test, and a file that leaves it fails too, so the list can only be made
// shorter on purpose.
//
// The plan names TestNoOldJobNames for J5d's own check — that the functions,
// internal/infra/projectjobs.go and deploy/terraform/gcp/modules/project/ are
// gone — and that check is J5d's to write when the deletion lands. This file
// reads the names alone, and is the red step J5d can have today.
//
// The callers, and why each one is live:
//
//   - JobName and ServiceAccountID are the per-repository job and its account.
//     A repository whose own root has not been re-applied with the job model's
//     switch keeps its workflow job (G9, D147), and `fugaro update` retires
//     those jobs only once the whole project has switched (J5c, J5a). Until
//     every installation has, the launcher still names the job
//     (internal/cli/launch_budget.go, internal/cli/doctor*), the plan still
//     renders it (internal/infra/spec.go), the Batch backend still launches it
//     (internal/backend/batch, F11) and the backend still reads its task
//     timeout (internal/backend/gcp/run.go's TaskTimeout and JobPath).
//
//   - ProjectJobName and ProjectServiceAccountID are the per-account shared
//     project job and its account, the shape of a launch into a project whose
//     published policy maps no workflow onto a catalog entry
//     (internal/cli/project_job.go's own fallback: "a workflow the mapping
//     does not name keeps that job"). That is a project that has not run the
//     job model's migration, which a CLI newer than its installation still
//     launches into; the same triple is what the credentials service admits
//     (internal/credsvc) and what `fugaro update` deploys
//     (internal/infra/projectjobs.go, modules/project).
//
// The one place to start is internal/infra/projectjobs.go and
// deploy/terraform/gcp/modules/project/: nothing else may drop the triple
// before the deployment that creates those jobs stops creating them, and the
// retirement machinery (internal/infra/retirejobs.go) is what has to carry an
// installation at the previous release across in the same `fugaro update`.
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
		"internal/backend/batch/env.go",
		"internal/backend/codec.go",
		"internal/backend/deployedjob.go",
		"internal/backend/gcp/names.go",
		"internal/backend/gcp/run.go",
		"internal/budget/sweep.go",
		"internal/cli/doctor_brokering.go",
		"internal/cli/history.go",
		"internal/cli/launch_budget.go",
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
		"internal/cli/launch_identity.go",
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
		"internal/cli/launch_identity.go",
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

func TestOldJobNamesOnlyShrink(t *testing.T) {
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
		for name := range oldJobNameFiles {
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
	for name, want := range oldJobNameFiles {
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
}
