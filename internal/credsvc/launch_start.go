package credsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/batch"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

// The start of a launch (SV2 of docs/job-launch-grant): the route claims the
// run's launch mark, writes its record with a fresh ticket, starts the profile
// job (or the Batch job that stands in for it, launch_batch.go) and answers. The
// job is started with the task ID's env and nothing a caller chose: no args, and
// no env but what LaunchEnvFor builds.

const (
	// launchDeadline bounds everything from the mark's write to its terminal
	// write, on a context a disconnecting client cannot cancel. launchMarkLease
	// is strictly longer, so a `starting` mark past it belongs to a POST that has
	// returned or died.
	launchDeadline = 3 * time.Minute
	// launchCallDeadline bounds the platform's start inside launchDeadline.
	launchCallDeadline = 2 * time.Minute

	// The names the run's image reads. They repeat runner.SlipEnv,
	// runner.EnvReviewJob and providers.EnvCredentialsServiceURL, which this
	// package cannot import; internal/cli's launch_env_pin_test holds them equal.
	envLaunchSlip       = "FUGARO_SLIP"
	envLaunchReviewJob  = "FUGARO_REVIEW_JOB"
	envLaunchServiceURL = "FUGARO_CREDENTIALS_SERVICE_URL"
)

// The lease must outlive the deadline, or a live POST's mark could be taken over.
const _ = uint(launchMarkLease - launchDeadline - 1)

// Launched is what the service holds once a launch is validated, for the env
// builder. Its ticket is a credential: it prints and logs as redacted.
type Launched struct {
	Ticket string
	URL    string
	Review bool
	// KeysServed says the profile's provider keys are read from the service. A
	// service that admitted the launch serves the profile it maps, so it is the
	// service that knows it (U3).
	KeysServed bool
}

func (l Launched) String() string   { return fmt.Sprintf("Launched{ticket redacted, url %s}", l.URL) }
func (l Launched) GoString() string { return l.String() }
func (l Launched) LogValue() slog.Value {
	return slog.StringValue(l.String())
}

// LaunchEnvFor builds the execution's env under the names the CLI's launch has
// always used, so every job image reads it unchanged (D4609).
func LaunchEnvFor(req identitywire.LaunchRequest, l Launched) []string {
	var env []string
	if l.URL != "" {
		env = append(env, envLaunchServiceURL+"="+l.URL)
	}
	if l.KeysServed {
		env = append(env, config.ProviderKeysServedEnv+"="+config.ServedValue)
	}
	if req.Slip != "" {
		env = append(env, envLaunchSlip+"="+req.Slip)
	}
	if req.PersonSlip != "" {
		env = append(env, creds.PersonSlipEnv+"="+req.PersonSlip)
	}
	env = append(env, backend.ServicesEnv+"="+strings.Join(req.Services, " "))
	if l.Review {
		env = append(env, envLaunchReviewJob+"=1")
	}
	if l.Ticket != "" {
		env = append(env, identitywire.TicketEnv+"="+l.Ticket)
	}
	return env
}

// launchStartServed is the one question the probe and the start both ask: this
// service can start a launch only with an issuer, a store that keeps the mark,
// a backend and its own address to hand the run.
func (s *Server) launchStartServed() bool {
	if !launchServed() || s.cfg.Identity.Signer == "" || s.cfg.Backend == nil || s.cfg.BaseURL == "" {
		return false
	}
	_, ok := s.cfg.Identity.Store.(LaunchMarks)
	return ok
}

// launchRun is one POST's hold on the run's launch mark.
type launchRun struct {
	s     *Server
	ask   launchedAsk
	marks LaunchMarks
	// created is true when this POST wrote the mark rather than took it over.
	created bool
	nonce   string
}

// startLaunch continues a validated launch.
func (s *Server) startLaunch(ctx context.Context, w http.ResponseWriter, ask launchedAsk) {
	who := ask.Caller.Account
	if !s.launchStartServed() {
		s.launchNotServed(ctx, w, who)
		return
	}
	// A detached context: a client that disconnects must not skip the terminal
	// write of the mark.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), launchDeadline)
	defer cancel()

	on, which, err := s.cfg.Kills.Stop(ctx, ask.Request.Slug)
	switch {
	case err != nil:
		s.log.Error("credsvc: the stop switches could not be read for a launch", "error", err)
		s.refuseLaunchUnavailable(ctx, w, who)
		return
	case on:
		s.writeLaunchLine(ctx, who, ErrorStateUnavailable, "the launch is stopped by the "+which+" kill switch")
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the credentials service is stopped by the "+which+" kill switch; nothing started")
		return
	}
	held, err := s.launchHeld(ctx, ask.Request.Slug, ask.Request.Run, ask.Spec.Resumes)
	if err != nil {
		s.log.Error("credsvc: the holds could not be judged for a launch", "error", err)
		s.refuseLaunchUnavailable(ctx, w, who)
		return
	}
	marks := s.cfg.Identity.Store.(LaunchMarks)
	if held {
		s.refuseHeldStart(ctx, w, ask, marks)
		return
	}

	l := &launchRun{s: s, ask: ask, marks: marks}
	switch owned, err := l.claim(ctx); {
	case err != nil:
		s.log.Error("credsvc: the launch mark could not be claimed", "error", err)
		s.refuseLaunchUnavailable(ctx, w, who)
		return
	case !owned:
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchLaunched)
		return
	}
	l.run(ctx, w)
}

// refuseHeldStart answers a start that a hold stops, and writes nothing. A launch
// accepted before the hold is a run in progress, and the CLI drops its claim on
// `launch_held`, so only a run with no mark is told that nothing started. A mark
// this caller could take over is a launch whose answer was lost: its run may be
// going, which only a claimed or registered record settles.
func (s *Server) refuseHeldStart(ctx context.Context, w http.ResponseWriter, ask launchedAsk, marks LaunchMarks) {
	slug, run, who := ask.Request.Slug, ask.Request.Run, ask.Caller.Account
	m, _, marked, err := marks.GetLaunchMark(ctx, slug, run)
	launched := marked && launchMarkExit(&m, who, s.now()) == exitLaunched
	if err == nil && marked && !launched {
		var rec identitywire.Record
		rec, _, err = s.cfg.Identity.Store.Get(ctx, slug, run)
		launched = rec.Claimed.Account != "" || rec.JobID != ""
	}
	switch {
	case err != nil:
		s.log.Error("credsvc: a held launch's mark or record could not be read", "error", err)
		s.refuseLaunchUnavailable(ctx, w, who)
	case launched:
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchLaunched)
	case marked:
		s.refuseLaunchUnknown(ctx, w, who)
	default:
		s.refuseLaunch(ctx, w, who, StatusUnavailable, identitywire.LaunchHeld)
	}
}

// claim creates the mark, or takes over a relaunchable one of this caller
// (launchMarkExit), and reports whether this POST now owns it. A POST that
// loses the create re-reads once; one that loses a takeover is a launched run.
func (l *launchRun) claim(ctx context.Context) (bool, error) {
	slug, run, who := l.ask.Request.Slug, l.ask.Request.Run, l.ask.Caller.Account
	nonce, err := randomHex(16)
	if err != nil {
		return false, err
	}
	for range 2 {
		m, etag, found, err := l.marks.GetLaunchMark(ctx, slug, run)
		if err != nil {
			return false, err
		}
		var read *launchMark
		if found {
			read = &m
		}
		mine := launchMark{Caller: who, State: launchStarting, At: l.s.now(), Nonce: nonce, TaskDigest: l.ask.TaskDigest}
		var werr error
		switch launchMarkExit(read, who, mine.At) {
		case exitLaunched:
			return false, nil
		case exitCreate:
			werr = l.marks.CreateLaunchMark(ctx, slug, run, mine)
			l.created = true
		case exitTakeover:
			werr = l.marks.UpdateLaunchMark(ctx, slug, run, etag, mine)
			if errors.Is(werr, ErrLaunchMarkMoved) {
				return false, nil
			}
			l.created = false
		}
		switch {
		case werr == nil:
			l.nonce = nonce
			return true, nil
		case errors.Is(werr, ErrLaunchMarkMoved):
			continue
		}
		return false, werr
	}
	return false, nil
}

// settle writes the mark's terminal state, only while the nonce is still this
// POST's: a changed nonce is a takeover, and the write yields to it. to == ""
// is a definitive refusal, which deletes a mark this POST created and marks a
// taken-over one ambiguous, because the attempt it took over may have started.
func (l *launchRun) settle(ctx context.Context, to string) {
	slug, run := l.ask.Request.Slug, l.ask.Request.Run
	if to == "" && !l.created {
		to = launchAmbiguous
	}
	for range 3 {
		m, etag, found, err := l.marks.GetLaunchMark(ctx, slug, run)
		if err != nil {
			l.s.log.Error("credsvc: the launch mark could not be read to settle it", "error", err)
			return
		}
		if !found || m.Nonce != l.nonce {
			return
		}
		if to == "" {
			err = l.marks.DeleteLaunchMark(ctx, slug, run, etag)
		} else {
			m.State, m.At = to, l.s.now()
			err = l.marks.UpdateLaunchMark(ctx, slug, run, etag, m)
		}
		if !errors.Is(err, ErrLaunchMarkMoved) {
			if err != nil {
				l.s.log.Error("credsvc: the launch mark could not be settled", "error", err)
			}
			return
		}
	}
}

// refuse ends a launch that started nothing and answers its typed refusal.
func (l *launchRun) refuse(ctx context.Context, w http.ResponseWriter, typ string) {
	l.settle(ctx, "")
	l.s.refuseLaunch(ctx, w, l.ask.Caller.Account, StatusRequestRefused, typ)
}

// run is the owned mark's half: the record, then the start, then the answer.
func (l *launchRun) run(ctx context.Context, w http.ResponseWriter) {
	s, ask := l.s, l.ask
	who, req := ask.Caller.Account, ask.Request
	spec := backend.LaunchSpec{
		Repo: backend.RepoRef{Repo: ask.Spec.Repo, Slug: req.Slug}, Workflow: ask.Spec.Workflow, RunID: req.Run,
		Job: ask.Job, Timeout: time.Duration(req.TimeoutSeconds) * time.Second, Docker: req.Docker,
	}
	var be *batch.Backend
	if req.Backend != "" {
		if be = l.openBatch(ctx, w); be == nil {
			return
		}
	}
	rec, ticket, ok, err := s.launchRecord(ctx, ask)
	if be != nil {
		rec.Job = identitywire.JobName(be.JobName(spec))
	}
	switch {
	case err != nil:
		s.log.Error("credsvc: a launch's record could not be built", "error", err)
		// Nothing was written but the mark, and the mark is relaunchable by
		// this caller after the lease; a fault that is not the ask's is not
		// worth a settled state.
		l.settle(ctx, "")
		s.refuseLaunchUnavailable(ctx, w, who)
		return
	case !ok:
		l.refuse(ctx, w, identitywire.LaunchBadAsk)
		return
	}
	mark := launchMark{Caller: who, State: launchStarting, Nonce: l.nonce}
	switch err := l.marks.PutLaunch(ctx, ask.Request.Slug, ask.Request.Run, rec, mark); {
	case err == nil:
	case errors.Is(err, identitywire.ErrClaimed):
		l.settle(ctx, launchStarted)
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchLaunched)
		return
	case errors.Is(err, ErrLaunched):
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchLaunched)
		return
	case errors.Is(err, ErrJobAlreadyRegistered):
		// A mark this POST took over is left to its own lease.
		if l.created {
			l.settle(ctx, "")
		}
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchLaunched)
		return
	case errors.Is(err, identitywire.ErrAnotherCaller) && ask.Spec.Resumes != "":
		l.refuse(ctx, w, resumeRefusal(ask.Request))
		return
	case errors.Is(err, identitywire.ErrAnotherCaller):
		l.refuse(ctx, w, identitywire.LaunchNoScope)
		return
	default:
		s.log.Error("credsvc: a launch's record could not be written", "error", err)
		s.refuseLaunchUnavailable(ctx, w, who)
		return
	}

	// Read again now that the record is written: a cancel marks the pause before
	// it withdraws the record, so one of the two always sees the other (D5188).
	if resumes := ask.Spec.Resumes; resumes != "" {
		if _, err := s.standingPause(ctx, req.Slug, resumes); err != nil {
			s.log.Warn("credsvc: a resume's launch was refused at its start", "repository", req.Slug, "run", req.Run, "resumes", resumes, "error", err)
			if err := l.marks.Withdraw(ctx, req.Slug, req.Run, rec.TicketHash); err != nil {
				// Its ticket was given to nobody, so nothing can claim it.
				s.log.Error("credsvc: a refused resume's record could not be withdrawn", "repository", req.Slug, "run", req.Run, "error", err)
			}
			if req.Slip != "" && errors.As(err, new(*resumeUnread)) {
				l.settle(ctx, "")
				s.refuseLaunchUnavailable(ctx, w, who)
				return
			}
			l.refuse(ctx, w, resumeRefusal(req))
			return
		}
	}

	spec.Env = LaunchEnvFor(req, Launched{
		Ticket: ticket, URL: s.cfg.BaseURL, KeysServed: true,
		Review: ask.Spec.Mode == recipe.ModeReview || ask.Spec.ReviewClass,
	})
	start := s.cfg.Backend.Launch
	if be != nil {
		start = be.Launch
	}
	cctx, ccancel := context.WithTimeout(ctx, launchCallDeadline)
	ref, err := start(cctx, spec)
	ccancel()
	if be != nil && batchJobExists(err) {
		l.dropLeftover(ctx, w, be, rec)
		return
	}
	if err != nil {
		l.launchFailed(ctx, w, err, ticket)
		return
	}
	if be != nil && !l.registerBatch(ctx, w, be, rec, ref.ID) {
		return
	}
	l.settle(ctx, launchStarted)
	s.writeLaunchLine(ctx, who, StatusOK, "launched "+req.Slug+" "+task.ShortRun(req.Run)+" "+ask.Job)
	body, err := json.Marshal(identitywire.LaunchResponse{Execution: ref.Name, Job: ref.Job, LogURL: ref.LogURL})
	if err != nil {
		// The execution exists: the retry meets a started mark and is told so.
		s.refuse(w, StatusUnavailable, identitywire.LaunchUnknown, "the answer could not be built; fugaro run --retry reads the run")
		return
	}
	writeSlipAnswer(w, body)
}

// launchFailed maps the platform's error (D4610). Only a definitive refusal
// frees the run; anything else may have started an execution.
func (l *launchRun) launchFailed(ctx context.Context, w http.ResponseWriter, err error, ticket string) {
	s, who := l.s, l.ask.Caller.Account
	// The platform may quote the request it was given, and the ticket is in it.
	s.log.Error("credsvc: the platform did not start a launch", "error", strings.ReplaceAll(err.Error(), ticket, "[redacted]"))
	if !errors.Is(err, backend.ErrRejected) {
		l.settle(ctx, launchAmbiguous)
		s.refuseLaunchUnknown(ctx, w, who)
		return
	}
	l.settle(ctx, "")
	var ge *googleapi.Error
	switch {
	case errors.Is(err, backend.ErrNotFound):
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchNotDeployed)
	case errors.As(err, &ge) && ge.Code == http.StatusForbidden:
		s.refuseLaunchReason(ctx, w, who, StatusRequestRefused, identitywire.LaunchRejected, identitywire.LaunchRejectedForbidden)
	default:
		s.refuseLaunch(ctx, w, who, StatusRequestRefused, identitywire.LaunchRejected)
	}
}

// refuseLaunchUnknown answers a launch that may have started: the caller keeps
// its claim.
func (s *Server) refuseLaunchUnknown(ctx context.Context, w http.ResponseWriter, who string) {
	s.writeLaunchLine(ctx, who, ErrorStateUnavailable, "the launch's outcome is unknown")
	s.refuse(w, StatusUnavailable, identitywire.LaunchUnknown, "the credentials service could not tell whether the launch started; run fugaro run --retry")
}

// launchRecord mints the run's ticket in process, from the one read of the
// task: the ticket route's own claims and checks. ok is false for an ask the
// record could not carry; err is the service's own failure.
func (s *Server) launchRecord(ctx context.Context, ask launchedAsk) (rec identitywire.Record, ticket string, ok bool, err error) {
	req, spec := ask.Request, ask.Spec
	branch, branchOK := launchBranch(spec)
	if !branchOK {
		return rec, "", false, nil
	}
	purpose := identitywire.PurposeReview
	if branch != "" {
		purpose = identitywire.PurposeCode
	}
	project, found := installationProject(s)
	if !found {
		return rec, "", false, errors.New("the installation's own project claim could not be read")
	}
	now := s.now()
	claims := token.Claims{
		Slug: budget.Key(req.Slug), Run: budget.Key(req.Run),
		FX: token.ExpiryFX(now, time.Duration(req.TimeoutSeconds)*time.Second),
		FP: project, RB: ask.Caller.Account, Branch: branch, PRs: launchPRs(spec),
		Repo: ask.Canonical, Workflow: spec.Workflow, Purpose: string(purpose), ProfileJob: ask.Job,
		ContextRepos: ask.ContextRepos,
	}
	if signableClaims(claims) != nil {
		return rec, "", false, nil
	}
	over, err := s.ticketRunEnded(ctx, scopeOfCall(ctx, s), req.Slug, req.Run)
	if err != nil {
		return rec, "", false, err
	}
	if over {
		return rec, "", false, nil
	}
	ticket, err = newTicket(req.Slug, req.Run)
	if err != nil {
		return rec, "", false, err
	}
	return identitywire.Record{
		Caller: ask.Caller.Account, Class: ask.Caller.Class, At: now, Claims: claims,
		ExpectedAccount: ask.Account, TicketHash: identitywire.Digest(ticket), Attempt: req.Attempt,
	}, ticket, true, nil
}

// launchBranch is the branch the run's identity may push, from the task alone:
// the run's own for an implementing run, none for any other mode, and a follow-up's own branch when it is one of this installation's.
func launchBranch(spec task.Spec) (string, bool) {
	implements := spec.ReviewPRs == nil && (spec.Mode == "" || spec.Mode == recipe.ModeImplement)
	// run_branch is the launcher's word and a queued task.json can be rewritten
	// (F27), so it is pinned to this run's own ID here and nowhere else is trusted.
	if spec.RunBranch != "" {
		root, ok := task.BranchRunID(spec.RunBranch)
		if !ok || root != spec.RunID || spec.Branch != "" || !implements {
			return "", false
		}
		return spec.RunBranch, true
	}
	if !implements {
		return "", true
	}
	if spec.Branch == "" {
		return "fugaro/" + spec.RunID, true
	}
	root, ok := task.BranchRunID(spec.Branch)
	if !ok || root > spec.RunID {
		return "", false
	}
	return spec.Branch, true
}

// launchPRs are the pull requests the run's identity may write.
func launchPRs(spec task.Spec) []int {
	if len(spec.ReviewPRs) > 0 {
		return append([]int(nil), spec.ReviewPRs...)
	}
	if spec.PR > 0 {
		return []int{spec.PR}
	}
	return nil
}

func launchContextRepos(spec task.Spec) []string {
	var out []string
	for _, e := range spec.ContextRepos {
		bare, _ := task.SplitContextEntry(e)
		out = append(out, bare)
	}
	return out
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
