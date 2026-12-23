package cli

//fugaro:labels update

import (
	"context"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// update_review_job_test.go is RJ4 of docs/review-job/implementation-plan.md:
// the migration that gives an installation at the previous version the
// implicit review-only job converges with a run in flight.
//
// The claim is the owner's requirement of 2026-11-13 (the review job, option C)
// read against CLAUDE.md's HARD RULE: the job piece 1 deploys (#2523) reaches
// every installation through the one command the user runs, and a run that
// bootstrapped under the release behind is left running by the update that
// deploys it — its records, its ledger and its counters untouched.
//
// The fixture is the update door's own (update_converge_test.go's convergeRig)
// with the credentials service an installation at the previous version holds:
// the block in the installation root's tfvars, on that release's image, and no
// implicit review job beside it, because the release behind has none to write.
// A run of the installation's own repository is in flight across the update,
// and every write it makes afterwards is checked by the same inFlightRun the
// in-flight audit's own test uses.

// anchoredYAML is the fixture's checkout with the gcp_project: line already on
// its default branch.
//
// The line is the one a repository's onboarding writes into the checkout
// (init_anchor.go), and the rig's own file has none: the run under test writes
// it, which leaves the working tree different from the default branch's and
// makes the NEXT run stop for the user over that file (init_repo_target.go,
// resolveRepoTarget). A person meets the same line and merges it — the update
// prints the diff and says so — and what the second update of THIS test is
// about is the review job, not the checkout's onboarding. So the fixture starts
// from the file that person's merge leaves: the installation is the previous
// version's exactly as before, and the checkout is one that has been onboarded.
const anchoredYAML = "version: 1\nproject: aurora\ngcp_project: " + initProject + "\ngit: { provider: github }\nworkflows:\n" +
	"  app: { commands: { build: sh build.sh, test: sh test.sh } }\n" +
	"  api: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// TestUpdateAddsTheImplicitReviewJobAndLeavesARunInFlightRunning: an
// installation at the previous version, with a run in flight, gets no implicit
// review job from `fugaro update` any more (every launch runs on a profile job,
// J5d-a), and the run is left running with every later write landing.
func TestUpdateAddsTheImplicitReviewJobAndLeavesARunInFlightRunning(t *testing.T) {
	r := newConvergeRigYAML(t, managedV3Node("github/acme/app"), anchoredYAML)
	// The credentials service an installation at the previous version holds:
	// the block in the installation root's tfvars, on that release's image,
	// with the outputs the module publishes beside it (the installation stage
	// refuses the half-carried state, a tfvars block whose outputs name no
	// service) and the installation root's plan holding the revision this run
	// moves. What the fixture does NOT hold is the review job: the release
	// behind deploys none, which is the fact this test is about.
	publishCredentialsImage(t, r.imagesRig, convergeRelease)
	seedCredentialsService(t, r.imagesRig, oldCredentialsRef(convergePrev))
	// That release recorded its claim-signing deploy; without the record the
	// run in flight below holds the image, and with it the required CLI.
	seedRepoClaimDeploy(t, r.imagesRig)
	r.script["show -json"] = r.script["show"]
	r.script["plan@installation"] = map[string]any{"exit": 2}
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRef())...)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.save(t)

	run := startRunInFlight(t, r)

	convergeOn(t, r, []string{"policy-rules-skew", "policy-older-than-binary", "repo-plugin-pin"})

	// The implicit review job is a per-account job of the old axes, which every
	// launch has left for the profile jobs (J5d-a): the update deploys none.
	if got := reviewJobsHanded(t, r); len(got) != 0 {
		t.Errorf("after one fugaro update the installation hands terraform review jobs %v; want none, the old axes are retired", got)
	}

	// What the run in flight holds, right after the update: it is still the run
	// the database counts as running, on the registry entry it bootstrapped
	// with, and its record is the one it wrote for itself. No step of the update
	// writes either, and the job the update adds is a create beside them.
	if got := r.db.Value(budget.PathAgent(run.slug, inFlightRunID)); got == nil {
		t.Errorf("the run's registry entry is gone after the update: %s reads nothing, so the update took the run in flight out of what the database counts as running", budget.PathAgent(run.slug, inFlightRunID))
	}
	ctx := context.Background()
	rec, err := run.store.ReadRecord(ctx)
	if err != nil {
		t.Fatalf("the run's record could not be read after the update: %v", err)
	}
	if rec.Status != runstore.StatusRunning || rec.Stage != "implement" {
		t.Errorf("the run's record reads status %q stage %q after the update, want the running/implement it bootstrapped with: the update rewrote a record a run holds", rec.Status, rec.Stage)
	}

	// And every write the run makes afterwards still lands: its lease, the
	// ledger and the counters that lease settles, the outcome it ends with, its
	// record and its review session. This is the half of the claim that is about
	// the run and not about the job.
	run.laterWrites(t, r)

	// Later updates still add none, and the run in flight stays untouched.
	for i := 0; i < 2; i++ {
		if so, se, err := executeStdin(t, "", "update"); err != nil {
			t.Fatalf("a later fugaro update was refused: %v\n%s\n%s", err, so, se)
		}
		if got := reviewJobsHanded(t, r); len(got) != 0 {
			t.Errorf("a later fugaro update hands terraform review jobs %v; want none", got)
		}
	}
	if _, err := run.store.ReadRecord(ctx); err != nil {
		t.Fatalf("the run's record could not be read back after the second update: %v", err)
	}
}

// reviewJobsHanded is the review-only job set the installation root's tfvars
// carry after a run: the document every stage of the run plans the root from, so
// it is what terraform is handed, and the one a test reads to say what the
// update deployed.
func reviewJobsHanded(t *testing.T, r *convergeRig) map[string]map[string]any {
	t.Helper()
	raw, _ := r.tfvars(t)["project_review_jobs"].(map[string]any)
	out := make(map[string]map[string]any, len(raw))
	for name, entry := range raw {
		if job, ok := entry.(map[string]any); ok {
			out[name] = job
		}
	}
	return out
}
