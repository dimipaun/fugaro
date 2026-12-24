package cli

//fugaro:labels run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// fakeSlipID is the id the fixtures' service grants. It is not a credential
// and not a token: a slip's id is the node name the run presents, and its
// protection is the binding to the run and the claim secret (R8, D1941), so
// nothing here is secret-shaped.
const fakeSlipID = "fake-slip-0f1e2d3c-not-a-credential"

// fakeLauncherToken is what the fixture's launcher presents instead of a real
// Google ID token, which no test may mint.
const fakeLauncherToken = "fake-identity-token-not-a-real-credential"

// fakeGcloudToken is the same person's token minted the other way, which is what
// a mint answers when the service refuses the ADC one (personMint.Gcloud). It is
// not a credential either.
const fakeGcloudToken = "fake-gcloud-identity-token-not-a-real-credential"

// slipLaunchRig is one launch of a switched-on installation: the service's
// block with its URL, the repository's own record (the half of the switch only
// an apply answers), a checkout of the cascade and the task object the run's
// launch reads, exactly as run_credentials_env_test's own fixture builds them.
type slipLaunchRig struct {
	f    *launchBudgetFixture
	env  *cloudEnv
	rec  *envRecorder
	spec *task.Spec
	// warned is what the launch wrote as warnings, which is where the two
	// answers that are not a slip go.
	warned *strings.Builder
	// asked is what the launch asked the grant call for: the URL, the request
	// and how many times the call was made.
	url   string
	req   credsvc.SlipGrantRequest
	calls int
}

func newSlipLaunchRig(t *testing.T) *slipLaunchRig {
	t.Helper()
	return newSlipLaunchRigWith(t, cascadeLaunchYAML)
}

// newSlipLaunchRigWith is the rig over a checkout of a file of the caller's
// own, so a test can put at the run's ref a document a repository author — or a
// stranger whose pull request sits there — could write.
func newSlipLaunchRigWith(t *testing.T, yaml string) *slipLaunchRig {
	t.Helper()
	return newSlipLaunchRigOver(t, func(t *testing.T, _ *launchBudgetFixture) { projectJobCheckoutYAML(t, yaml) })
}

// newSlipLaunchRigOver is the rig with a fixture setup of the caller's own, for
// the tests that need the installation's config or the checkout to say
// something the ordinary fixtures do not.
func newSlipLaunchRigOver(t *testing.T, setup func(*testing.T, *launchBudgetFixture)) *slipLaunchRig {
	t.Helper()
	f := newLaunchBudget(t, "enforce")
	f.appendConfig(t, "credentials_service:\n  url: "+launchCredsURL+"\n")
	setup(t, f)
	env := memEnv(t, f.cloudFixture)
	rec := &envRecorder{Backend: env.be}
	env.be = rec
	f.serveRoute(t).via(env)
	var warned strings.Builder
	prevWarn := launchWarn
	launchWarn = &warned
	t.Cleanup(func() { launchWarn = prevWarn })
	return &slipLaunchRig{f: f, env: env, rec: rec, spec: raceSpec(t, env), warned: &warned}
}

// launch runs the fixture's launch with the grant call answered by answer, and
// returns the launch's plain environment without the services stamp.
func (r *slipLaunchRig) launch(t *testing.T, answer func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error)) []string {
	t.Helper()
	prev := slipGrant
	slipGrant = func(_ context.Context, url string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.url, r.req, r.calls = url, req, r.calls+1
		return answer(req)
	}
	t.Cleanup(func() { slipGrant = prev })
	if _, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now()); err != nil {
		t.Fatal(err)
	}
	return withoutServicesStamp(t, r.rec.env)
}

// TestReviewOnAProfileJobReachesTheService: a profile job carries neither the
// service's address nor an identity, so a review placed on one is told both at
// launch like any other run on it; a review-only job's deployment carries them.
func TestReviewOnAProfileJobReachesTheService(t *testing.T) {
	r := newSlipLaunchRig(t)
	r.spec.ReviewClass = true
	// The route reads the class from the stored task, as the service does, and
	// a stored task carries the class only on an artifact run (task.Validate).
	r.spec.Mode = recipe.ModeArtifact
	if err := runstore.Open(r.env.bucket.Bucket, appSlug, r.spec.RunID).WriteTask(context.Background(), r.spec); err != nil {
		t.Fatal(err)
	}
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	for _, want := range []string{envCredentialsServiceURL + "=" + launchCredsURL, envSlip + "=" + fakeSlipID} {
		if !slices.Contains(plain, want) {
			t.Errorf("a review on a profile job was handed %v, want %q among it", plain, want)
		}
	}
	if r.calls != 1 {
		t.Errorf("the launch made %d slip grants, want one", r.calls)
	}
	if !slices.Contains(plain, "FUGARO_REVIEW_JOB=1") {
		t.Errorf("the review marker is missing from %v", plain)
	}
}

// TestRunRequestsSlipWhenServiceServesIt: a switched-on launch asks the
// installation's credentials service for the run's slip and hands the job its
// id, under the one name the runner claims it by (DS1.5).
//
// The request is the whole of what a launcher may say about a run: which
// repository and which run it is starting, the job account it expects the run
// to call as (the account the claim is checked against, D1937), the
// credentials the run may be served (the crafts' own answers, so a pool or a
// credential the run's configuration selects is served under the slip and
// nothing else is) and how long it asks to be served for. Nothing in it is a
// credential value (G9).
//
// The entry is PLAIN and not secret, and it lives on the execution rather than
// in any stored document: SecretEnv is refused by the Batch backend outright
// (backend.LaunchSpec.SecretEnv), and the slip's protection is its binding
// rather than its secrecy — the agent can read the runner's environment anyway
// (F22, reconciliation).
func TestRunRequestsSlipWhenServiceServesIt(t *testing.T) {
	r := newSlipLaunchRig(t)
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if r.calls != 1 {
		t.Fatalf("the launch made %d grant calls, want exactly one: a run has one slip", r.calls)
	}
	if r.url != launchCredsURL {
		t.Errorf("the grant call went to %q, want the service the launch handed the job (%q)", r.url, launchCredsURL)
	}
	if r.req.Slug != appSlug || r.req.Run != r.spec.RunID {
		t.Errorf("the grant call named %s/%s, want the run this launch is starting (%s/%s)", r.req.Slug, r.req.Run, appSlug, r.spec.RunID)
	}
	wantAccount := identitywire.ProfileJobAccountID + "@" + r.env.lc.GCPProject + ".iam.gserviceaccount.com"
	if r.req.Account != wantAccount {
		t.Errorf("the grant call expected the account %q, want the job's own (%q): the claim is checked against it and another account's slip is one this run can never claim", r.req.Account, wantAccount)
	}
	if want := []string{config.CredentialVertex}; !slices.Equal(r.req.Credentials, want) {
		t.Errorf("the grant call asked for %v, want the crafts' own accesses %v: a credential the run's configuration selects and the slip does not name is refused at its call (R9)", r.req.Credentials, want)
	}
	if want := int64(backend.MaxRunTime / time.Second); r.req.MaxRuntimeSeconds != want {
		t.Errorf("the grant call asked to be served for %ds, want the run's own ceiling (%d): a task that names no total timeout may live for the platform's maximum", r.req.MaxRuntimeSeconds, want)
	}
	want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue, envSlip + "=" + fakeSlipID}
	if !slices.Equal(plain, want) {
		t.Errorf("the launch handed the job %v, want %v: the id is one more plain entry beside the service's address, and the slip the service granted is the one the job is told", plain, want)
	}
	for _, kv := range r.rec.secretEnv {
		if strings.HasPrefix(kv, envSlip+"=") || strings.Contains(kv, fakeSlipID) {
			t.Errorf("the launch carried %q as secret environment, want the slip's id in plain environment only: the id is not a secret, and the backend that matters refuses SecretEnv outright (backend.LaunchSpec.SecretEnv)", kv)
		}
	}
	if r.warned.Len() != 0 {
		t.Errorf("the launch warned about a slip it was granted: %s", r.warned)
	}
}

// TestTheSlipIsAskedForTheExecutionsOwnTimeout: a task that names a total
// timeout gets an execution the backend creates for that total PLUS
// backend.TaskTimeoutSlack (backend.LaunchSpec.Timeout's own comment, and what
// internal/backend/gcp and internal/backend/batch both do with it), so a slip
// asked for the task's total alone would stop serving up to the slack before
// the execution it was granted for ends — the run refused a credential while
// it is still working, which is the state slipRunTime exists to keep out. The
// launcher asks for the execution's own timeout, and the service clamps what
// it will grant (R10), so a request above the platform's maximum is the most
// there is rather than a refusal.
//
// Mutation (verified, run and restored): return launchTimeoutOf(spec) without
// backend.TaskTimeoutSlack and this fails by exactly the slack.
func TestTheSlipIsAskedForTheExecutionsOwnTimeout(t *testing.T) {
	r := newSlipLaunchRig(t)
	r.spec.Overrides.TotalTimeout = "45m"
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if got, want := r.rec.timeout, 45*time.Minute; got != want {
		t.Fatalf("the launch gave the execution the task timeout %s, want %s: this test is about the slip that execution is served under", got, want)
	}
	if got, want := r.req.MaxRuntimeSeconds, int64((r.rec.timeout+backend.TaskTimeoutSlack)/time.Second); got != want {
		t.Errorf("the grant call asked to be served for %ds, want the execution's own timeout (%d): the slip ends when it ends, and one that ended %s short of the execution would refuse the run a credential while it is still working",
			got, want, backend.TaskTimeoutSlack)
	}
	if want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue, envSlip + "=" + fakeSlipID}; !slices.Equal(plain, want) {
		t.Errorf("the launch handed the job %v, want %v", plain, want)
	}
}

// TestRunFallsBackWithoutSlipRoute: an installation whose credentials service
// is older than this CLI proceeds on the existing path — the launch spec it
// built before the slip existed, and nothing said about it, because a service
// one release behind is the skew `fugaro doctor` reports rather than a fault
// of this run.
func TestRunFallsBackWithoutSlipRoute(t *testing.T) {
	r := newSlipLaunchRig(t)
	plain := r.launch(t, func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{}, fmt.Errorf("%w: the service answered %d", errSlipRouteAbsent, http.StatusNotFound)
	})
	want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue}
	if !slices.Equal(plain, want) {
		t.Errorf("a service that does not serve the grant route had the launch hand the job %v, want %v: the run proceeds on the path it took before the slip, with the service's address and no id", plain, want)
	}
	if r.warned.Len() != 0 {
		t.Errorf("the version skew was reported as %q, want nothing: an installation one release behind is what `fugaro doctor` reports, and every launch of it would say it again", r.warned.String())
	}
}

// TestSlipIDNotInTaskFile: what the service grants reaches the execution and
// never a stored document. The task object is the repository's own file — it
// is written once per run ID and repeated byte for byte by a `--retry` — so a
// slip written there would be handed to a second launch, and a slip is one
// run's.
//
// Mutation (verified, run and restored): in the launch, write the granted id
// onto the task object (`spec.Task` plus that entry, `s.WriteTask`) and this
// fails on the object's own bytes.
func TestSlipIDNotInTaskFile(t *testing.T) {
	r := newSlipLaunchRig(t)
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if !slices.Contains(plain, envSlip+"="+fakeSlipID) {
		t.Fatalf("the launch handed the job %v, so no slip was granted and this test cannot say where the id went", plain)
	}
	st := runstore.Open(r.env.bucket.Bucket, appSlug, r.spec.RunID)
	data, _, err := r.env.bucket.Read(context.Background(), st.Prefix()+"task.json")
	if err != nil {
		t.Fatalf("the run's task object could not be read: %v", err)
	}
	if strings.Contains(string(data), fakeSlipID) {
		t.Errorf("the run's task object carries the slip's id, and it must not: the object is the repository's own file, a repeated run ID repeats it byte for byte, and the grant is one run's — it belongs on the execution this launcher starts and nowhere else")
	}
}

// TestTheGrantCallAsksTheGrantRoute: the call itself, against a service a test
// runs: the grant route's own path, the launcher's own Google ID token as the
// bearer, and the id the service answers handed back. A service that does not
// serve the route is the version skew and not a refusal (DS1.4), which is what
// the launch's fallback is judged on.
func TestTheGrantCallAsksTheGrantRoute(t *testing.T) {
	var (
		path, auth string
		body       credsvc.SlipGrantRequest
		status     int
		answer     credsvc.SlipGrantResponse
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.Unmarshal(raw, &body)
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	prev := slipIdentity
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	t.Cleanup(func() { slipIdentity = prev })

	req := credsvc.SlipGrantRequest{Slug: appSlug, Run: "20261110-100000-abcd",
		Account: "fugaro-web-abcde@proj.iam.gserviceaccount.com", Credentials: []string{config.CredentialVertex}, MaxRuntimeSeconds: 3600}
	answer = credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: 3600}
	got, err := slipGrantOverService(context.Background(), srv.URL, req)
	if err != nil {
		t.Fatalf("the grant call failed against a service that answers it: %v", err)
	}
	if got.Slip != fakeSlipID || got.MaxRuntimeSeconds != 3600 {
		t.Errorf("the grant call read %+v, want the answer the service gave (%s, 3600s): the launcher passes the id on and the granted runtime is what it was answered", got, fakeSlipID)
	}
	if path != credsvc.SlipPath {
		t.Errorf("the grant call asked for %q, want the grant route (%q)", path, credsvc.SlipPath)
	}
	if auth != "Bearer "+fakeLauncherToken {
		t.Errorf("the grant call presented %q, want the launcher's own Google ID token: the service's launcher class verifies that token and no other identity", auth)
	}
	if body.Slug != req.Slug || body.Run != req.Run || body.Account != req.Account || body.MaxRuntimeSeconds != req.MaxRuntimeSeconds || !slices.Equal(body.Credentials, req.Credentials) {
		t.Errorf("the grant call sent %+v, want the request it was given (%+v)", body, req)
	}

	status = http.StatusNotFound
	if _, err := slipGrantOverService(context.Background(), srv.URL, req); !errors.Is(err, errSlipRouteAbsent) {
		t.Errorf("a service that does not serve the grant route answered %v, want the version skew (errSlipRouteAbsent) rather than a refusal of this launcher", err)
	}
	status = http.StatusForbidden
	if _, err := slipGrantOverService(context.Background(), srv.URL, req); err == nil || errors.Is(err, errSlipRouteAbsent) {
		t.Errorf("a service that refuses the launcher answered %v, want a refusal that is not the version skew", err)
	}
	// The resume route's once-only refusal (credsvc.StatusPauseAlreadyResumed) is
	// the one answer of this call that is not a failure: the pause is resumed
	// already, and the caller that must tell the two apart is the daemon's pass
	// (orchestrator.ErrPauseAlreadyResumed). A service one release behind answers
	// the same word with 404, so the status and not the body is what separates
	// them (DS1.4).
	status = credsvc.StatusPauseAlreadyResumed
	if _, err := slipGrantOverService(context.Background(), srv.URL, req); !errors.Is(err, orchestrator.ErrPauseAlreadyResumed) {
		t.Errorf("a service that answered the resume route's once-only refusal (%d) answered %v, want the pause-already-resumed value the daemon reads as a resume rather than a refusal", credsvc.StatusPauseAlreadyResumed, err)
	} else if errors.Is(err, errSlipRouteAbsent) {
		t.Errorf("the once-only refusal was read as the version skew (%v), and a resume would be started a second time", err)
	}
}

// TestTheGrantCallRetriesOnceWithTheGcloudToken is the version skew, at the call
// the launcher makes: a service deployed before the person's ADC audience
// existed answers the ADC-minted token with its own identity refusal, and the
// grant is asked again with the same person's gcloud token (personMintDo) rather
// than leaving the person to log in again.
func TestTheGrantCallRetriesOnceWithTheGcloudToken(t *testing.T) {
	var presented []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		presented = append(presented, tok)
		if tok != fakeGcloudToken {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"unverified_job_identity","message":"refused"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: 3600})
	}))
	t.Cleanup(srv.Close)
	prev := slipIdentity
	slipIdentity = func(context.Context, string) (personMint, error) {
		return personMint{Token: fakeLauncherToken, Gcloud: func(context.Context) (string, error) {
			return fakeGcloudToken, nil
		}}, nil
	}
	t.Cleanup(func() { slipIdentity = prev })

	req := credsvc.SlipGrantRequest{Slug: appSlug, Run: "20261110-100000-abcd",
		Account: "fugaro-web-abcde@proj.iam.gserviceaccount.com", Credentials: []string{config.CredentialVertex}, MaxRuntimeSeconds: 3600}
	got, err := slipGrantOverService(context.Background(), srv.URL, req)
	if err != nil {
		t.Fatalf("the grant call failed against a service that admits the gcloud token: %v", err)
	}
	if got.Slip != fakeSlipID {
		t.Errorf("the grant call read %+v, want the answer the service gave (%s)", got, fakeSlipID)
	}
	if want := []string{fakeLauncherToken, fakeGcloudToken}; !slices.Equal(presented, want) {
		t.Errorf("the service was asked with %q, want exactly the person's two tokens %q", presented, want)
	}
}

// TestTheGrantCallRefusesAURLItWillNotSendATokenTo: the grant call carries the
// launcher's own Google ID token, which is a bearer credential, so the URL it
// is sent to is judged before anything is minted: https, or http on a loopback
// address, which is a test's own service. A URL that is more than a scheme and
// a host is refused too — the route is appended to it, and a base path, a
// query or a fragment would decide where this token goes.
//
// Mutation (verified, run and restored): `return nil` as the first statement of
// checkSlipServiceURL and this fails on the plain-http cases.
func TestTheGrantCallRefusesAURLItWillNotSendATokenTo(t *testing.T) {
	for _, c := range []struct {
		url  string
		want bool
	}{
		{"https://creds.example.com", true},
		{"https://creds.example.com/", true},
		{"https://creds.example.com:8443", true},
		{"http://127.0.0.1:8080", true},
		{"http://localhost:8080", true},
		{"http://creds.example.com", false},
		{"http://10.0.0.1", false},
		{"https://creds.example.com/v1", false},
		{"https://creds.example.com?x=1", false},
		{"https://creds.example.com#f", false},
		{"https://user:pass@creds.example.com", false},
		{"creds.example.com", false},
		{"", false},
	} {
		err := checkSlipServiceURL(c.url)
		if (err == nil) != c.want {
			t.Errorf("checkSlipServiceURL(%q) = %v, want refused = %v: this URL is where the launcher's own identity token would be sent", c.url, err, !c.want)
		}
		if err != nil && strings.Contains(err.Error(), c.url) && c.url != "" {
			t.Errorf("the refusal of %q repeats the URL: %v", c.url, err)
		}
	}
}

// TestTheGrantCallDoesNotFollowARedirect: a 3xx is not an answer, and the
// request holds the launcher's own token in a header a redirect would carry to
// whatever host the Location named. The second server here is exactly that
// host, and it must never be reached.
//
// Every 3xx is asked, because they differ in what a client that followed one
// would do with this request: 302 and 303 turn the POST into a GET at the new
// host, which is the token carried to it in the header and the body dropped,
// and 307 and 308 send the POST there whole. A launcher that wants the token to
// reach only the service it judged sends it nowhere else under any of them.
//
// Mutation (verified, run and restored): drop the CheckRedirect from
// slipClient and this fails on the request that reached it.
func TestTheGrantCallDoesNotFollowARedirect(t *testing.T) {
	for _, code := range []int{
		http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect,
	} {
		reached := 0
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"slip":"` + fakeSlipID + `"}`))
		}))
		t.Cleanup(elsewhere.Close)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+credsvc.SlipPath, code)
		}))
		t.Cleanup(srv.Close)
		prev := slipIdentity
		slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
		t.Cleanup(func() { slipIdentity = prev })

		req := credsvc.SlipGrantRequest{Slug: appSlug, Run: "20261110-100000-abcd",
			Account: "fugaro-web-abcde@proj.iam.gserviceaccount.com", Credentials: []string{config.CredentialVertex}, MaxRuntimeSeconds: 3600}
		if _, err := slipGrantOverService(context.Background(), srv.URL, req); err == nil {
			t.Errorf("the grant call followed a %d, want a refusal: the launcher's identity token is a bearer credential and the redirect names the host it would go to", code)
		}
		if reached != 0 {
			t.Errorf("the grant call redirected with a %d reached the host the Location named (%d requests), want none", code, reached)
		}
	}
}

// TestTheGrantCallReadsABoundedAnswer: the service is another writer, and its
// answer is rendered into this launcher's memory, so its size is judged before
// its shape. The answers here are ones a launcher would otherwise accept — the
// id it granted, and padding — so the size alone is what refuses the second
// one: both refusals reach a caller as one error, which is why the refusal's
// own words are what says which of the two this was.
//
// Mutation (verified, run and restored): delete the `len(data) >
// maxSlipAnswerBytes` refusal and the second case stops being refused.
func TestTheGrantCallReadsABoundedAnswer(t *testing.T) {
	const prefix, suffix = `{"slip":"` + fakeSlipID + `","padding":"`, `"}`
	answer := func(extra int) string {
		return prefix + strings.Repeat("a", maxSlipAnswerBytes-len(prefix)-len(suffix)+extra) + suffix
	}
	body := answer(0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prev := slipIdentity
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	t.Cleanup(func() { slipIdentity = prev })

	req := credsvc.SlipGrantRequest{Slug: appSlug, Run: "20261110-100000-abcd",
		Account: "fugaro-web-abcde@proj.iam.gserviceaccount.com", Credentials: []string{config.CredentialVertex}, MaxRuntimeSeconds: 3600}
	got, err := slipGrantOverService(context.Background(), srv.URL, req)
	if err != nil || got.Slip != fakeSlipID {
		t.Errorf("an answer of exactly %d bytes was read as %+v, %v, want the id it carries: %d is the bound, not one past it", len(body), got, err, maxSlipAnswerBytes)
	}
	body = answer(1)
	_, err = slipGrantOverService(context.Background(), srv.URL, req)
	if err == nil || errors.Is(err, errSlipRouteAbsent) || !strings.Contains(err.Error(), "larger than a grant's") {
		t.Errorf("an answer of %d bytes was read as %v, want the refusal of an answer larger than a grant's (%d bytes)", len(body), err, maxSlipAnswerBytes)
	}
}

// TestASlipIDIsUsableOnlyAsOneCleanEntry: the granted id becomes ONE entry of
// the execution's environment, so a value that is empty, longer than any id
// the service draws, or not one clean printable token is not an id this
// launcher puts on a job — the backend builds the environment out of these
// entries, and the value is the service's, not the launcher's.
//
// Mutation (verified, run and restored): `return true` from slipIDUsable and
// this fails on every case but the first.
func TestASlipIDIsUsableOnlyAsOneCleanEntry(t *testing.T) {
	for _, c := range []struct {
		id   string
		want bool
	}{
		{fakeSlipID, true},
		{strings.Repeat("a", maxSlipIDBytes), true},
		{strings.Repeat("a", maxSlipIDBytes+1), false},
		{"", false},
		{"two words", false},
		{"line\nbreak", false},
		{"tab\there", false},
		{"sliß", false},
	} {
		if got := slipIDUsable(c.id); got != c.want {
			t.Errorf("slipIDUsable(%q) = %v, want %v: the id is one environment entry this launcher hands a job", c.id, got, c.want)
		}
	}
}

// TestALaunchThatCannotReadTheRepositoryAsksForNoSlip: the slip names the
// credentials the run may be served, and only the repository's own file can
// select a craft's access — so a launch with no checkout of the repository at
// all cannot name what the run, which will check the file out, is about to ask
// for. It starts without a slip and says so, rather than claiming a slip that
// names less than the run asks for: that is the run refused at its next call
// with no way back (R9), where no slip is the path every run took before the
// slip existed.
//
// Mutation (verified, run and restored): resolve the layers with no repo layer
// where the file could not be read (an empty `if co != nil`) instead of
// refusing to ask, and this fails on the grant call it makes with defaults the
// run is not configured for.
func TestALaunchThatCannotReadTheRepositoryAsksForNoSlip(t *testing.T) {
	r := newSlipLaunchRig(t)
	// A directory that is no checkout of the repository: nothing to read the
	// run's document from, which is the daemon's own launch
	// (orchestrator_launcher) and `fugaro run --repo` from elsewhere on the
	// machine.
	t.Chdir(t.TempDir())
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if r.calls != 0 {
		t.Errorf("a launch that could not read the repository's own fugaro.yaml made %d grant calls, want none: the slip would name defaults the run is not configured to ask for", r.calls)
	}
	if want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue}; !slices.Equal(plain, want) {
		t.Errorf("the launch handed the job %v, want %v", plain, want)
	}
	if !strings.Contains(r.warned.String(), "without a slip") {
		t.Errorf("the launch said %q, want a warning that this run starts without a slip and why", r.warned.String())
	}
}

// slipCheckoutRefWithoutTheFile is a checkout of the repository whose ref
// carries no fugaro.yaml at all, with an uncommitted one in the working tree:
// the state the launcher's own read is in when the document it finds is not the
// document the run will read. The run clones spec.Ref and resolves the file it
// finds there (run.go's cascadeRefConfig), so this working tree is a document
// the run never sees.
func slipCheckoutRefWithoutTheFile(t *testing.T, working string) {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/app.git")
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "a ref with no fugaro.yaml")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": working})
	t.Chdir(dir)
}

// TestASlipNamesTheDefaultNotACraftAccessTheFileWrites: a repository's file no
// longer chooses a credential or pool, so the access it writes is dropped on
// every ref a run reads (D3762, RA11) — and the slip must name what the run will
// ask for, which is what the routing table and the installation's config leave
// the craft. A slip that still named the file's own access would carry a
// credential the run never asks for, and the one it does ask for would be
// missing: the run refused at its next call (R9). The two documents here — the
// run's ref and the launcher's working tree — write two different accesses, and
// neither reaches the slip.
//
// Mutation (verified, run and restored): resolve the slip from a document that
// keeps the retired keys (ResolveKeepingRetired) instead of the one the run
// reads, and this fails on the request, which names `ref-key` — a credential the
// run, resolving the same bytes, will never ask for.
func TestASlipNamesTheDefaultNotACraftAccessTheFileWrites(t *testing.T) {
	const at = "  model: claude-sonnet-5-5\n"
	craft := func(access string) string {
		return strings.Replace(cascadeLaunchYAML, at, at+"  crafts:\n    coder: { access: "+access+" }\n", 1)
	}
	ref, tree := craft("ref-key"), craft("tree-key")
	if ref == cascadeLaunchYAML || tree == cascadeLaunchYAML {
		t.Fatal("the fixture writes no agent.model, so these documents were not built")
	}
	// The two credentials are the installation's — the set a repository's file
	// selected among before it stopped choosing (F12/D1628) — and each document
	// here writes one of them, dropped like every other ref's.
	r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		f.appendConfig(t, "credentials:\n  - {name: ref-key, type: anthropic}\n  - {name: tree-key, type: anthropic}\n")
		projectJobCheckoutYAMLAt(t, tree, ref)
	})
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if r.calls != 1 {
		t.Fatalf("the launch made %d grant calls, want one: the file at the ref is readable here", r.calls)
	}
	if !slices.Contains(r.req.Credentials, "vertex") {
		t.Errorf("the grant call asked for %v, want the default the run will ask for (%q): the file's own access is dropped on every ref (D3762)", r.req.Credentials, "vertex")
	}
	for _, name := range []string{"ref-key", "tree-key"} {
		if slices.Contains(r.req.Credentials, name) {
			t.Errorf("the grant call asked for %v, which carries %q — a repository's file no longer chooses a credential (D3762): the run would be refused it at its first call", r.req.Credentials, name)
		}
	}
	if want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue, envSlip + "=" + fakeSlipID}; !slices.Equal(plain, want) {
		t.Errorf("the launch handed the job %v, want %v", plain, want)
	}
}

// TestASlipNeverNamesAnAccessNoLayerHolds: the launcher's request IS the slip's
// allow-list (credsvc.Slip.Allowed, R9), so a slip carrying a name the
// installation cannot serve would hand the run a credential it may never be
// given, and a name the run does ask for that the slip left out would be the run
// refused at its next call. The launch therefore asks for no slip at all, and
// says which key to fix — by its path, never by the name it wrote, the way
// internal/credsvc's own refusals name the position and not the name (R7).
//
// The access is the installation's own: a repository's file no longer chooses a
// credential or pool, so the key it writes is dropped before the launcher reads
// it (D3762, RA11) and can never reach the slip — the drop, not this refusal, is
// what answers a file at the run's ref. What this pins is the owner's own
// config, the one document that can still name a craft's access.
//
// Mutation (verified, run and restored): drop craft.Resolve's problems
// (`eff, _ :=`) and put every resolved access in the request, and this fails on
// the grant call it makes with `someone-elses-key` in it.
func TestASlipNeverNamesAnAccessNoLayerHolds(t *testing.T) {
	r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		f.appendConfig(t, "crafts:\n  coder: { access: someone-elses-key }\n")
		projectJobCheckoutYAML(t, cascadeLaunchYAML)
	})
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		t.Errorf("the launch asked for a slip naming %v, want no slip at all: a name in there is on the slip's own allow-list", req.Credentials)
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if r.calls != 0 {
		t.Errorf("the launch made %d grant calls, want none", r.calls)
	}
	if want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue}; !slices.Equal(plain, want) {
		t.Errorf("the launch handed the job %v, want %v", plain, want)
	}
	warned := r.warned.String()
	if !strings.Contains(warned, "without a slip") || !strings.Contains(warned, "crafts.coder.access") {
		t.Errorf("the launch said %q, want a warning that this run starts without a slip and the path of the key that stopped it", warned)
	}
	if strings.Contains(warned, "someone-elses-key") {
		t.Errorf("the warning repeats the access the config wrote: %q — the position is what an operator needs, and the name is what must not travel (R7)", warned)
	}
}

// TestALaunchWhoseRefCarriesNoReadableFileAsksForNoSlip: the slip's names are
// resolved from the document the run will read — the one at the ref it clones —
// and a launch that cannot read that one has no stand-in: the launcher's own
// working tree is a document the run never reads (run.go's cascadeRefConfig),
// so a file left on another branch or carrying an uncommitted edit can name a
// set the run will not ask for. Here the ref carries no file at all while the
// working tree carries one, and the launch starts without a slip, saying so,
// rather than filing the working tree's set and meeting the run's first call as
// a refusal with no way back (R9).
//
// Mutation (verified, run and restored): read the document with launchFileConfig
// — whose checkout stands in when the ref cannot be read — and this fails on the
// grant call it makes from the working tree's file the run never sees.
func TestALaunchWhoseRefCarriesNoReadableFileAsksForNoSlip(t *testing.T) {
	r := newSlipLaunchRigOver(t, func(t *testing.T, _ *launchBudgetFixture) { slipCheckoutRefWithoutTheFile(t, cascadeLaunchYAML) })
	// A profile job's launch reads the file at the ref before anything else (J5d-a), so
	// a ref with none is refused outright; it still never asks for a slip from the working tree.
	prev := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.calls++
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	t.Cleanup(func() { slipGrant = prev })
	if _, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now()); err == nil {
		t.Fatal("a launch whose ref carries no readable fugaro.yaml was admitted")
	}
	if r.calls != 0 {
		t.Errorf("the launch made %d grant calls, want none: the run reads the file at the ref it clones and never the working tree's", r.calls)
	}
}

// A resume is granted to the pause's own launcher or to the orchestrator's
// class, so a daemon that presented its operator's token would be refused
// another person's pause.
func TestAResumeTheDaemonMakesPresentsTheDaemon(t *testing.T) {
	const paused = "20261110-090000-abcd"
	const daemonToken = "fake-daemon-identity-token-not-a-real-credential"
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.Header.Get("Authorization") != "Bearer "+daemonToken || r.Header.Get(credsvc.HeaderPersonIdentity) != daemonToken {
			w.WriteHeader(credsvc.StatusRequestRefused)
			_, _ = w.Write([]byte(`{"error":"request_refused","message":"refused: another launcher's pause"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: 1 << 20})
	}))
	t.Cleanup(srv.Close)
	r := newSlipLaunchRig(t)
	prevIdentity, prevGrant := slipIdentity, slipGrant
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	slipGrant = slipGrantOverService
	t.Cleanup(func() { slipIdentity, slipGrant = prevIdentity, prevGrant })
	ask := func() ([]string, error) {
		return runSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", srv.URL)
	}

	r.spec.Resumes = paused
	if env, err := ask(); err == nil {
		t.Errorf("a resume by hand of another person's pause was handed %v, want the service's refusal", env)
	}
	r.env.identity = func(context.Context, string) (string, error) { return daemonToken, nil }
	if env, err := ask(); err != nil || !slices.Equal(env, []string{envSlip + "=" + fakeSlipID}) || path != credsvc.PauseResumePath {
		t.Errorf("the daemon's resume was handed %v, %v at %q, want the slip from the resume route", env, err, path)
	}
	// A new run is the launcher's own, whatever identity its ticket presents.
	r.spec.Resumes = ""
	if env, err := ask(); err != nil || len(env) != 0 {
		t.Errorf("an ordinary launch was handed %v, %v, want the launcher's own token presented", env, err)
	}
}
