package cli

//fugaro:labels launch

import (
	"context"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// batchBlockForLaunch is the `batch:` block an installation that selected the
// backend carries (init_compute writes it on a provisioning apply), enough of
// it for the backend to open: every field CheckOptions requires, pointed at no
// cloud at all. The launches below refuse before any Batch call is made, so no
// endpoint of the block is ever asked anything -- what the block is here for is
// that the launch opens the backend the config selects and reaches the gates
// with one, which is where the refusal lives.
const batchBlockForLaunch = "backend: cloud-batch\n" +
	"batch:\n" +
	"  image: us-east5-docker.pkg.dev/proj-1234/fugaro/fugaro:1\n" +
	"  machine_type: e2-standard-4\n" +
	"  boot_image: projects/proj-1234/global/images/family/fugaro-base\n" +
	"  network: projects/proj-1234/global/networks/fugaro\n" +
	"  subnetwork: projects/proj-1234/regions/us-east5/subnetworks/fugaro\n" +
	"  service_account: fugaro-runs@proj-1234.iam.gserviceaccount.com\n"

// batchBlockOptedIn is the same block with the opt-in fact on it (BR1, R3,
// D3110): the launch gate reads the fact from the block this machine holds, and
// a launch on this backend proceeds only where it is `in`.
const batchBlockOptedIn = batchBlockForLaunch + "  opt_in: in\n"

// TestAnUnservedRepositoryIsRefusedOnBatchWithItsFix is BR11's launcher half
// (D3104): a Batch job mounts nothing, so a launch on the Batch backend whose
// repository the credentials service does not serve is refused before anything
// of it is created, with the fix that changes that. The run such a launch would
// start holds no model credential at all -- not the repository's own, which
// nothing mounts, and not the service's, which this installation cannot reach
// for it -- and it would hold none silently, failing at its first model call
// with a Task already created, a claim already taken and a token already
// minted.
//
// The rows are the switch's conditions taken one at a time, because the
// refusal is one sentence for all of them and a gate that judged any one of
// them wrongly would be a launch refused that the service serves, or admitted
// that it does not. What makes the refusal the gate's and not a launch's own is
// the Cloud Run row: the same installation, the same repository and the same
// unserved pair are a launch Cloud Run admits, because a Cloud Run run's job
// carries its own mounts where the service does not serve it (G17). The gate is
// called directly, the way the Batch half of the proxy gate is (G14) and for
// the same reason: what refuses is a fact about the backend and the switch, and
// a launch that reaches it needs a whole fixture (a build record, an image, a
// job) that has nothing to do with it.
//
// Mutation (drop the gate's second half, or its backend comparison): the first
// two rows launch, or every Cloud Run launch of an unserved repository is
// refused with it.
func TestAnUnservedRepositoryIsRefusedOnBatchWithItsFix(t *testing.T) {
	for _, tc := range []struct {
		name     string
		block    string
		switchOn bool
		be       backend.Codec
		refused  bool
	}{
		{"an installation that carries no credentials service, on Batch", batchBlockOptedIn, true, backend.BatchCodec(), true},
		{"a repository the service serves, on Batch", batchBlockOptedIn + proxiedBlock, true, backend.BatchCodec(), false},
		{"the same unserved repository, on Cloud Run", "", true, backend.CloudRunCodec(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			addProxiedRepo(t, f, releasePolicy, tc.block, tc.switchOn)
			publishPolicy(t, f, proxiedPolicy)
			_, spec := proxiedLaunchSpec()
			env := fileEnv(t, f.cloudFixture)
			env.be = backendNamed{codec: tc.be}
			err := batchLaunchRefusal(context.Background(), env, spec)
			switch {
			case tc.refused && err == nil:
				t.Fatal("a Batch launch of a repository the credentials service does not serve was admitted: it would start a run holding no model credential at all (D3104)")
			case tc.refused:
				if ExitCode(err) != ExitUserError {
					t.Errorf("the refusal is not a user error: %v", err)
				}
				for _, want := range []string{backend.CloudBatch, "credentials service", spec.Repo, selfCommand() + " update", "cloud-run"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
			case err != nil:
				t.Fatalf("a launch the service serves, or one on another backend, was refused: %v", err)
			}
		})
	}
}

// TestTheRefusalComesBeforeTheMint is the other half of BR11's launcher
// acceptance: the refusal is a gate, so it comes before the claim and before
// the budget token is minted -- a launch refused for holding no credential must
// not have spent one. It runs the command a person runs, on an installation
// whose config selects the Batch backend, and holds the two things the order is
// made of: nothing was minted (the IAM signer was never asked, and the bucket
// holds no token object) and nothing was launched (no execution, no stored
// task). A gate moved below the mint would fail here and nowhere else.
//
// Mutation (drop the call, or move it out of freshLaunchGates and into the
// launch after the mint): the launch goes on, and the assertions below are
// what fails -- the signer was asked and the bucket holds a token object.
func TestTheRefusalComesBeforeTheMint(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	f.appendConfig(t, batchBlockForLaunch)
	_, _, err := runBudget(t)
	if ExitCode(err) != ExitUserError || err == nil {
		t.Fatalf("a Batch launch of a repository the credentials service does not serve: err = %v, want a refusal", err)
	}
	for _, want := range []string{backend.CloudBatch, "credentials service", selfCommand() + " update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if n := len(f.iam.SignCalls()); n != 0 {
		t.Errorf("the refusal minted a budget token: %d signing call(s) reached the IAM fake", n)
	}
	if n := len(askedTickets(t, f.service)); n != 0 {
		t.Errorf("a refused launch asked the credentials service for a run's identity %d time(s), want none", n)
	}
	if launchedAny(f) {
		t.Error("the refused launch started an execution")
	}
	if storedTask(t, f.cloudFixture) {
		t.Error("the refused launch stored a task")
	}
}

// TestABatchLaunchWithoutTheOptInIsRefusedWithItsFix is BR1's gate at the
// launcher (R3, R17, O15): a launch on this backend whose block carries no
// opt-in fact, or carries the written withdrawal, is refused before anything is
// created -- and the fix names the write that publishes the fact and the
// `fugaro update` that applies the installation to it.
//
// The three states are one row each, because they are one refusal with one fix
// and the sentence has to name the state it found: an installation that never
// opted in is not one an operator opted out, and a person told "not opted in"
// by an installation that recorded the withdrawal would not know the fact had
// ever been written.
//
// The rows are judged on a repository the credentials service really serves
// (the block and the repository's own record are the admitted pair), so what
// refuses is the fact alone: drop the gate and the first two rows are launches
// this installation would make.
func TestABatchLaunchWithoutTheOptInIsRefusedWithItsFix(t *testing.T) {
	withdrawn := &localcfg.Batch{OptIn: localcfg.BatchOptInWithdrawn}
	for _, tc := range []struct {
		name    string
		fact    *localcfg.Batch
		be      backend.Codec
		refused bool
	}{
		{"an installation whose block carries no opt-in fact", nil, backend.BatchCodec(), true},
		{"an installation whose block records the withdrawal", withdrawn, backend.BatchCodec(), true},
		{"an installation that opted in", &localcfg.Batch{OptIn: localcfg.BatchOptInOn}, backend.BatchCodec(), false},
		{"the same installation with no fact, on Cloud Run", nil, backend.CloudRunCodec(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			addProxiedRepo(t, f, releasePolicy, proxiedBlock, true)
			publishPolicy(t, f, proxiedPolicy)
			_, spec := proxiedLaunchSpec()
			env := fileEnv(t, f.cloudFixture)
			env.be = backendNamed{codec: tc.be}
			env.lc.Batch = tc.fact
			err := batchLaunchRefusal(context.Background(), env, spec)
			switch {
			case tc.refused && err == nil:
				t.Fatal("a Batch launch of an installation that has not opted in was admitted: the run it starts holds no identity, since the ticket is what the service issues and the fact is what puts the service there (R3, R17)")
			case tc.refused:
				if ExitCode(err) != ExitUserError {
					t.Errorf("the refusal is not a user error: %v", err)
				}
				for _, want := range []string{"batch.opt_in", spec.Repo, backend.CloudBatch, selfCommand() + " update", "backends use cloud-batch", "nothing was created"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				state := "absent"
				if tc.fact != nil {
					state = "withdrawn"
				}
				if !strings.Contains(err.Error(), state) {
					t.Errorf("the refusal does not say the fact is %s: %v", state, err)
				}
			case err != nil:
				t.Fatalf("a launch the installation opted in for, or one on another backend, was refused: %v", err)
			}
		})
	}
}

// batchLaunchWorld is one launch on an installation that selected the Batch
// backend: the Cloud Batch fake the CLI must never create a job on, and the
// credentials service's launch route.
type batchLaunchWorld struct {
	f     *cloudFixture
	bf    *gcpfake.Batch
	route *routeFake
	env   *cloudEnv
	spec  *task.Spec
}

const batchJobFull = "projects/proj-1234/locations/us-east5/jobs/fugaro-acme-app-web-0123456789ab"

func batchStart() (int, []byte) {
	return http.StatusOK, jsonBody(identitywire.LaunchResponse{Execution: batchJobFull, Job: path.Base(batchJobFull), LogURL: "https://logs.example/b1"})
}

// newBatchLaunchWorld opens the real backend from the installation's config
// against the fakes, so what a launch does here is what a launch does.
func newBatchLaunchWorld(t *testing.T) *batchLaunchWorld {
	t.Helper()
	bf := gcpfake.NewBatch(t)
	bf.Project, bf.Region = "proj-1234", "us-east5"
	f := newCloudFixture(t, "batch: "+bf.URL+"/")
	f.appendConfig(t, batchBlockOptedIn)
	env := fileEnv(t, f)
	be, err := backend.Open(context.Background(), env.lc.Backend(), cloudOpeners(env.lc, gcp.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	env.be = be
	return &batchLaunchWorld{f: f, bf: bf, route: serveRoute(t, batchStart), env: env, spec: raceSpec(t, env)}
}

func (w *batchLaunchWorld) launch(t *testing.T) error {
	t.Helper()
	_, err := launchRun(context.Background(), w.env, appSlug, w.spec, time.Now())
	if n := len(w.bf.Creates()); n != 0 {
		t.Errorf("the CLI created %d Batch jobs itself", n)
	}
	return err
}

// starts is the route's launch requests, probes left out.
func (w *batchLaunchWorld) starts() []identitywire.LaunchRequest {
	return slices.DeleteFunc(slices.Clone(w.route.reqs), func(r identitywire.LaunchRequest) bool { return r.Probe })
}

func (w *batchLaunchWorld) claimed() bool {
	_, _, err := w.env.bucket.Read(context.Background(), runstore.Open(w.env.bucket.Bucket, appSlug, w.spec.RunID).ClaimKey())
	return err == nil
}

// The service starts a Batch run: the ask names the backend, and the docker and
// services facts of the entry the VM runs, with or without a checkout.
func TestABatchLaunchGoesThroughTheRoute(t *testing.T) {
	for _, tc := range []struct {
		name     string
		catalog  string
		checkout bool
		docker   bool
		services []string
	}{
		{"no catalog", "", false, false, nil},
		{"a docker entry, no checkout", "[docker], services: [postgres]", false, true, []string{"postgres"}},
		{"a docker entry, in the checkout", "[docker], services: [postgres]", true, true, []string{"postgres"}},
		{"an entry with no daemon", "[node]", false, false, nil},
		{"a docker entry built from source", "SOURCE", false, true, []string{"postgres"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newBatchLaunchWorld(t)
			if tc.catalog != "" {
				w.env.lc.ImageCatalog = batchCatalog(t, tc.catalog)
				writeCatalogRecord(t, w.f, appSlug, projectJobMappedEntry, "sha256:"+strings.Repeat("d", 64))
			}
			if tc.checkout {
				projectJobCheckoutYAML(t, localYAML)
			}
			var accounts []string
			prev := slipGrant
			slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
				accounts = append(accounts, req.Account)
				return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
			}
			t.Cleanup(func() { slipGrant = prev })
			if err := w.launch(t); err != nil {
				t.Fatal(err)
			}
			if len(w.route.reqs) != 2 || !w.route.reqs[0].Probe || w.route.reqs[0].Backend != identitywire.LaunchBackendBatch {
				t.Fatalf("requests = %+v, want a probe that names Batch, then the launch", w.route.reqs)
			}
			got := w.route.reqs[1]
			if got.Backend != identitywire.LaunchBackendBatch || got.Docker != tc.docker || !slices.Equal(got.Services, tc.services) {
				t.Errorf("the ask is %+v, want Batch, docker %v and services %v", got, tc.docker, tc.services)
			}
			if tc.checkout && !slices.Equal(accounts, []string{identitywire.BatchJobAccount("proj-1234")}) {
				t.Errorf("the slip names %v, want the Batch account alone", accounts)
			}
			l, err := runstore.Open(w.env.bucket.Bucket, appSlug, w.spec.RunID).ReadLaunch(context.Background())
			if err != nil || l.Execution != batchJobFull || l.Backend != backend.CloudBatch {
				t.Errorf("launch.json = %+v, %v, want the full Batch job name", l, err)
			}
			if err := w.env.checkExecutionName(l.Execution); err != nil {
				t.Errorf("watch, logs and cancel do not follow %s: %v", l.Execution, err)
			}
		})
	}
}

// An entry nothing has built has no image for the VM: refused, with the build.
func TestABatchLaunchOnAnUnbuiltEntryIsRefused(t *testing.T) {
	w := newBatchLaunchWorld(t)
	w.env.lc.ImageCatalog = batchCatalog(t, "SOURCE")
	err := w.launch(t)
	if err == nil || !strings.Contains(err.Error(), "image build "+projectJobMappedEntry+", then update; nothing started") {
		t.Fatalf("err = %v, want the build named", err)
	}
	if n := len(w.starts()); n != 0 || w.claimed() {
		t.Errorf("a refused launch asked the service %d times, claimed %v", n, w.claimed())
	}
}

// batchCatalog is a catalog whose mapped entry carries tags, or is built from a
// source beside a default of another kind.
func batchCatalog(t *testing.T, tags string) *config.Catalog {
	t.Helper()
	doc := "entries:\n  - { name: " + projectJobMappedEntry + ", source: { kind: image, image: ghcr.io/acme/x:1 }, tags: " + tags + " }\n"
	if tags == "SOURCE" {
		doc = "entries:\n" +
			"  - { name: " + projectJobMappedEntry + ", source: { kind: inline }, tags: [docker], services: [postgres] }\n" +
			"  - { name: stock, default: true, source: { kind: image, image: ghcr.io/acme/stock:1 }, tags: [node], services: [redis] }\n"
	}
	var c config.Catalog
	if err := yaml.Unmarshal([]byte(doc), &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

// A bad ask after a probe that passed is not an old service's: the ordinary line.
func TestABatchBadAskAfterTheProbeNamesNoUpdate(t *testing.T) {
	w := newBatchLaunchWorld(t)
	w.route.start = func() (int, []byte) { return routeRefusal(identitywire.LaunchBadAsk) }
	if err := w.launch(t); err == nil || strings.Contains(err.Error(), "update") || !strings.Contains(err.Error(), "refused the launch") {
		t.Errorf("err = %v, want the ordinary refusal", err)
	}
}

// A service behind this release refuses the backend field at the probe.
func TestABatchLaunchOnAnOlderServiceNamesUpdate(t *testing.T) {
	w := newBatchLaunchWorld(t)
	w.route.probe = func() (int, []byte) { return routeRefusal(identitywire.LaunchBadAsk) }
	err := w.launch(t)
	if err == nil || !strings.Contains(err.Error(), selfCommand()+" update") || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a user error that names update", err)
	}
	// The test binary's own path is not what a person reads.
	wantShortLine(t, errors.New(strings.ReplaceAll(err.Error(), selfCommand(), "fugaro")))
	if len(w.starts()) != 0 || w.claimed() {
		t.Errorf("%d starts, claim held %v: want nothing started", len(w.starts()), w.claimed())
	}
}

// An installation that is not opted in is refused by the service and by no
// platform: the line says so and names the fix (#7856).
func TestABatchLaunchTheServiceHasNoOptInForNamesIt(t *testing.T) {
	w := newBatchLaunchWorld(t)
	w.route.start = func() (int, []byte) {
		return http.StatusBadRequest, jsonBody(credsvc.WireError{Error: identitywire.LaunchRejected, Message: identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedNotOptedIn)})
	}
	err := w.launch(t)
	if err == nil || !strings.Contains(err.Error(), "backends use cloud-batch") || strings.Contains(err.Error(), "Google Cloud") {
		t.Fatalf("err = %v, want the missing opt-in and its fix", err)
	}
	wantShortLine(t, err)
	if got := orchestrator.ErrKind(err); got.Dependency != "" || w.claimed() {
		t.Errorf("held against %q, claim held %v: want neither", got.Dependency, w.claimed())
	}
}

// A start Cloud Batch refuses, or leaves open, is not Cloud Run's failure.
func TestABatchStartFailureNeverBlamesCloudRun(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  func() (int, []byte)
		claimed bool
		held    orchestrator.Dependency
	}{
		"rejected":  {func() (int, []byte) { return routeRefusal(identitywire.LaunchRejected) }, false, ""},
		"forbidden": {routeDoor, false, orchestrator.DepCloudBatch},
		"unknown": {func() (int, []byte) {
			return http.StatusServiceUnavailable, jsonBody(credsvc.WireError{Error: identitywire.LaunchUnknown})
		}, true, orchestrator.DepCloudBatch},
	} {
		t.Run(name, func(t *testing.T) {
			w := newBatchLaunchWorld(t)
			w.route.start = tc.answer
			err := w.launch(t)
			if err == nil || strings.Contains(err.Error(), "Cloud Run") {
				t.Fatalf("err = %v, want a failure that does not name Cloud Run", err)
			}
			if got := orchestrator.ErrKind(err); got.Dependency != tc.held {
				t.Errorf("the failure is held against %q, want %q", got.Dependency, tc.held)
			}
			if w.claimed() != tc.claimed {
				t.Errorf("claim held %v, want %v", w.claimed(), tc.claimed)
			}
			if !tc.claimed {
				return
			}
			shortWait(t)
			if err := w.launch(t); err == nil || len(w.starts()) != 1 {
				t.Errorf("the retry = %v with %d starts, want it refused and one start", err, len(w.starts()))
			}
		})
	}
}
