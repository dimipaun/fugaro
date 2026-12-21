package cli

//fugaro:labels launch

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// fixtureRoute is the credentials service's launch route for a fixture: it
// records every request it is sent and, unless a test programs another answer,
// admits a probe and starts the execution on a backend with the environment
// the direct path builds, so the tests that read an execution's environment
// read the same one through the route.
type fixtureRoute struct {
	mu     sync.Mutex
	reqs   []identitywire.LaunchRequest
	probe  func(identitywire.LaunchRequest) (int, []byte)
	launch func(identitywire.LaunchRequest) (int, []byte)
	// be is the backend the execution starts on: the fixture's own Cloud Run
	// fake, or the one a test wraps to watch or fail the start (via).
	be func(context.Context, *localcfg.Config) (backend.Backend, error)
	// bucket is where the run's task is read, the fixture's own unless via
	// names the env a test opened its own bucket on.
	bucket func(context.Context, *localcfg.Config) (*blob.Bucket, func(), error)
}

// routeRefusal is a typed refusal as the service writes it: 400 and
// {error, message}, with the type's fixed reason.
func routeRefusal(typ string) (int, []byte) {
	reason, _ := identitywire.LaunchReason(typ)
	b, _ := json.Marshal(credsvc.WireError{Error: typ, Message: identitywire.LaunchRefusalMessage(reason)})
	return http.StatusBadRequest, b
}

// routeDoor is Cloud Run's own 403, before the service runs.
func routeDoor() (int, []byte) {
	b, _ := json.Marshal(credsvc.WireError{Error: identitywire.LaunchRejected, Message: identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden)})
	return http.StatusForbidden, b
}

func routeAbsent() (int, []byte) { return http.StatusNotFound, nil }

func routeNotServed() (int, []byte) {
	b, _ := json.Marshal(credsvc.WireError{Error: identitywire.RefusalNotServed})
	return http.StatusServiceUnavailable, b
}

// serveRoute stands the fake where the fixture's installation has its service,
// in place of the absent route TestMain leaves every other test with.
func (f *cloudFixture) serveRoute(t *testing.T) *fixtureRoute {
	t.Helper()
	f.route = serveLaunchRoute(t)
	return f.route
}

// via starts the executions on env's backend and reads the task from its
// bucket, as the service does on the platform: a test that wraps env.be to read
// the environment of the execution, or to fail its start, keeps doing so
// through the route.
func (r *fixtureRoute) via(env *cloudEnv) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.be = func(context.Context, *localcfg.Config) (backend.Backend, error) { return env.be, nil }
	r.bucket = func(context.Context, *localcfg.Config) (*blob.Bucket, func(), error) {
		return env.bucket.Bucket, func() {}, nil
	}
}

// serveLaunchRoute installs the fake on launchRouteCall, the seam TestMain
// answers with an absent route.
func serveLaunchRoute(t *testing.T) *fixtureRoute {
	t.Helper()
	r := &fixtureRoute{
		bucket: func(ctx context.Context, lc *localcfg.Config) (*blob.Bucket, func(), error) {
			b, err := blob.OpenBucket(ctx, lc.BucketURL())
			return b, func() { b.Close() }, err
		},
		be: func(ctx context.Context, lc *localcfg.Config) (backend.Backend, error) {
			return gcp.New(ctx, gcp.Options{GCPProject: lc.GCPProject, Region: lc.Region, LogView: lc.LogView, Endpoints: gcp.Endpoints{
				Run: lc.Endpoints.Run, Logging: lc.Endpoints.Logging, SecretManager: lc.Endpoints.SecretManager,
				CloudBuild: lc.Endpoints.CloudBuild, NoAuth: lc.Endpoints.NoAuth}})
		},
	}
	prev := launchRouteCall
	launchRouteCall = func(ctx context.Context, _ *launchIssuer, req identitywire.LaunchRequest, _ time.Duration) (int, []byte, error) {
		r.mu.Lock()
		r.reqs = append(r.reqs, req)
		answer := r.launch
		if req.Probe {
			answer = r.probe
		}
		r.mu.Unlock()
		switch {
		case answer != nil:
			s, b := answer(req)
			return s, b, nil
		case req.Probe:
			b, _ := json.Marshal(identitywire.LaunchResponse{Admitted: true})
			return http.StatusOK, b, nil
		}
		s, b := startFixtureExecution(ctx, t, r, req)
		return s, b, nil
	}
	t.Cleanup(func() { launchRouteCall = prev })
	return r
}

// requests is every request the route was sent, probes included.
func (r *fixtureRoute) requests() []identitywire.LaunchRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]identitywire.LaunchRequest(nil), r.reqs...)
}

// launches is the requests that were not probes.
func (r *fixtureRoute) launches() []identitywire.LaunchRequest {
	var out []identitywire.LaunchRequest
	for _, q := range r.requests() {
		if !q.Probe {
			out = append(out, q)
		}
	}
	return out
}

func (r *fixtureRoute) answerProbe(f func(identitywire.LaunchRequest) (int, []byte)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probe = f
}

func (r *fixtureRoute) answerLaunch(f func(identitywire.LaunchRequest) (int, []byte)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.launch = f
}

// startFixtureExecution is what the service does on a launch: it reads the
// run's task from the bucket, builds the execution's environment from the
// request with the CLI's own builders, and starts it on the backend.
func startFixtureExecution(ctx context.Context, t *testing.T, r *fixtureRoute, req identitywire.LaunchRequest) (int, []byte) {
	t.Helper()
	lc, err := localcfg.Load(os.Getenv("FUGARO_CONFIG"))
	if err != nil {
		t.Fatalf("the fake route could not read the config: %v", err)
	}
	r.mu.Lock()
	openBucket, openBackend := r.bucket, r.be
	r.mu.Unlock()
	b, closeBucket, err := openBucket(ctx, lc)
	if err != nil {
		t.Fatalf("the fake route could not open the bucket: %v", err)
	}
	defer closeBucket()
	spec, err := runstore.Open(b, req.Slug, req.Run).ReadTask(ctx)
	if err != nil {
		t.Fatalf("the fake route found no task for the run: %v", err)
	}
	env := credentialsServiceLaunchEnv(lc, req.Profile, spec.Repo, "", false)
	if req.Slip != "" {
		env = append(env, envSlip+"="+req.Slip)
	}
	if req.PersonSlip != "" {
		env = append(env, creds.PersonSlipEnv+"="+req.PersonSlip)
	}
	env = append(env, servicesLaunchEnv(config.Entry{Services: req.Services}))
	if spec.Mode == recipe.ModeReview || spec.ReviewClass {
		env = append(env, runner.EnvReviewJob+"=1")
	}
	env = append(env, identitywire.TicketEnv+"="+ticketValue)
	be, err := openBackend(ctx, lc)
	if err != nil {
		t.Fatalf("the fake route could not open the backend: %v", err)
	}
	ref, err := be.Launch(ctx, backend.LaunchSpec{
		Repo: backend.RepoRef{Repo: spec.Repo, Slug: req.Slug}, Workflow: spec.Workflow, RunID: req.Run,
		Job: gcp.ProfileJobName(req.Profile, req.Entry), Timeout: time.Duration(req.TimeoutSeconds) * time.Second, Env: env,
	})
	if err != nil {
		return routeRefusal(identitywire.LaunchRejected)
	}
	out, _ := json.Marshal(identitywire.LaunchResponse{Execution: ref.Name, Job: ref.Job, LogURL: ref.LogURL})
	return http.StatusOK, out
}

func TestFixtureRouteRecordsTheRequest(t *testing.T) {
	f := newCloudFixture(t)
	r := f.serveRoute(t)
	env := memEnv(t, f)
	rec := &envRecorder{Backend: env.be}
	env.be = rec
	r.via(env)
	if _, err := launchRun(context.Background(), env, appSlug, raceSpec(t, env), time.Now()); err != nil {
		t.Fatal(err)
	}
	reqs := r.launches()
	if len(reqs) != 1 || reqs[0].Slug != appSlug || reqs[0].Run == "" || reqs[0].Profile != "standard" || reqs[0].Entry != projectJobMappedEntry || reqs[0].TimeoutSeconds <= 0 {
		t.Fatalf("recorded launches = %+v, want one with slug, run, profile, entry and a bound", reqs)
	}
	if all := r.requests(); len(all) != 2 || !all[0].Probe {
		t.Fatalf("requests = %+v, want a probe then the launch", all)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the route's one", n)
	}
	if got := strings.Join(rec.env, "\n"); !strings.Contains(got, identitywire.TicketEnv+"="+ticketValue) {
		t.Fatalf("execution env lacks the ticket the service mints:\n%s", got)
	}
}

func TestFixtureRouteAnswersWhatItIsTold(t *testing.T) {
	cases := map[string]func() (int, []byte){
		"refusal":  func() (int, []byte) { return routeRefusal(identitywire.LaunchBadAsk) },
		"door":     routeDoor,
		"absent":   routeAbsent,
		"unserved": routeNotServed,
	}
	for name, ans := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			r := f.serveRoute(t)
			r.answerLaunch(func(identitywire.LaunchRequest) (int, []byte) { return ans() })
			_, _, _ = execute(t, "run", "--repo", "acme/app", "--run-id", routeRun, "do the thing")
			if len(r.launches()) != 1 {
				t.Fatalf("launches = %d, want the one POST", len(r.launches()))
			}
			if len(f.run.Executions()) != 0 {
				t.Fatalf("an unanswered-by-the-service launch started %d executions", len(f.run.Executions()))
			}
		})
	}
}

func TestFixtureRouteRecordsTheSlip(t *testing.T) {
	r := newSlipLaunchRig(t)
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	got := r.f.route.launches()
	if len(got) != 1 || got[0].Slip != fakeSlipID || got[0].Resumes != "" || got[0].Attempt != "" {
		t.Fatalf("the route was sent %+v, want the slip handle and neither resumes nor attempt", got)
	}
}
