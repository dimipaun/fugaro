package cli

//fugaro:labels project

import (
	"context"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
)

// repoJobGoneBackend is a backend whose deployment read answers "not deployed"
// for every job: the state a launch meets after `fugaro update` retired the
// repository's own root and moved its launches to a shared job. It delegates
// every other method to the Cloud Run fake, so a launch that does not refuse
// goes on exactly as it would on the real backend.
type repoJobGoneBackend struct{ backend.Backend }

func (repoJobGoneBackend) JobImage(context.Context, string) (string, bool, error) {
	return "", false, nil
}

// TestLaunchKeepsAHeldRepoJob: a per-repository job a retirement held is still
// deployed (rootRetireHolds), so the read finds it and the launch goes on
// exactly as today. The fixture's own job is deployed, as an installation's
// converged job is.
//
// Mutation (run, restore): refuse whenever the read answers, whatever it
// answers — this launch is refused and the execution assertion fails.
func TestLaunchKeepsAHeldRepoJob(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	writeBuildRecordInto(t, env, appSlug, "web", releaseIdentity)
	spec := raceSpec(t, env)

	if _, err := launchRun(context.Background(), env, appSlug, spec, time.Now()); err != nil {
		t.Fatalf("a per-repository job a retirement held was refused: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1: a held job launches as today", n)
	}
}

// TestLaunchSkipsTheReadOnBatch: Cloud Batch starts one job per run and keeps
// none, so its backend answers no deployment read (jobImageReader's own note).
// There is no job to judge and the gate must skip it, not refuse a launch on a
// backend that has no deployed job at all.
func TestLaunchSkipsTheReadOnBatch(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	env.be = backendNamed{codec: backend.BatchCodec()}
	spec := raceSpec(t, env)

	if err := repoJobGoneRefusal(context.Background(), env, appSlug, spec, nil); err != nil {
		t.Fatalf("a Batch launch read a deployed job it does not keep: %v", err)
	}
}

// TestLaunchRefusesAProfileJobThatIsNotDeployed: the policy maps the workflow to
// a profile job `fugaro update` has not deployed (or retired): the launch is
// refused before an execution exists, never a 404 on a launch already paid for.
func TestLaunchRefusesAProfileJobThatIsNotDeployed(t *testing.T) {
	f := newLaunchBudget(t, "off")
	publishPolicy(t, f, projectJobPolicy)
	f.run.RemoveJob(gcp.ProfileJobName("standard", projectJobMappedEntry))
	projectJobCheckout(t)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261017-090000-aaaa", "Add a feature")
	if err == nil {
		t.Fatal("a launch on a profile job that is not deployed was admitted")
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}
