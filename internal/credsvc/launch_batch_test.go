package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/batch"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/routing"
)

const (
	testBatchImage  = "europe-west1-docker.pkg.dev/aurora-dev/fugaro/go@sha256:abc"
	testBatchConfig = `name: aurora
a_key_of_a_newer_release: true
batch:
  image: example.invalid/the-blocks-own:1
  service_account: someone-else@aurora-dev.iam.gserviceaccount.com
  machine_type: e2-standard-4
  boot_image: projects/aurora-dev/global/images/family/fugaro-base
  network: projects/aurora-dev/global/networks/fugaro
  subnetwork: projects/aurora-dev/regions/` + attestedRegion + `/subnetworks/fugaro
  socket_gid: 998
  opt_in: in
`
)

// batchJobsFake is the Cloud Run backend as a Batch launch reads the deployed
// job on it.
type batchJobsFake struct {
	*launchBackendFake
	missing bool
	err     error
	reads   []string
}

func (f *batchJobsFake) JobEnvAndImage(_ context.Context, job string) (map[string]string, string, bool, error) {
	f.reads = append(f.reads, job)
	return map[string]string{"FUGARO_BUCKET": "gs://runs", "FUGARO_BACKEND": "cloud-run"}, testBatchImage, !f.missing, f.err
}

// batchStore is the real store with the two writes of a failed registration.
type batchStore struct {
	rtdbIssuanceStore
	registerErr, withdrawErr error
	// lands applies the registration and still answers registerErr; then runs after it.
	lands bool
	then  func()
}

func (s *batchStore) RegisterJob(ctx context.Context, slug, run string, job identitywire.JobName, id, hash string) error {
	if s.registerErr == nil || s.lands {
		if err := s.rtdbIssuanceStore.RegisterJob(ctx, slug, run, job, id, hash); err != nil {
			return err
		}
	}
	if s.then != nil {
		s.then()
	}
	return s.registerErr
}

func (s *batchStore) Withdraw(ctx context.Context, slug, run, hash string) error {
	if s.withdrawErr != nil {
		return s.withdrawErr
	}
	return s.rtdbIssuanceStore.Withdraw(ctx, slug, run, hash)
}

// lostAnswers loses the answer of a create that reached the platform.
type lostAnswers struct{ on bool }

func (l *lostAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && l.on && r.Method == http.MethodPost {
		resp.Body.Close()
		return nil, errors.New("the connection was reset")
	}
	return resp, err
}

type batchRig struct {
	*launchRig
	bf   *gcpfake.Batch
	jobs *batchJobsFake
	st   *batchStore
	link *fakeVMLink
	lost *lostAnswers
}

func newBatchRig(t *testing.T, mutate ...func(*Config)) *batchRig {
	t.Helper()
	b := &batchRig{bf: gcpfake.NewBatch(t), link: newFakeVMLink(), lost: &lostAnswers{}}
	b.launchRig = newLaunchRig(t, func(_ *svc, cfg *Config) {
		b.jobs = &batchJobsFake{launchBackendFake: cfg.Backend.(*launchBackendFake)}
		b.st = &batchStore{rtdbIssuanceStore: cfg.Identity.Store.(rtdbIssuanceStore)}
		cfg.GCPProject, cfg.Backend, cfg.Identity.Store = testFirebase, b.jobs, b.st
		cfg.Identity.BatchEnabled, cfg.Identity.VMIdentity = true, b.link
		cfg.OpenBatch = func(ctx context.Context, o batch.Options) (*batch.Backend, error) {
			o.GCPProject, o.Region = testFirebase, attestedRegion
			o.Endpoints = batch.Endpoints{Batch: b.bf.URL + "/", NoAuth: true}
			o.HTTPClient = &http.Client{Transport: b.lost}
			return batch.New(ctx, o)
		}
		for _, m := range mutate {
			m(cfg)
		}
	})
	b.served(t)
	b.putTask(`{"run_id":"` + b.run + `","repo":"` + testRepoPath + `","title":"A task","workflow":"web"}`)
	b.publish(testBatchConfig)
	return b
}

func (b *batchRig) publish(doc string) { b.tasks.objs[configMirrorProjectKey] = []byte(doc) }

func (b *batchRig) ask() identitywire.LaunchRequest {
	a := b.launchRig.ask()
	a.Backend = identitywire.LaunchBackendBatch
	return a
}

// variables are the env of the nth created job.
func (b *batchRig) variables(t *testing.T, n int) map[string]string {
	t.Helper()
	var job struct {
		TaskGroups []struct {
			TaskSpec struct {
				Environment struct{ Variables map[string]string }
			}
		}
	}
	raw, err := json.Marshal(b.bf.Creates()[n].Job)
	if err != nil || json.Unmarshal(raw, &job) != nil || len(job.TaskGroups) != 1 {
		t.Fatalf("the created job is not one this test reads: %v %s", err, raw)
	}
	return job.TaskGroups[0].TaskSpec.Environment.Variables
}

// neverLeaks holds that no ticket of a created job reached a log or a line.
func (b *batchRig) neverLeaks(t *testing.T) {
	t.Helper()
	for n := range b.bf.Creates() {
		ticket := b.variables(t, n)[identitywire.TicketEnv]
		if ticket == "" || strings.Contains(b.logs.String(), ticket) || strings.Contains(b.audit.String(), ticket) {
			t.Errorf("job %d: its ticket is missing, in a log or in an audit line", n)
		}
	}
	if len(b.be.launches()) != 0 {
		t.Error("a Batch launch started a Cloud Run job")
	}
}

func TestABatchLaunchStartsExactlyTheDeployedJobsRun(t *testing.T) {
	b := newBatchRig(t)
	a := b.ask()
	a.Docker = true
	if err := b.slips.Create(context.Background(), creds.Slip{ID: "slip-1", Owner: testLauncherSub,
		Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub},
		Slug:     b.slug, Run: b.run, ExpectedAccount: testBatchSA, MaxRuntime: time.Hour}); err != nil {
		t.Fatal(err)
	}
	a.Slip = "slip-1"
	ans := b.launched(t, b.launcherToken(), a)
	creates := b.bf.Creates()
	if len(creates) != 1 || ans.Execution != creates[0].Name {
		t.Fatalf("created %d jobs and answered %q, want the one job", len(creates), ans.Execution)
	}
	rec := b.recordOf(t)
	if string(rec.Job) != ans.Execution || rec.JobID != "uid-1" || rec.ExpectedAccount != testBatchSA {
		t.Errorf("the record names job %q id %q account %q", rec.Job, rec.JobID, rec.ExpectedAccount)
	}
	if m, _ := b.mark(t); m.State != launchStarted {
		t.Errorf("the mark is %q, want started", m.State)
	}
	if len(b.jobs.reads) != 1 || b.jobs.reads[0] != gcpJob(b.launchRig) {
		t.Errorf("the deployed job was read as %v, want one read of the mapped one", b.jobs.reads)
	}
	vars := b.variables(t, 0)
	ticket := vars[identitywire.TicketEnv]
	if rec.TicketHash != identitywire.Digest(ticket) {
		t.Error("the record does not hold the digest of the job's ticket")
	}
	want := map[string]string{
		"FUGARO_BUCKET": "gs://runs", "FUGARO_BACKEND": "cloud-batch", "FUGARO_PROJECT": testProject,
		"FUGARO_GCP_PROJECT": testFirebase, "FUGARO_REGION": attestedRegion, "FUGARO_RUN": b.slug + "/" + b.run,
		"FUGARO_BATCH_JOB": ans.Execution, "FUGARO_DEPLOYED_JOB": gcpJob(b.launchRig),
		"DOCKER_HOST": "unix:///var/run/docker.sock", "FUGARO_CREDENTIALS_SERVICE_URL": testBaseURL,
		"FUGARO_PROVIDER_KEYS_SERVED": "1", "FUGARO_SERVICES": "", "FUGARO_SLIP": "slip-1", identitywire.TicketEnv: ticket,
	}
	if !maps.Equal(vars, want) {
		t.Errorf("the job's env is %v\nwant %v", vars, want)
	}
	raw, _ := json.Marshal(creates[0].Job)
	for _, part := range []string{
		`"serviceAccount":{"email":"` + testBatchSA + `"}`, `"imageUri":"` + testBatchImage + `"`, `"options":"--group-add 998"`,
		`"machineType":"e2-standard-4"`, `"image":"projects/aurora-dev/global/images/family/fugaro-base"`,
		`"network":"projects/aurora-dev/global/networks/fugaro"`,
	} {
		if !strings.Contains(string(raw), part) {
			t.Errorf("the job does not carry %s: %s", part, raw)
		}
	}
	// The run's own VM claims it, and the profile-job account never does.
	b.link.runningJob(testAttestation, rec.Job, rec.JobID, b.now)
	claim := mustBody(t, identitywire.ClaimRequest{Ticket: ticket, Nonce: testNonce, Attestation: testAttestation})
	if resp, body := b.identityE2E.post(t, identitywire.ClaimPath, claim, b.jobToken()); resp.StatusCode != StatusUnverified {
		t.Errorf("the profile-job account's claim is answered %d %s", resp.StatusCode, body)
	}
	vm := b.jobToken(func(c map[string]any) { c["email"] = testBatchSA })
	if resp, body := b.identityE2E.post(t, identitywire.ClaimPath, claim, vm); resp.StatusCode != http.StatusOK {
		t.Errorf("the run's own VM is refused: %d %s", resp.StatusCode, body)
	}
	b.answered(t, b.launcherToken(), a, StatusRequestRefused, identitywire.LaunchLaunched)
	if len(b.bf.Creates()) != 1 {
		t.Error("a second POST started a second job")
	}
	b.neverLeaks(t)
}

func TestABatchLaunchIsRefused(t *testing.T) {
	optIn := func(v string) func(*batchRig) {
		return func(b *batchRig) { b.publish(strings.Replace(testBatchConfig, "opt_in: in\n", v, 1)) }
	}
	foreign := func(field string) func(*batchRig) {
		return func(b *batchRig) {
			b.publish(strings.Replace(testBatchConfig, "  "+field+": projects/aurora-dev/", "  "+field+": projects/aurora-dev-2/", 1))
		}
	}
	for _, tc := range []struct {
		name   string
		config func(*Config)
		rig    func(*batchRig)
		status int
		code   string
		says   string
	}{
		{name: "never opted in", rig: optIn(""), status: StatusRequestRefused, code: identitywire.LaunchRejected, says: identitywire.LaunchRejectedNotOptedIn},
		{name: "withdrawn", rig: optIn("opt_in: withdrawn\n"), status: StatusRequestRefused, code: identitywire.LaunchRejected, says: identitywire.LaunchRejectedNotOptedIn},
		{name: "no batch block", rig: func(b *batchRig) { b.publish("name: aurora\n") }, status: StatusRequestRefused, code: identitywire.LaunchRejected, says: identitywire.LaunchRejectedNotOptedIn},
		{name: "the service's switch is off", config: func(c *Config) { c.Identity.BatchEnabled = false }, status: StatusUnavailable, code: identitywire.RefusalNotServed, says: "fugaro update"},
		{name: "no published config", rig: func(b *batchRig) { delete(b.tasks.objs, configMirrorProjectKey) }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "an unreadable config", rig: func(b *batchRig) { b.publish("name: [") }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "an empty config", rig: func(b *batchRig) { b.publish("") }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "another installation's config", rig: func(b *batchRig) { b.publish(strings.Replace(testBatchConfig, "aurora", "other", 1)) }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "no network", rig: func(b *batchRig) { b.publish("name: aurora\nbatch: {opt_in: in}\n") }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "another project's boot_image", rig: foreign("boot_image"), status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "another project's network", rig: foreign("network"), status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "another project's subnetwork", rig: foreign("subnetwork"), status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "a boot image that climbs out of the project", rig: func(b *batchRig) {
			b.publish(strings.Replace(testBatchConfig, "aurora-dev/global/images", "aurora-dev/../other/global/images", 1))
		}, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "no client", config: func(c *Config) { c.OpenBatch = nil }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "no link to check its VM", config: func(c *Config) { c.Identity.VMIdentity = nil }, status: StatusUnavailable, code: ErrorStateUnavailable},
		{name: "the job is not deployed", rig: func(b *batchRig) { b.jobs.missing = true }, status: StatusRequestRefused, code: identitywire.LaunchNotDeployed},
		{name: "the job cannot be read", rig: func(b *batchRig) { b.jobs.err = errors.New("503") }, status: StatusUnavailable, code: ErrorStateUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBatchRig(t, func(c *Config) {
				if tc.config != nil {
					tc.config(c)
				}
			})
			if tc.rig != nil {
				tc.rig(b)
			}
			b.answered(t, b.launcherToken(), b.ask(), tc.status, tc.code)
			if tc.says != "" {
				_, body := b.post(t, b.launcherToken(), b.ask())
				if !strings.Contains(string(body), tc.says) {
					t.Errorf("the refusal does not say %q: %s", tc.says, body)
				}
			}
			if _, marked := b.mark(t); marked || len(b.bf.Creates()) != 0 || len(b.be.launches()) != 0 {
				t.Error("a refused launch left a mark or started something")
			}
		})
	}
}

// The platform's own refusals: nothing was created, and the word is not Cloud Run's.
func TestABatchCreateRefusedByThePlatform(t *testing.T) {
	b := newBatchRig(t)
	b.bf.FailCreateWith = http.StatusBadRequest
	_, body := b.post(t, b.launcherToken(), b.ask())
	if e := refusal(t, StatusRequestRefused, body); e.Error != identitywire.LaunchRejected || strings.Contains(e.Message, "Cloud Run") {
		t.Errorf("the refusal is %+v", e)
	}
	if _, marked := b.mark(t); marked {
		t.Error("a refused create left a mark")
	}
	b.neverLeaks(t)
}

// A slip is granted to the account the run will run as, on either platform.
func TestALaunchsSlipIsItsPlatformsAccounts(t *testing.T) {
	b := newBatchRig(t)
	b.grantSlip(t, "slip-run")
	a := b.ask()
	a.Slip = "slip-run"
	b.answered(t, b.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
	sl := creds.Slip{ID: "slip-batch", Owner: testLauncherSub, Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub},
		Slug: b.slug, Run: b.run, ExpectedAccount: testBatchSA, MaxRuntime: time.Hour}
	if err := b.slips.Create(context.Background(), sl); err != nil {
		t.Fatal(err)
	}
	a.Slip, a.Backend = "slip-batch", ""
	b.answered(t, b.launcherToken(), a, StatusRequestRefused, identitywire.LaunchBadAsk)
}

func TestABatchJobWhoseIdIsNotRecordedIsDeleted(t *testing.T) {
	unwritten := errors.New("the database did not answer")
	for _, tc := range []struct {
		name                     string
		registerErr, withdrawErr error
		lands                    bool
		deleteFails              int
		code, mark               string
	}{
		{name: "the write failed", registerErr: unwritten, code: ErrorStateUnavailable},
		{name: "the write landed and its answer was lost", registerErr: unwritten, lands: true, code: ErrorStateUnavailable},
		{name: "the delete failed too", registerErr: unwritten, deleteFails: 500, code: identitywire.LaunchUnknown, mark: launchAmbiguous},
		{name: "the withdrawal failed too", registerErr: unwritten, withdrawErr: unwritten, code: identitywire.LaunchUnknown, mark: launchAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBatchRig(t)
			b.st.registerErr, b.st.withdrawErr, b.st.lands, b.bf.FailDeleteWith = tc.registerErr, tc.withdrawErr, tc.lands, tc.deleteFails
			b.answered(t, b.launcherToken(), b.ask(), StatusUnavailable, tc.code)
			if m, _ := b.mark(t); m.State != tc.mark {
				t.Errorf("the mark is %q, want %q", m.State, tc.mark)
			}
			kept := tc.deleteFails != 0 || tc.withdrawErr != nil
			if left := len(b.bf.IDs()); (left != 0) != kept {
				t.Errorf("%d jobs are left", left)
			}
			rec, found, err := b.store.Get(context.Background(), b.slug, b.run)
			if err != nil || found && (tc.withdrawErr == nil || rec.JobID != "") {
				t.Errorf("a record a VM could claim is left: %+v %v", rec, err)
			}
			b.neverLeaks(t)

			// A retry ends with one job, whose id is the recorded one.
			b.st.registerErr, b.st.withdrawErr, b.bf.FailDeleteWith = nil, nil, 0
			if kept {
				b.answered(t, b.launcherToken(), b.ask(), StatusUnavailable, identitywire.LaunchUnknown)
			}
			b.launched(t, b.launcherToken(), b.ask())
			if len(b.bf.IDs()) != 1 || b.recordOf(t).JobID == "" {
				t.Errorf("after the retry %d jobs, id %q", len(b.bf.IDs()), b.recordOf(t).JobID)
			}
		})
	}
}

// A registration that landed with its answer lost, under a withdrawal that
// failed, leaves a run that can claim: its job must still be there.
func TestALostRegistrationThatCouldNotBeWithdrawnKeepsItsJob(t *testing.T) {
	b := newBatchRig(t)
	lost := errors.New("the database did not answer")
	b.st.registerErr, b.st.withdrawErr, b.st.lands = lost, lost, true
	b.answered(t, b.launcherToken(), b.ask(), StatusUnavailable, identitywire.LaunchUnknown)
	if len(b.bf.Deletes()) != 0 || len(b.bf.IDs()) != 1 || b.recordOf(t).JobID == "" {
		t.Errorf("deleted %v, %d jobs left, id %q: want the registered run's job kept", b.bf.Deletes(), len(b.bf.IDs()), b.recordOf(t).JobID)
	}
}

// A registration whose answer was lost, and whose VM claimed before the undo, is
// a run that is going: it is answered as launched and its job is kept.
func TestALostRegistrationThatWasClaimedIsALaunch(t *testing.T) {
	b := newBatchRig(t)
	b.st.registerErr, b.st.lands = errors.New("the answer was lost"), true
	b.st.then = func() {
		claim := identitywire.Claim{Account: testBatchSA, At: b.now, NonceHash: identitywire.Digest(testNonce)}
		if _, err := b.store.Claim(context.Background(), b.slug, b.run, claim); err != nil {
			t.Errorf("claiming: %v", err)
		}
	}
	b.launched(t, b.launcherToken(), b.ask())
	if m, _ := b.mark(t); m.State != launchStarted || len(b.bf.Deletes()) != 0 {
		t.Errorf("the mark is %q with %v deleted, want a started run left alone", m.State, b.bf.Deletes())
	}
}

// A create whose answer was lost leaves a job no one can claim. A retry meets its
// name: it deletes that job, never registers it, and the next one starts the run.
func TestAnAmbiguousBatchCreateThenRetries(t *testing.T) {
	b := newBatchRig(t)
	b.lost.on = true
	b.answered(t, b.launcherToken(), b.ask(), StatusUnavailable, identitywire.LaunchUnknown)
	first := b.recordOf(t)
	if m, _ := b.mark(t); m.State != launchAmbiguous || first.JobID != "" || len(b.bf.IDs()) != 1 {
		t.Fatalf("mark %q, id %q, %d jobs, want an unregistered job behind an ambiguous mark", m.State, first.JobID, len(b.bf.IDs()))
	}
	// Its VM is up and holds the right ticket, and is refused: no id is recorded.
	ticket := b.variables(t, 0)[identitywire.TicketEnv]
	b.link.runningJob(testAttestation, first.Job, "uid-1", b.now)
	claim := func() int {
		resp, _ := b.identityE2E.post(t, identitywire.ClaimPath,
			mustBody(t, identitywire.ClaimRequest{Ticket: ticket, Nonce: testNonce, Attestation: testAttestation}),
			b.jobToken(func(c map[string]any) { c["email"] = testBatchSA }))
		return resp.StatusCode
	}
	if code := claim(); code == http.StatusOK {
		t.Error("a run whose job was never registered claimed its identity")
	}

	b.lost.on = false
	b.answered(t, b.launcherToken(), b.ask(), StatusUnavailable, identitywire.LaunchUnknown)
	if rec := b.recordOf(t); rec.JobID != "" || len(b.bf.Deletes()) != 1 || len(b.bf.IDs()) != 0 {
		t.Fatalf("the retry left id %q, deleted %v, %d jobs, want the leftover deleted and never registered", rec.JobID, b.bf.Deletes(), len(b.bf.IDs()))
	}
	// Another caller cannot take the ambiguous launch over.
	b.answered(t, b.launcherTokenOf(testOtherLauncher), b.ask(), StatusRequestRefused, identitywire.LaunchLaunched)

	b.launched(t, b.launcherToken(), b.ask())
	if rec := b.recordOf(t); len(b.bf.IDs()) != 1 || rec.JobID != "uid-2" || rec.TicketHash == first.TicketHash {
		t.Errorf("the last try left %d jobs and id %q, want the one new job's", len(b.bf.IDs()), rec.JobID)
	}
	if code := claim(); code == http.StatusOK {
		t.Error("the first attempt's ticket claimed the run")
	}
	b.neverLeaks(t)
}
