package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// releaseL8 is the base image of release A: the launch gate that judges a
// recipe copy, the recipes folder, ab.repos and a lifted key (l8Since) lets it
// through.
const releaseL8 = "ghcr.io/dimipaun/fugaro-base:" + l8Since

// nodeRelease is the release that introduced the policy node's current version
// (projectpolicy.VersionSince): the floor of every fixture whose launch must
// pass the launcher's policy gate, which holds a job image to the release that
// introduced the node version it is about to read (policyImageGate). A fixture
// that publishes a policy and then launches needs it, whether the launch's
// image is the installation's base (base_images, a checkout: clone workflow) or
// a build record of its own.
var nodeRelease = projectpolicy.VersionSince[projectpolicy.Version]

// releasePolicy is a derived base image at that release. It is the newest of
// the fixtures' base images, so a fixture that publishes a policy and then
// launches needs this one and not releaseIdentity.
var releasePolicy = "ghcr.io/dimipaun/fugaro-base:" + nodeRelease

// devBase is a development base image (not a release): its age is the build
// record's built_at, the only thing the image gates can tell from it.
const devBase = "europe-docker.pkg.dev/p/r/fugaro-base:dev-abc"

// writeBuildRecordAt is writeBuildRecord with the record's built_at.
func writeBuildRecordAt(t *testing.T, f *cloudFixture, slug, workflow, baseRef string, builtAt time.Time, sealed bool) {
	t.Helper()
	data, err := json.Marshal(imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: workflow, BaseRef: baseRef, FugaroVersion: "0.5.0", BuiltAt: builtAt, SealedBudgetToken: sealed})
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, imagecheck.RecordKey(slug, workflow), string(data))
}

// writeBuildRecordInto is writeBuildRecord for a test that launches through an
// environment whose records bucket is its own (memEnv, gcsEnv): a launch now
// asks the service for its run's ticket and signs nothing itself, so the
// identity gate judges the image it would start (LM18) and the record has to
// stand in the bucket that launch reads it from.
func writeBuildRecordInto(t *testing.T, env *cloudEnv, slug, workflow, baseRef string) {
	t.Helper()
	data, err := json.Marshal(imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: workflow, BaseRef: baseRef, FugaroVersion: "0.5.0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.bucket.Bucket.WriteAll(context.Background(), imagecheck.RecordKey(slug, workflow), data, nil); err != nil {
		t.Fatal(err)
	}
}

// removeBuildRecord deletes the fixture's build record of acme/app's web
// workflow, the one newLaunchBudget writes.
func removeBuildRecord(f *cloudFixture) error {
	return os.Remove(filepath.Join(f.dir, "runs", filepath.FromSlash(imagecheck.RecordKey(appSlug, "web"))))
}

// envRecorder keeps the two environment lists apart: a backend that wraps the
// fixture's own and records what the launcher handed it, then launches.
type envRecorder struct {
	backend.Backend
	env, secretEnv []string
	// timeout is the task timeout the launcher named, which the backend turns
	// into the execution's own by adding backend.TaskTimeoutSlack to it.
	timeout time.Duration
}

func (b *envRecorder) Launch(ctx context.Context, spec backend.LaunchSpec) (backend.ExecutionRef, error) {
	b.env, b.secretEnv, b.timeout = spec.Env, spec.SecretEnv, spec.Timeout
	return b.Backend.Launch(ctx, spec)
}
