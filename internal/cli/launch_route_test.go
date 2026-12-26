package cli

//fugaro:labels launch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const routeRun = "20261220-120000-abcd"

// routeFake stands in for the launch route: a probe is admitted, and a launch
// is answered by launch.
type routeFake struct {
	mu    sync.Mutex
	reqs  []identitywire.LaunchRequest
	probe func() (int, []byte)
	start func() (int, []byte)
}

func jsonBody(v any) []byte { b, _ := json.Marshal(v); return b }

func serveRoute(t *testing.T, start func() (int, []byte)) *routeFake {
	t.Helper()
	r := &routeFake{start: start, probe: func() (int, []byte) {
		return http.StatusOK, jsonBody(identitywire.LaunchResponse{Admitted: true})
	}}
	prev, prevAsk := launchRouteCall, launchAskTicket
	launchRouteCall = func(_ context.Context, _ *launchIssuer, req identitywire.LaunchRequest, _ time.Duration) (int, []byte, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.reqs = append(r.reqs, req)
		if req.Probe {
			s, b := r.probe()
			return s, b, nil
		}
		s, b := r.start()
		return s, b, nil
	}
	launchAskTicket = func(context.Context, *launchIssuer, identitywire.TicketRequest) (identitywire.TicketResponse, error) {
		t.Error("a launch the route serves asked for the ticket itself")
		return identitywire.TicketResponse{}, errLaunchTicketNotServed
	}
	t.Cleanup(func() { launchRouteCall, launchAskTicket = prev, prevAsk })
	return r
}

func okStart() (int, []byte) {
	return http.StatusOK, jsonBody(identitywire.LaunchResponse{
		Execution: "projects/proj-1234/locations/us-east5/jobs/j/executions/e1", Job: "j", LogURL: "https://logs.example/e1"})
}

func routeLaunch(t *testing.T, f *cloudFixture) error {
	t.Helper()
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", routeRun, "do the thing")
	return err
}

func claimHeld(t *testing.T, f *cloudFixture) bool {
	t.Helper()
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	c, err := runstore.Open(b, appSlug, routeRun).ReadClaim(context.Background())
	return err == nil && c != nil
}

func TestLaunchThroughTheRoute(t *testing.T) {
	f := newCloudFixture(t)
	r := serveRoute(t, okStart)
	if err := routeLaunch(t, f); err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions started by the CLI itself, want the service to start the run", n)
	}
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	defer b.Close()
	l, err := runstore.Open(b, appSlug, routeRun).ReadLaunch(context.Background())
	if err != nil || l.Execution == "" || l.Job != "j" {
		t.Fatalf("launch.json = %+v, %v: want the service's execution recorded", l, err)
	}
	if len(r.reqs) != 2 || !r.reqs[0].Probe || r.reqs[1].Probe {
		t.Fatalf("requests = %+v, want a probe, then one launch", r.reqs)
	}
}

func TestLaunchSendsTheCheckedFields(t *testing.T) {
	f := newCloudFixture(t)
	r := serveRoute(t, okStart)
	if err := routeLaunch(t, f); err != nil {
		t.Fatal(err)
	}
	req := r.reqs[1]
	if r.reqs[0].TimeoutSeconds != req.TimeoutSeconds {
		t.Fatalf("probe timeout %d, launch %d: one run bound", r.reqs[0].TimeoutSeconds, req.TimeoutSeconds)
	}
	if req.Slug != appSlug || req.Run != routeRun || req.Profile == "" || req.TimeoutSeconds <= 0 {
		t.Fatalf("request = %+v, want slug, run, profile and a positive timeout", req)
	}
	if req.Resumes != "" || req.Attempt != "" {
		t.Fatalf("a person's launch sent resumes or attempt: %+v", req)
	}
	// The slip ids come from the env the grant calls built, as handles only.
	got := (&cloudEnv{}).routeLaunchRequest(appSlug, &task.Spec{RunID: routeRun}, &launchProjectJob{Profile: "p", Entry: "e"}, time.Minute, []string{"redis"},
		[]string{envSlip + "=slip-1", creds.PersonSlipEnv + "=slip-2", "OTHER=x"})
	// Read through the wire shape: the creds boundary test takes a bare .Slip selector for a store call.
	var wire map[string]any
	if err := json.Unmarshal(jsonBody(got), &wire); err != nil {
		t.Fatal(err)
	}
	if wire["slip"] != "slip-1" || wire["person_slip"] != "slip-2" || got.Entry != "e" || len(got.Services) != 1 {
		t.Fatalf("request = %+v", got)
	}
	if strings.Contains(string(jsonBody(got)), "OTHER") {
		t.Fatal("an env entry that is no slip went into the request")
	}
}

func TestLaunchRefusalReasonsAreFixed(t *testing.T) {
	for _, typ := range []string{identitywire.LaunchNotAdmitted, identitywire.LaunchNoScope, identitywire.LaunchBadAsk,
		identitywire.LaunchNoTitle, identitywire.LaunchLaunched, identitywire.LaunchNotDeployed, identitywire.LaunchRejected} {
		reason, _ := identitywire.LaunchReason(typ)
		_, kind, got := readRouteAnswer(http.StatusBadRequest, jsonBody(credsvc.WireError{Error: typ, Message: "SERVICE-TEXT"}))
		if kind != lrRefused || got != typ {
			t.Fatalf("%s: kind %d, %q", typ, kind, got)
		}
		line := routeRefusalErr(got).Error()
		if line != identitywire.LaunchRefusalMessage(reason) || len(line) > 140 || strings.Contains(line, "SERVICE-TEXT") {
			t.Errorf("%s: line %q (%d)", typ, line, len(line))
		}
	}
	forbidden := jsonBody(credsvc.WireError{Error: identitywire.LaunchRejected, Message: identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden)})
	_, _, got := readRouteAnswer(http.StatusForbidden, forbidden)
	if line := routeRefusalErr(got).Error(); line != identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden) || len(line) > 140 {
		t.Errorf("403 line %q", line)
	}
}

func TestLaunchRefusalIsFinal(t *testing.T) {
	f := newCloudFixture(t)
	r := serveRoute(t, func() (int, []byte) {
		return http.StatusBadRequest, jsonBody(credsvc.WireError{Error: identitywire.LaunchNoScope})
	})
	err := routeLaunch(t, f)
	reason, _ := identitywire.LaunchReason(identitywire.LaunchNoScope)
	if err == nil || !strings.Contains(err.Error(), identitywire.LaunchRefusalMessage(reason)) {
		t.Fatalf("err = %v, want the fixed refusal line", err)
	}
	if len(r.reqs) != 2 || len(f.run.Executions()) != 0 {
		t.Fatalf("%d requests, %d executions: a refusal is one launch POST and nothing started", len(r.reqs), len(f.run.Executions()))
	}
	if claimHeld(t, f) {
		t.Fatal("the claim was kept after a refusal")
	}
}

func TestLaunchUnknownKeepsTheClaim(t *testing.T) {
	f := newCloudFixture(t)
	serveRoute(t, func() (int, []byte) { return http.StatusBadGateway, []byte("<html>") })
	err := routeLaunch(t, f)
	if err == nil || !strings.Contains(err.Error(), "--retry") {
		t.Fatalf("err = %v, want unknown pointing at --retry", err)
	}
	if !claimHeld(t, f) {
		t.Fatal("the claim was dropped on an unknown outcome")
	}
}

func TestLaunchDockerIsRefusedBeforeThePost(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, dockerCatalogYAML)
	dockerCheckout(t, needsDocker)
	f.run.SetJob(gcp.ProfileJobName("standard", projectJobMappedEntry), nil, "ghcr.io/acme/dind:1")
	writeEntryBaseRecord(t, f, appSlug, "dind", "ghcr.io/acme/dind-base:dev")
	r := serveRoute(t, okStart)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", routeRun, "Add a feature")
	if err == nil || !strings.Contains(err.Error(), "Cloud Run gen-2 has no Docker daemon") {
		t.Fatalf("err = %v, want the docker refusal", err)
	}
	for _, q := range r.reqs {
		if !q.Probe {
			t.Fatalf("a launch POST went out for a docker-tagged image: %+v", q)
		}
	}
}

func TestLaunchPostOutlastsTheServiceDeadline(t *testing.T) {
	if launchRouteTimeout <= 3*time.Minute || launchRouteTimeout >= holdTimeout {
		t.Fatalf("launchRouteTimeout = %s, want above the service's 3m and inside the claim's hold", launchRouteTimeout)
	}
}

func TestLaunchedKeepsTheClaim(t *testing.T) {
	f := newCloudFixture(t)
	serveRoute(t, func() (int, []byte) {
		return http.StatusConflict, jsonBody(credsvc.WireError{Error: identitywire.LaunchLaunched})
	})
	err := routeLaunch(t, f)
	reason, _ := identitywire.LaunchReason(identitywire.LaunchLaunched)
	if err == nil || !strings.Contains(err.Error(), identitywire.LaunchRefusalMessage(reason)) {
		t.Fatalf("err = %v, want the fixed launched line", err)
	}
	if len(err.Error()) > 140 || strings.Contains(err.Error(), "unknown") {
		t.Fatalf("err = %q, want the one fixed line", err)
	}
	if !claimHeld(t, f) {
		t.Fatal("the claim was dropped although an execution exists")
	}
}

func TestLaunchPostAbsentAfterTheProbeDropsTheClaim(t *testing.T) {
	f := newCloudFixture(t)
	serveRoute(t, func() (int, []byte) { return http.StatusNotFound, nil })
	err := routeLaunch(t, f)
	if err == nil || !strings.Contains(err.Error(), "can't take launches yet") || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v, executions %d", err, len(f.run.Executions()))
	}
	if claimHeld(t, f) {
		t.Fatal("the claim was kept although nothing started")
	}
}

func TestLaunchProbeTransportErrorRefusesWithoutTheDirectPath(t *testing.T) {
	f := newCloudFixture(t)
	serveRoute(t, okStart)
	launchRouteCall = func(context.Context, *launchIssuer, identitywire.LaunchRequest, time.Duration) (int, []byte, error) {
		return 0, nil, errors.New("the credentials service did not answer")
	}
	err := routeLaunch(t, f)
	if err == nil || !strings.Contains(err.Error(), "nothing started") || len(f.run.Executions()) != 0 {
		t.Fatalf("err = %v, executions %d", err, len(f.run.Executions()))
	}
}

func TestLaunchResumesIsTheOrchestratorsAlone(t *testing.T) {
	spec := &task.Spec{RunID: routeRun, Resumes: "20261219-120000-beef"}
	job := &launchProjectJob{Profile: "p", Entry: "e"}
	if got := (&cloudEnv{personResume: true}).routeLaunchRequest(appSlug, spec, job, time.Minute, nil, nil); got.Resumes != "" {
		t.Fatalf("a person's own resume sent resumes = %q", got.Resumes)
	}
	if got := (&cloudEnv{}).routeLaunchRequest(appSlug, spec, job, time.Minute, nil, nil); got.Resumes != spec.Resumes {
		t.Fatalf("resumes = %q, want it sent", got.Resumes)
	}
}

func TestLaunchProbeThatIsNotAnAdmissionRefuses(t *testing.T) {
	for name, answer := range map[string]func() (int, []byte){
		"state unavailable": func() (int, []byte) {
			return http.StatusServiceUnavailable, jsonBody(credsvc.WireError{Error: "state_unavailable"})
		},
		"not admitted": func() (int, []byte) { return http.StatusOK, jsonBody(identitywire.LaunchResponse{}) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			r := serveRoute(t, okStart)
			r.probe = answer
			err := routeLaunch(t, f)
			if err == nil || !strings.Contains(err.Error(), "nothing started") || len(f.run.Executions()) != 0 || len(r.reqs) != 1 {
				t.Fatalf("err = %v, %d executions, %d requests: want a refusal, no direct path", err, len(f.run.Executions()), len(r.reqs))
			}
		})
	}
}

func TestLaunchBatchIsNotRouted(t *testing.T) {
	f := newCloudFixture(t)
	r := serveRoute(t, okStart)
	env := deployedLaunchEnv(t, f, backend.BatchCodec(), "", "ghcr.io/acme/x:1")
	got, err := env.launchRouteFor(context.Background(), appSlug, &task.Spec{RunID: routeRun}, &launchProjectJob{ProfileJob: true, Profile: "p", Entry: "e"}, false, time.Now())
	if got || err != nil || len(r.reqs) != 0 {
		t.Fatalf("routed = %v, %v, %d requests: Batch keeps its own launch", got, err, len(r.reqs))
	}
}

func TestLaunchRefusedResumeLeavesThePauseResumable(t *testing.T) {
	for _, typ := range []string{identitywire.LaunchNoScope, identitywire.LaunchBadAsk, identitywire.LaunchNotAdmitted, identitywire.LaunchNoTitle} {
		t.Run(typ, func(t *testing.T) {
			r := newResumeRig(t)
			serveRoute(t, func() (int, []byte) {
				return http.StatusBadRequest, jsonBody(credsvc.WireError{Error: typ})
			})
			const paused = "20261206-000100-abd0"
			pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
			if _, _, err := execute(t, "resume", paused); err == nil {
				t.Fatal("a refused resume succeeded")
			}
			wantResumeKept(t, r.f, paused, r.req.Run)
		})
	}
}

// --retry of a resume is refused while its pause stands, so no line names it.
func TestAResumesLaunchErrorsNameResume(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		typ    string
	}{
		"unknown":     {http.StatusServiceUnavailable, identitywire.LaunchUnknown},
		"unavailable": {http.StatusServiceUnavailable, credsvc.ErrorStateUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			r := newResumeRig(t)
			serveRoute(t, func() (int, []byte) { return tc.status, jsonBody(credsvc.WireError{Error: tc.typ}) })
			const paused = "20261206-000100-abd2"
			pausedRunDue(t, r.f, paused, time.Now().UTC().Add(-time.Minute))
			_, _, err := execute(t, "resume", paused)
			if err == nil || !strings.Contains(err.Error(), "fugaro resume "+paused) || strings.Contains(err.Error(), "--retry") {
				t.Errorf("the resume answered %v, want fugaro resume named and no --retry", err)
			}
		})
	}
}

// A route the service does not serve is the refusal that names `update`, never
// a second way to start the run.
func TestLaunchWithoutRouteIsRefused(t *testing.T) {
	cases := map[string]func() (int, []byte){
		"404": routeAbsent2, "405": func() (int, []byte) { return http.StatusMethodNotAllowed, nil },
		"not served": func() (int, []byte) {
			return http.StatusServiceUnavailable, jsonBody(credsvc.WireError{Error: identitywire.RefusalNotServed})
		},
	}
	for name, probe := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			r := serveRoute(t, okStart)
			r.probe = probe
			err := routeLaunch(t, f)
			if err == nil || !strings.Contains(err.Error(), "can't take launches yet") || !strings.Contains(err.Error(), "update") {
				t.Fatalf("err = %v, want the update line", err)
			}
			if ExitCode(err) != ExitUserError || len(err.Error()) > 140 {
				t.Fatalf("err = %q (exit %d), want one short user error", err, ExitCode(err))
			}
			if len(f.run.Executions()) != 0 || claimHeld(t, f) || len(r.reqs) != 1 {
				t.Fatalf("executions %d, claim held %v, requests %d: want nothing started, no claim, one probe", len(f.run.Executions()), claimHeld(t, f), len(r.reqs))
			}
		})
	}
	t.Run("no service address", func(t *testing.T) {
		f := newCloudFixture(t)
		r := serveRoute(t, okStart)
		f.noCredentialsService(t)
		err := routeLaunch(t, f)
		if err == nil || !strings.Contains(err.Error(), "can't take launches yet") || len(r.reqs) != 0 || len(f.run.Executions()) != 0 {
			t.Fatalf("err = %v, requests %d", err, len(r.reqs))
		}
	})
}

func routeAbsent2() (int, []byte) { return http.StatusNotFound, nil }

func TestLaunchRefusalLineIsShort(t *testing.T) {
	if n := len(errLaunchRouteAbsent().Error()); n > 140 {
		t.Fatalf("the absent-route line is %d characters", n)
	}
}

type launchCounter struct {
	backend.Backend
	n int
}

func (c *launchCounter) Launch(ctx context.Context, s backend.LaunchSpec) (backend.ExecutionRef, error) {
	c.n++
	return c.Backend.Launch(ctx, s)
}

// The service starts the run: the CLI's own backend is never asked to.
func TestLaunchRunNeverCallsTheBackendForCloudRun(t *testing.T) {
	f := newCloudFixture(t)
	env := memEnv(t, f)
	inner := env.be
	own := &launchCounter{Backend: inner}
	f.route.be = func(context.Context, *localcfg.Config) (backend.Backend, error) { return inner, nil }
	env.be = own
	if _, err := launchRun(context.Background(), env, appSlug, raceSpec(t, env), time.Now()); err != nil {
		t.Fatal(err)
	}
	if own.n != 0 || len(f.run.Executions()) != 1 {
		t.Fatalf("the CLI's backend launched %d times, executions %d: want 0 and the service's 1", own.n, len(f.run.Executions()))
	}
}
