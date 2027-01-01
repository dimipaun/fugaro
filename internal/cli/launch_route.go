package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/task"
)

// launchRouteTimeout outlasts the service's 3-minute launch deadline, so a
// launch still in progress there is not read here as unknown.
const launchRouteTimeout = 3*time.Minute + 30*time.Second

const maxLaunchAnswerBytes = 64 << 10

// errLaunchRouteNoMint is a call that never left, so no outage of the service.
var errLaunchRouteNoMint = errors.New("the launch could not mint the identity it presents to the credentials service")

// launchRouteCall is the one POST to the launch route, and a package variable
// for the reason launchAskTicket is one: TestMain answers it with a service
// that does not serve the route, so no other test reaches a service.
var launchRouteCall = postLaunchRoute

// postLaunchRoute is launchRouteCall's real body, named so a test can drive it
// against a service of its own.
func postLaunchRoute(ctx context.Context, i *launchIssuer, req identitywire.LaunchRequest, timeout time.Duration) (int, []byte, error) {
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	identity, err := i.identity(actx, i.service)
	if err != nil {
		return 0, nil, errLaunchRouteNoMint
	}
	body, err := json.Marshal(req)
	if err != nil {
		return 0, nil, errors.New("the launch request could not be built")
	}
	client := slipClient()
	client.Timeout = timeout
	resp, err := personMintDo(actx, identity, func(ctx context.Context, token string) (*http.Response, error) {
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(i.service, "/")+identitywire.LaunchPath, bytes.NewReader(body))
		if err != nil {
			return nil, errors.New("the launch request could not be built")
		}
		hreq.Header.Set("Content-Type", "application/json")
		hreq.Header.Set("Accept", "application/json")
		if err := googlecred.Authorize(hreq, token); err != nil {
			return nil, err
		}
		return client.Do(hreq)
	})
	if err != nil {
		return 0, nil, errors.New("the credentials service did not answer")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLaunchAnswerBytes))
	if err != nil {
		return 0, nil, errors.New("the credentials service's answer could not be read")
	}
	return resp.StatusCode, data, nil
}

const (
	lrOK = iota
	lrAbsent
	lrRefused
	lrUnknown
)

// readRouteAnswer sorts an answer without ever echoing a byte of it: a type
// outside the closed set is unknown, never a refusal.
func readRouteAnswer(status int, body []byte) (identitywire.LaunchResponse, int, string) {
	var out identitywire.LaunchResponse
	switch {
	case slipRouteAbsent(status):
		return out, lrAbsent, ""
	case status == http.StatusOK:
		if json.Unmarshal(body, &out) != nil {
			return out, lrUnknown, ""
		}
		return out, lrOK, ""
	}
	e, err := credsvc.ReadWireError(status, body)
	switch {
	case err != nil:
		return out, lrUnknown, ""
	case e.Error == identitywire.RefusalNotServed:
		return out, lrAbsent, ""
	}
	if _, ok := identitywire.LaunchReason(e.Error); ok {
		forbidden := e.Error == identitywire.LaunchRejected && e.Message == identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden)
		if forbidden {
			return out, lrRefused, identitywire.LaunchRejectedForbidden
		}
		return out, lrRefused, e.Error
	}
	return out, lrUnknown, ""
}

// routeRefusalErr is the one fixed line for a refusal type (or, for the 403
// of Cloud Run, its fixed reason).
func routeRefusalErr(typOrReason string) error {
	if typOrReason == identitywire.LaunchHeld {
		return heldByService()
	}
	reason := typOrReason
	if r, ok := identitywire.LaunchReason(typOrReason); ok {
		reason = r
	}
	return remote(errors.New(identitywire.LaunchRefusalMessage(reason)))
}

func errLaunchRouteAbsent() error {
	return userErr("this installation can't take launches yet: run %s update", selfCommand())
}

// routeRefusal is routeRefusalErr, in the words of this launch's backend. A
// service behind this release refuses the backend field itself as a bad ask.
func (e *cloudEnv) routeRefusal(typOrReason string) error {
	if e.onBatch() {
		switch typOrReason {
		case identitywire.LaunchBadAsk:
			return userErr("the credentials service refused a Cloud Batch launch; nothing started: run %s update, then launch again", selfCommand())
		case identitywire.LaunchRejected:
			return remote(errors.New(identitywire.LaunchRefusalMessage("Cloud Batch refused it")))
		}
	}
	return routeRefusalErr(typOrReason)
}

// routeBackend is the ask's backend: empty is Cloud Run.
func (e *cloudEnv) routeBackend() string {
	if e.onBatch() {
		return identitywire.LaunchBackendBatch
	}
	return ""
}

// routeLaunchRequest is the launch's checked fields: names, bounds and public
// handles, never a command, an env value or a job name.
func (e *cloudEnv) routeLaunchRequest(slug string, spec *task.Spec, job *launchProjectJob, timeout time.Duration, services []string, slips []string) identitywire.LaunchRequest {
	req := identitywire.LaunchRequest{
		Slug: slug, Run: spec.RunID, Profile: job.Profile, Entry: job.Entry,
		TimeoutSeconds: int(timeout / time.Second), Services: services,
		Attempt: e.issuerAttempt,
	}
	// The pause a person's own resume continues is checked by the slip route,
	// and the launch route takes the reference from the orchestrator alone.
	if !e.personResume {
		req.Resumes = spec.Resumes
	}
	for _, s := range slips {
		switch k, v, _ := strings.Cut(s, "="); k {
		case envSlip:
			req.Slip = v
		case creds.PersonSlipEnv:
			req.PersonSlip = v
		}
	}
	return req
}

// launchRouteFor refuses a launch the route would not take, by a probe that
// starts nothing. A cloud run has no other way to start, on Cloud Run or Cloud
// Batch: a service that is absent, a release behind or not yet serving the
// route is a refusal that names `update`.
func (e *cloudEnv) launchRouteFor(ctx context.Context, slug string, spec *task.Spec, job *launchProjectJob, now time.Time) error {
	service := e.ticketServiceURL()
	if service == "" {
		return errLaunchRouteAbsent()
	}
	if err := checkSlipServiceURL(service); err != nil {
		return err
	}
	i := &launchIssuer{service: service, now: now, identity: e.presentedIdentity()}
	req := e.routeLaunchRequest(slug, spec, job, routeRunTimeout(spec, job), nil, nil)
	req.Backend, req.Probe = e.routeBackend(), true
	status, body, err := launchRouteCall(ctx, i, req, slipGrantTimeout)
	if errors.Is(err, errLaunchRouteNoMint) {
		return remote(fmt.Errorf("%w; nothing started: launch again, or run '%s doctor'", err, selfCommand()))
	}
	if err != nil {
		return orchestrator.TagCall(orchestrator.DepCredentialsService, httpjson.Unreachable(ctx), remote(fmt.Errorf("%w; nothing started: launch again, or run '%s doctor'", err, selfCommand())))
	}
	ans, kind, typ := readRouteAnswer(status, body)
	switch {
	case kind == lrAbsent:
		return errLaunchRouteAbsent()
	case kind == lrRefused:
		return e.routeRefusal(typ)
	case kind == lrOK && ans.Admitted:
		return nil
	}
	// A 200 that admits nothing is a verdict, which ErrKind reads as work.
	return orchestrator.TagCall(orchestrator.DepCredentialsService, httpjson.NewServiceAnswer(status, nil, body), remote(fmt.Errorf("the credentials service answered the launch probe with %d; nothing started: run '%s doctor'", status, selfCommand())))
}

// launchViaRoute asks the service to start the run. A refusal is final: one
// POST, no retry. A refused launch is a nil ref with a refusal error and
// dropped=true, so the caller releases its claim; an ambiguous one keeps it.
func (e *cloudEnv) launchViaRoute(ctx context.Context, slug string, spec *task.Spec, job *launchProjectJob, timeout time.Duration, services []string, docker bool, slips []string, now time.Time) (ref backend.ExecutionRef, refusal string, err error) {
	i := &launchIssuer{service: e.ticketServiceURL(), now: now, identity: e.presentedIdentity()}
	req := e.routeLaunchRequest(slug, spec, job, timeout, services, slips)
	req.Backend, req.Docker = e.routeBackend(), docker
	status, body, cerr := launchRouteCall(ctx, i, req, launchRouteTimeout)
	if errors.Is(cerr, errLaunchRouteNoMint) {
		return ref, "", cerr
	}
	if cerr != nil {
		return ref, "", orchestrator.TagCall(orchestrator.DepCredentialsService, httpjson.Unreachable(ctx), cerr)
	}
	ans, kind, typ := readRouteAnswer(status, body)
	switch {
	case kind == lrOK && ans.Execution != "":
		return backend.ExecutionRef{Name: ans.Execution, Job: ans.Job, LogURL: ans.LogURL}, "", nil
	case kind == lrAbsent:
		return ref, identitywire.RefusalNotServed, errLaunchRouteAbsent()
	case kind == lrRefused:
		if typ == identitywire.LaunchRejectedForbidden {
			return ref, identitywire.LaunchRejected, e.startRefused(http.StatusForbidden, e.routeRefusal(typ))
		}
		return ref, typ, e.routeRefusal(typ)
	}
	unusable := errors.New("the credentials service's answer is unusable")
	if we, werr := credsvc.ReadWireError(status, body); werr == nil {
		switch we.Error {
		// "unknown" is the service's word for a job start the platform left open.
		case identitywire.LaunchUnknown:
			return ref, "", e.startRefused(http.StatusBadGateway, unusable)
		case credsvc.ErrorStateUnavailable:
			unusable = errors.New("the credentials service could not judge it")
		}
	}
	return ref, "", orchestrator.TagCall(orchestrator.DepCredentialsService, httpjson.NewServiceAnswer(status, nil, body), unusable)
}

// startRefused tags a job start the service relayed from Cloud Run. Cloud Batch
// has no breaker, so its failure is left untagged and holds nothing else.
func (e *cloudEnv) startRefused(status int, err error) error {
	if e.onBatch() {
		return err
	}
	return &orchestrator.DepError{Dependency: orchestrator.DepCloudRun, Err: err, Cause: &httpjson.ServiceAnswer{Status: status}}
}

// routeRunTimeout is the run's bound the probe and the launch both send: the
// launch's own override, else the job's run timeout, else its task timeout.
func routeRunTimeout(spec *task.Spec, job *launchProjectJob) time.Duration {
	if t := launchTimeoutOf(spec); t > 0 {
		return t
	}
	if job.RunTimeout > 0 {
		return job.RunTimeout
	}
	return job.Timeout
}

// unbuiltImageFix is the fix for a launch refused because job's profile job is
// not deployed while the catalog entry its image is has no build: "" when the
// entry is built, prebuilt or the base image, or the read fails (the refusal
// keeps its own line). It is asked only after a refusal, never on a launch that
// succeeds, and the entry is the one the job's image is, not the job's own.
func (e *cloudEnv) unbuiltImageFix(ctx context.Context, job *launchProjectJob) string {
	if e.lc == nil || job == nil || !job.ProfileJob {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	p, _, err := e.policy.read(ctx, e.lc)
	if err != nil {
		return ""
	}
	jobs, err := infra.ProfileJobs(e.lc, p, "", false)
	if err != nil {
		return ""
	}
	entry := jobs[job.Name].Env[infra.ImageNameEnv]
	if entry == "" {
		return ""
	}
	var pub *config.Catalog
	if p != nil {
		pub = p.ImageCatalog
	}
	unbuilt, err := unbuiltCatalogEntries(ctx, e.lc, pub, []string{entry})
	if err != nil || !slices.Contains(unbuilt, entry) {
		return ""
	}
	n := pluginwire.Printable(entry)
	return fmt.Sprintf("no image built yet: fugaro image build %s, then update", n)
}
