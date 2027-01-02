package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
)

// The launch route (SV1 of docs/job-launch-grant): a launcher asks the service
// to start a run's profile job. This file admits the caller and validates the
// ask; the start itself is startLaunch (launch_start.go).
//
// Every refusal of a verified caller goes through refuseLaunch and writes
// exactly one audit line, with no ticket, slip or caller text in it.

const (
	// maxTaskBytes bounds the task.json the route reads; a launcher's own task
	// is far smaller.
	maxTaskBytes = 1 << 20
	// maxLaunchNameBytes bounds the profile and the entry, which land in a job
	// name hash and on this service's line.
	maxLaunchNameBytes = 128
)

// launchTasks reads runs/<slug>/<run>/task.json with its generation. The
// runs-bucket reader the config-mirror act is wired with satisfies it, so the
// route reads through the service's existing runs grant.
type launchTasks interface {
	ReadMax(ctx context.Context, key string, limit int) ([]byte, int64, error)
}

// launchVerifierOverlap is the O6 fence: a roster service account that is also
// a verifier's or the coordinator's address is refused here.
type launchVerifierOverlap interface {
	HoldsVerifierOrCoordinator(address string) bool
}

// launchRoute verifies the caller and hands the ask on. It is answered ahead of
// the shared parse, as the slip route is: a launcher holds no run identity.
func (s *Server) launchRoute(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, identitywire.RefusalCallerNotAdmitted, err.Error())
		return
	}
	caller, err := s.launcherCaller(ctx, tok)
	if err != nil {
		s.refuseLauncher(w, err)
		return
	}
	s.launchAsk(ctx, w, caller, r)
}

// launchedAsk is what a validated launch hands to startLaunch.
type launchedAsk struct {
	Request identitywire.LaunchRequest
	Spec    task.Spec
	// Canonical is the repository the run belongs to, as the policy names it.
	Canonical string
	// Job is the deployed Cloud Run job, which a Batch run stands in for.
	Job string
	// Account is the one the run's platform runs it as.
	Account string
	// Generation is the task.json generation every check was made from.
	Generation int64
	// TaskDigest is the digest of the task.json bytes every check was made from.
	TaskDigest string
	// ContextRepos is the list the run's identity is signed.
	ContextRepos []string
	Caller       grantCaller
}

// launchAsk judges one ask of a caller the door verified. The order keeps an
// out-of-scope caller from learning anything about a run: the request's own
// shape, then the task read only far enough to name the repository, then the
// launch scope, and only then every fact about the run.
func (s *Server) launchAsk(ctx context.Context, w http.ResponseWriter, caller grantCaller, r *http.Request) {
	who := caller.Account
	refuse := func(status int, typ string) {
		s.refuseLaunch(ctx, w, who, status, typ)
	}
	unavailable := func(cause string, err error) {
		s.log.Error("credsvc: a launch could not be judged", "cause", cause, "error", err)
		s.refuseLaunchUnavailable(ctx, w, who)
	}
	route, _ := identitywire.RouteFor(identitywire.LaunchPath)
	if !route.AdmitsClass(caller.Class) {
		refuse(StatusRequestRefused, identitywire.LaunchNotAdmitted)
		return
	}
	if caller.Class == identitywire.ClassServiceAccount {
		o, ok := s.cfg.Auth.(launchVerifierOverlap)
		if !ok {
			unavailable("the authenticator cannot answer the verifier overlap", errors.New("no HoldsVerifierOrCoordinator"))
			return
		}
		if o.HoldsVerifierOrCoordinator(caller.Account) {
			refuse(StatusRequestRefused, identitywire.LaunchNotAdmitted)
			return
		}
	}
	tasks, _ := s.cfg.ConfigObjects.(launchTasks)
	if s.cfg.Identity.Scope == nil || s.cfg.Identity.Store == nil || s.cfg.Slips == nil || tasks == nil {
		unavailable("the launch route is not wired", errors.New("scope, record store, slips or runs reader missing"))
		return
	}
	cl, err := readCall(r, nil)
	if err != nil || len(cl.body) > maxIdentityRequestBytes {
		refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
		return
	}
	var req identitywire.LaunchRequest
	// Strict, and fail closed: the launcher writes this request, and a newer
	// one may name a field this service does not know. A field that is not
	// read here must never be silently dropped from an ask whose whole point
	// is that no caller chooses a command, an env or a job name.
	if err := identitywire.DecodeStrict(cl.body, &req); err != nil {
		refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
		return
	}
	if req.Probe {
		if !s.launchStartServed() {
			s.launchNotServed(ctx, w, who)
			return
		}
		// The path of a repository's hold is built from the slug.
		if req.Slug != "" && !token.ValidSegment(req.Slug) {
			refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
			return
		}
		held, err := s.launchHeld(ctx, req.Slug, "", "")
		if err != nil {
			unavailable(holdUnread, err)
			return
		}
		if held {
			refuse(StatusUnavailable, identitywire.LaunchHeld)
			return
		}
		s.launchProbeAnswer(ctx, w, who)
		return
	}
	if !launchShapeOK(req, caller.Class) {
		refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
		return
	}

	raw, gen, err := tasks.ReadMax(ctx, "runs/"+req.Slug+"/"+req.Run+"/task.json", maxTaskBytes)
	if err != nil {
		if errors.Is(err, blobx.ErrNotExist) {
			// A run nobody wrote is indistinguishable from one the caller may
			// not launch, so the answer teaches nothing about either.
			refuse(StatusRequestRefused, identitywire.LaunchNoScope)
			return
		}
		unavailable("task.json could not be read", err)
		return
	}
	// Lenient on purpose: the CLI wrote this document and a newer one may carry
	// members this service does not read (F5).
	var spec task.Spec
	canonical, ok := "", false
	if json.Unmarshal(raw, &spec) == nil {
		canonical, ok = launchRepoOf(req.Slug, spec.Repo)
	}
	if !ok {
		refuse(StatusRequestRefused, identitywire.LaunchNoScope)
		return
	}

	account := ProfileJobAccount(s.cfg.GCPProject)
	ask := identitywire.TicketRequest{
		Slug: req.Slug, Run: req.Run, Repo: canonical, Account: account,
		Launcher: who, MaxRuntimeSeconds: req.TimeoutSeconds,
		Attempt: req.Attempt, Resumes: req.Resumes, Workflow: spec.Workflow,
	}
	// Every class sends them, and the orchestrator's check refuses a task that
	// names one. A resume's are resumedContext's to judge, below (D5181).
	contextRepos := launchContextRepos(spec)
	if req.Attempt != "" || (req.Resumes == "" && spec.Resumes == "") {
		ask.ContextRepos = contextRepos
	}
	idc := IdentityCaller{Address: caller.Account, Class: caller.Class}
	sc := scopeOfCall(ctx, s)
	digest := task.Digest(raw)
	var fault *ScopeFault
	var byIntent *intentRefusal
	switch err := s.cfg.Identity.Scope.Check(withAskedTask(withProjects(ctx, s), askedTask{
		read:   func(context.Context) (task.Spec, string, error) { return spec, digest, nil },
		unread: s.intentUnread(req.Slug, req.Run),
	}), idc, ask); {
	case err == nil:
	case errors.As(err, &fault):
		unavailable("the launch scope could not be judged", err)
		return
	case errors.As(err, &byIntent):
		s.log.Warn("credsvc: a launch was refused by its intent", "repository", req.Slug, "run", req.Run, "reason", byIntent.code, "error", err)
		s.writeLaunchLine(ctx, who, ReasonNotAdmitted, byIntent.code+": "+byIntent.said())
		WriteWireError(w, StatusRequestRefused, WireError{
			Error: identitywire.LaunchNoScope, Message: identitywire.LaunchRefusalMessage(byIntent.said()), Reason: byIntent.code,
		})
		return
	default:
		refuse(StatusRequestRefused, identitywire.LaunchNoScope)
		return
	}
	if _, err := s.ticketRepoClaim(ctx, sc, req.Slug, canonical); err != nil {
		var repoFault *ScopeFault
		if errors.As(err, &repoFault) {
			unavailable("the allow-list could not be read", err)
			return
		}
		refuse(StatusRequestRefused, identitywire.LaunchNoScope)
		return
	}

	switch {
	case spec.RunID != req.Run:
		refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
		return
	case spec.TitleLine() == "":
		refuse(StatusRequestRefused, identitywire.LaunchNoTitle)
		return
	}
	// The mapping above and below is asked of the deployed job's account; the run
	// itself is its platform's.
	runsAs := account
	if req.Backend != "" {
		runsAs = identitywire.BatchJobAccount(s.cfg.GCPProject)
	}
	job := gcp.ProfileJobName(req.Profile, req.Entry)
	mapped, _, err := s.ticketAccountAdmitted(ctx, sc, canonical, spec.Workflow, account, job)
	if err != nil {
		unavailable("the published policy could not be read", err)
		return
	}
	if !mapped {
		refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
		return
	}
	if maxSeconds := int64(s.cfg.Identity.MaxRuntime / time.Second); int64(req.TimeoutSeconds) > maxSeconds {
		refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
		return
	}
	var held creds.Slip
	if req.Slip != "" {
		var found bool
		held, found, err = s.cfg.Slips.Slip(ctx, req.Slip)
		if err != nil {
			unavailable("the slip could not be read", err)
			return
		}
		if !found || !slipIsThisLaunchs(held, caller, req, runsAs) {
			refuse(StatusRequestRefused, identitywire.LaunchBadAsk)
			return
		}
	}
	if !samePause(req, spec, held, caller.Class) {
		err = errors.New("the ask, the slip and the task do not name one pause")
	} else if spec.Resumes != "" && len(contextRepos) > 0 {
		contextRepos, err = s.resumedContext(ctx, idc, req.Slug, req.Run, spec.Resumes, contextRepos)
	}
	switch {
	case err == nil:
	case errors.As(err, &fault):
		unavailable("a resume's context repositories could not be judged", err)
		return
	case req.Slip != "" && errors.As(err, new(*resumeUnread)):
		unavailable("a resume's records could not be read", err)
		return
	default:
		s.log.Warn("credsvc: a resume's launch was refused", "repository", req.Slug, "run", req.Run, "error", err)
		refuse(StatusRequestRefused, resumeRefusal(req))
		return
	}
	s.startLaunch(ctx, w, launchedAsk{
		Request: req, Spec: spec, Canonical: canonical, Job: job, Account: runsAs, Generation: gen, TaskDigest: digest,
		ContextRepos: contextRepos, Caller: caller,
	})
}

// resumeRefusal is the word a refused resume is answered with. An older daemon
// asks with no slip, and reads a word it does not know as an unknown outcome
// that keeps its claim and its task.
func resumeRefusal(req identitywire.LaunchRequest) string {
	if req.Slip != "" {
		return identitywire.LaunchResumeRefused
	}
	return identitywire.LaunchNoScope
}

// resumeUnread is a resume's record the database did not give, which is no
// verdict on the resume. An ask with a slip is answered that the service is
// unavailable. One without a slip is an older daemon's, which would keep a claim
// and a task for that answer at every tick, so it is refused as before.
type resumeUnread struct{ err error }

func (e *resumeUnread) Error() string { return e.err.Error() }
func (e *resumeUnread) Unwrap() error { return e.err }

// errResumeUnusable is a record of a resume that is there and that this release
// cannot use.
var errResumeUnusable = errors.New("a record of this resume is not one this release can read")

// resumeReadErr sorts a failed read from a record that is there and is not one
// this release can use.
func resumeReadErr(err error) error {
	if errors.As(err, new(*rtdb.Error)) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &resumeUnread{err}
	}
	return fmt.Errorf("%w: %w", errResumeUnusable, err)
}

// samePause holds the ask, the held slip and the task to one pause, or to none.
// Only the orchestrator's ask can name one on this route, so another class's is
// not compared.
func samePause(req identitywire.LaunchRequest, spec task.Spec, held creds.Slip, class identitywire.CallerClass) bool {
	return (req.Slip == "" || held.Resumes == spec.Resumes) &&
		(class != identitywire.ClassOrchestrator || req.Resumes == spec.Resumes)
}

// standingPause is the pause a resume continues. One that is cancelled, missing
// or unreadable is an error: nothing starts on it. A cancelled one is answered
// beside its error, for a caller that first asks whose it is.
func (s *Server) standingPause(ctx context.Context, slug, resumes string) (creds.Pause, error) {
	pauses := s.pauseStore()
	if pauses == nil {
		return creds.Pause{}, &ScopeFault{What: "the pause records", Err: errors.New("this service holds none")}
	}
	if !resumeValid(resumes) {
		return creds.Pause{}, errors.New("the pause named is not a run id")
	}
	p, found, err := pauses.Pause(ctx, slug, resumes)
	switch {
	case err != nil:
		return creds.Pause{}, resumeReadErr(fmt.Errorf("the pause could not be read: %w", err))
	case !found:
		return creds.Pause{}, errors.New("this service recorded no such pause")
	case p.Cancelled:
		return p, errors.New("the pause was cancelled")
	}
	return p, nil
}

// resumedContext is the context list the run that continues a pause is signed:
// the paused run's own recorded one, never the asked one, which a job can write
// (D5181). An entry that is no longer admitted refuses the whole ask. A
// *ScopeFault is the policy or the roles that could not be read; any other error
// is a refusal, a pause or a record that cannot be read included.
func (s *Server) resumedContext(ctx context.Context, caller IdentityCaller, slug, run, resumes string, asked []string) ([]string, error) {
	p, err := s.standingPause(ctx, slug, resumes)
	if err != nil {
		return nil, err
	}
	if p.ResumedBy != run {
		return nil, errors.New("the pause is not held by this run")
	}
	rec, found, err := s.cfg.Identity.Store.Get(ctx, slug, resumes)
	switch {
	case err != nil:
		return nil, resumeReadErr(fmt.Errorf("the paused run's record could not be read: %w", err))
	case !found:
		return nil, errors.New("the paused run has no record")
	}
	recorded := rec.Claims.ContextRepos
	for _, repo := range asked {
		if !slices.Contains(recorded, repo) {
			return nil, errors.New("the task names a context repository the paused run was not signed")
		}
	}
	if caller.Class != identitywire.ClassOrchestrator {
		err := s.cfg.Identity.Scope.Check(withProjects(ctx, s), caller, identitywire.TicketRequest{
			Slug: slug, Run: run, Repo: rec.Claims.Repo, ContextRepos: recorded,
		})
		if err != nil {
			return nil, err
		}
		return recorded, nil
	}
	// The orchestrator's class holds no role to judge, so today's allow_repos is
	// the whole check.
	kind, _, _ := strings.Cut(rec.Claims.Repo, "/")
	for _, repo := range recorded {
		canonical, err := projectpolicy.Canonical(kind, repo)
		if err != nil {
			return nil, err
		}
		contextSlug, err := task.Slug(kind, repo)
		if err != nil {
			return nil, err
		}
		if _, err := s.ticketRepoClaim(ctx, scopeOfCall(ctx, s), contextSlug, canonical); err != nil {
			return nil, err
		}
	}
	return recorded, nil
}

// launchShapeOK is the request's own shape, which reads nothing of the
// installation. A name whose escaped form differs from the name is one two
// spellings can collapse onto, as on the ticket route.
func launchShapeOK(req identitywire.LaunchRequest, class identitywire.CallerClass) bool {
	switch {
	case !token.ValidSegment(req.Slug) || budget.Key(req.Slug) != req.Slug || !printableHeaderValue(req.Slug, maxSlipSlugBytes):
		return false
	case !task.ValidRunID(req.Run) || budget.Key(req.Run) != req.Run:
		return false
	case !printableHeaderValue(req.Profile, maxLaunchNameBytes) || !printableHeaderValue(req.Entry, maxLaunchNameBytes):
		return false
	case req.TimeoutSeconds <= 0:
		return false
	// A backend this service does not know must never run on Cloud Run instead,
	// and only a Batch run has a daemon to ask for.
	case req.Backend != "" && req.Backend != identitywire.LaunchBackendBatch, req.Docker && req.Backend == "":
		return false
	case req.Slip != "" && !creds.SlipIDUsable(req.Slip), req.PersonSlip != "" && !creds.SlipIDUsable(req.PersonSlip):
		return false
	case class != identitywire.ClassOrchestrator && (req.Attempt != "" || req.Resumes != ""):
		return false
	case req.Attempt != "" && !req.Attempt.Valid():
		return false
	case req.Resumes != "" && (!task.ValidRunID(req.Resumes) || budget.Key(req.Resumes) != req.Resumes):
		return false
	case len(req.Services) > len(identitywire.LaunchServices):
		return false
	}
	seen := map[string]bool{}
	for _, name := range req.Services {
		if !slices.Contains(identitywire.LaunchServices, name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// launchRepoOf is the canonical repository a task's repo names under the slug,
// derived from the slug and never from the caller: exactly one provider kind
// hashes to it.
func launchRepoOf(slug, repo string) (string, bool) {
	if repo == "" {
		return "", false
	}
	for _, kind := range []string{"github", "bitbucket"} {
		if got, err := task.Slug(kind, repo); err != nil || got != slug {
			continue
		}
		canonical, err := projectpolicy.Canonical(kind, repo)
		if err != nil || ValidateRepoClaim(slug, canonical) != nil {
			return "", false
		}
		return canonical, true
	}
	return "", false
}

// slipIsThisLaunchs holds a named slip to this run, the account the run will
// run as and this caller. The orchestrator's slip for a resumed run was granted from
// the pause record, whose launcher is the original one, so for that class the
// run and the account are the whole binding.
func slipIsThisLaunchs(sl creds.Slip, caller grantCaller, req identitywire.LaunchRequest, account string) bool {
	if sl.Slug != req.Slug || sl.Run != req.Run || sl.ExpectedAccount != account {
		return false
	}
	return caller.Class == identitywire.ClassOrchestrator || sl.Launcher == caller.Principal
}

// refuseLaunch answers one refusal with the type's fixed reason and records it.
//
// A hold's is a 503, because it is a wait. No typed refusal is a 403: the CLI
// re-POSTs a 403 with a second identity, and a refusal is final. The
// door's own caller refusals keep their 403.
func (s *Server) refuseLaunch(ctx context.Context, w http.ResponseWriter, caller string, status int, typ string) {
	reason, _ := identitywire.LaunchReason(typ)
	s.refuseLaunchReason(ctx, w, caller, status, typ, reason)
}

func (s *Server) refuseLaunchReason(ctx context.Context, w http.ResponseWriter, caller string, status int, typ, reason string) {
	msg := identitywire.LaunchRefusalMessage(reason)
	audit := ErrorRequestRefused
	if typ == identitywire.LaunchNotAdmitted || typ == identitywire.LaunchNoScope {
		audit = ReasonNotAdmitted
	}
	if typ == identitywire.LaunchHeld {
		audit = ErrorStateUnavailable
	}
	s.writeLaunchLine(ctx, caller, audit, typ+": "+reason)
	s.refuse(w, status, typ, msg)
}

// refuseLaunchUnavailable is the service's own failure, never a verdict on the
// caller; the cause is in the log and not in the answer.
func (s *Server) refuseLaunchUnavailable(ctx context.Context, w http.ResponseWriter, caller string) {
	s.writeLaunchLine(ctx, caller, ErrorStateUnavailable, "the launch could not be judged")
	s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the credentials service could not judge the launch; nothing started")
}

func (s *Server) writeLaunchLine(ctx context.Context, caller, status, reason string) {
	if err := s.audit.Write(ctx, AuditEvent{Caller: caller, Purpose: PurposeSlipGrant, Status: status, Reason: reason}); err != nil {
		s.log.Error("credsvc: a launch could not be audited", "error", err)
	}
}

// launchProbeAnswer answers a probe: admitted, and nothing started.
func (s *Server) launchProbeAnswer(ctx context.Context, w http.ResponseWriter, caller string) {
	s.writeLaunchLine(ctx, caller, StatusOK, "launch probe admitted")
	body, err := json.Marshal(identitywire.LaunchResponse{Admitted: true})
	if err != nil {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the probe's answer could not be built")
		return
	}
	writeSlipAnswer(w, body)
}

// launchServed is the switch for the whole start: the probe and the start both
// ask it, through launchStartServed, so a probe never promises what the start
// would refuse. It is a variable so a test can hold the route back.
var launchServed = func() bool { return true }

// launchNotServed answers "not served" with one audit line, and nothing starts.
func (s *Server) launchNotServed(ctx context.Context, w http.ResponseWriter, caller string) {
	s.writeLaunchLine(ctx, caller, ErrorStateUnavailable, "the launch start is not served")
	s.refuseLaunchNotServed(w)
}

func (s *Server) refuseLaunchNotServed(w http.ResponseWriter) {
	s.refuse(w, StatusUnavailable, identitywire.RefusalNotServed, "this service does not serve launches yet; run fugaro update")
}
