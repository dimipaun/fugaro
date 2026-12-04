package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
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

// TestLaunchRefusesAGoneRepoJob is AS8's red step (R4, F11): a launch that
// would start on the repository's own job — the per-repository job
// launchProjectJobFor answers nil for — reads that job and refuses when it is
// not deployed, before the claim is taken and before a budget token is minted.
// The fixture's installation has published no profile, so the job decision
// leaves the launch on its per-repository job, and that job is absent here:
// without this gate the launch takes the claim and Cloud Run answers 404.
//
// Mutation (run, restore): drop the repoJobGoneRefusal call in launchRun — the
// launch reaches the claim and an execution is created for a job no
// installation has, and the assertions below fail.
func TestLaunchRefusesAGoneRepoJob(t *testing.T) {
	t.Run("no shared job serves the repository", func(t *testing.T) {
		f := newCloudFixture(t)
		env := memEnv(t, f)
		env.be = repoJobGoneBackend{env.be}
		spec := raceSpec(t, env)

		_, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
		if ExitCode(err) != ExitUserError {
			t.Fatalf("a launch of a per-repository job that is gone: err = %v, want a refusal", err)
		}
		for _, want := range []string{gcp.JobName(appSlug, "web"), "fugaro update"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not name %q: %v", want, err)
			}
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none: the refusal must come before the claim", n)
		}
		if asks := askedTickets(t, f.service); len(asks) != 0 {
			t.Errorf("a refused launch asked the service for an identity %d time(s): %v", len(asks), asks)
		}
		s := runstore.Open(env.bucket.Bucket, appSlug, spec.RunID)
		if held, _ := env.bucket.Exists(context.Background(), s.ClaimKey()); held {
			t.Error("a refused launch left the claim held")
		}
	})

	// The other fix the refusal carries (noteUnservedRepo, R4): where no
	// profile serves the repository, `fugaro update` cannot invent one, so the
	// line names the profile the project has yet to add. The policy here has
	// no profiles at all, which is F11's own "no profiles" state.
	t.Run("no profile serves the repository", func(t *testing.T) {
		f := newOffModeBudget(t)
		publishPolicy(t, f, `{"version":11,"allow_repos":["github/acme/*"],"profiles":{}}`)
		env := memEnv(t, f.cloudFixture)
		env.be = repoJobGoneBackend{env.be}
		spec := raceSpec(t, env)

		_, err := launchRun(context.Background(), env, appSlug, spec, time.Now())
		if ExitCode(err) != ExitUserError {
			t.Fatalf("a launch no shared profile serves: err = %v, want a refusal", err)
		}
		profile := projectpolicy.ProfileToAdd(nil, "github")
		if !strings.Contains(err.Error(), "profiles."+profile) {
			t.Errorf("the refusal does not name the profile to add (%s): %v", profile, err)
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})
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
