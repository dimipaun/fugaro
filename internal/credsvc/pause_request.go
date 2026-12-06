package credsvc

// The pause request (docs/model-credentials-routing/contract-pause.md, the
// launcher's own pause; plan task PR22).
//
// A pause this service decides by itself is one a credential ran out of (R12,
// PR3): the run is answered `pause` and its own /pause is honoured from that
// answer. This route is the OTHER way a run suspends itself — its launcher asks
// for it — and the two meet at the same /pause, which is why what this route
// writes is a RECORD rather than an answer: the run meets the request minutes
// later, at its next quiet point, and the service may have scaled to zero
// between the two calls. The request lives under creds/pause-requests/ (see
// internal/creds's pause_request.go), which is the service's own store beside
// the slip and the pause record, and /pause reads it when no answer of this
// service's decided a pause for that run.
//
// THE LAUNCHER IS THE AUTHORITY AND THE INSTANT IS ITS OWN. What is written
// here is the principal this service VERIFIED (launcherCaller — a person on the
// installation's roster, or one of its roster service accounts, holding its own
// Google ID token and no run identity at all) and the instant that launcher
// asked its run back at. The run's job contributes neither: the job cannot reach
// this path, and the /pause it later makes carries no member at all (R8). A
// resume instant the job chose — one the message channel or a run's own record
// could carry — would be exactly the figure D3189 makes the service's, so the
// instant travels here, from the launcher, over a route the job has no identity
// for.
//
// WHAT THIS ROUTE DOES NOT DECIDE. It does not decide that the run WILL pause:
// the run answers it at its next quiet point, and a run in a stage that cannot
// suspend ends without one (its own record says which). It does not compare the
// caller with the run's launcher either, because it cannot: the launch's slip
// is keyed by an id this service mints and no index of runs exists (D143's "no
// admin endpoint", and the service holds no reader of the runs bucket). That
// comparison is made where the run's own slip IS presented — inside the /pause
// this request is honoured from, against the launcher the service recorded
// there (pauseRoute, R7/R8) — and a request whose launcher is not the run's own
// is refused there, with the run ending as a credential-starved one rather than
// pausing for a stranger. The launcher class is the installation's roster, and
// every one of its members can already steer another's run in the same
// repository (`fugaro tell --wrap-up`), so what that refusal costs is bounded by
// a reach the channel of messages already has.
//
// THE TWO REFUSALS THAT ARE ABOUT THE PAUSE ITSELF. An installation with no
// resident orchestrator resumes nothing (D3186), and a resume by hand
// (`fugaro resume`, the plan's own half) is not a thing every release has: a
// request recorded there would leave a run nothing picks up. So the request is
// refused when the project's own switch says no orchestrator stands, and when
// the launcher is a service account — the class whose runs are never resumed,
// because a resumed run's slip is written with a launcher's own numeric account
// id and a service account has none (noGrantForTheOrchestrator, pauseAction).
// Both are refused HERE, where the person who typed the command is reading, and
// not at the /pause, where the same facts would end the run.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
)

// PurposePauseRequest is the launcher's own request that its running run
// suspend itself, over the route of this file. It is a purpose of its own and
// not the pause's, for the reason the purpose set exists: an operator greps it,
// and a launcher's request is not the run's own report that it has saved.
//
// Its line names the verified caller, the run and the repository the request is
// about, and NO job and NO credential: the act is a launcher's own statement
// about a run it launched, made with no run identity at all, and it touches no
// bundle entry — it writes a record of names and one instant — so a credential's
// name on its line would be an entry this service never read. That is the shape
// checked's caller-without-job rule admits (callerWithoutJobPurpose) and the
// reason a successful request writes no audit line at all, like the cancel and
// the /pause beside it: the OK branch of that rule wants a credential, and this
// act has none, so what records it is the service's own log line.
const PurposePauseRequest = "pause_request"

// PauseRequestPath is the route a run's launcher asks it to pause through: one
// POST whose body names the repository, the run and the instant the launcher
// wants it back at, answered with no member.
const PauseRequestPath = "/v1/pause/request"

// PauseRequestCall is the route's body: which run is asked to pause, and when
// its launcher wants it back.
//
// There is deliberately no principal member — not even one the route would hold
// to the caller, which is the cancel body's rule and its reason: the request is
// the launcher's own act about a run it launched, so the principal recorded is
// the one the service verified, and a body that names one is a shape this route
// does not have, refused by the strict decode below.
//
// ResumeAt is in epoch milliseconds UTC, which is the unit the pause record and
// the paused node keep instants in (runstore.PauseNode.ResumeAt), so the figure
// the launcher typed reaches the node without a second conversion to disagree
// with.
type PauseRequestCall struct {
	Slug     string `json:"slug"`
	Run      string `json:"run"`
	ResumeAt int64  `json:"resume_at"`
}

// pauseRequests is the face of the store this route writes through. It is asked
// as its own interface beside pauseRecords, the cancel's shape and for its
// reason: a deployment whose store cannot write a request refuses one rather
// than leaving the run to suspend itself against a service that never heard
// anybody ask.
type pauseRequests interface {
	WritePauseRequest(ctx context.Context, slug, run string, r creds.PauseRequest) error
}

// pauseRequestStore is the deployment's own record store, as this route writes
// it, or nil for a service that has none.
func (s *Server) pauseRequestStore() pauseRequests {
	p, _ := s.cfg.Slips.(pauseRequests)
	return p
}

// pauseRequestRefusals, one sentence each, and none of them carries a value: the
// run and the repository are named by the answer's own fields and never repeated
// into a refusal, and no launcher's identity is ever named (the package's
// no-echo rule).
const (
	pauseRequestNoRunIdentity     = "this route takes no run identity: a pause is asked for by the run's launcher, and a caller presenting one is a call of a shape it does not have"
	pauseRequestNoOrchestrator    = "this project has no record of a resident orchestrator, so a pause asked for here would be a run nothing resumes; a run that must stop is cancelled instead"
	pauseRequestLauncherIsMachine = "a pause is recorded with the launcher whose own identity resumes it, and a service account's runs are never resumed; a run that must stop is cancelled instead"
	pauseRequestInstantPast       = "the instant the pause is asked for at is not in the future, so the run would be resumed at once or never"
	pauseRequestNoStore           = "this service holds no record of the pauses it decided"
	pauseRequestUnwritten         = "the pause request could not be recorded"
)

// readPauseRequestCall reads the route's body out of the call the handler
// already read (readCall), which is where the launcher's own token was
// registered with the service's redaction for the length of this call.
//
// The decode is strict, as every body of this contract is, and the three
// members are held to their shapes: a slug is one database segment and a run id
// is the grammar every surface spells a run in (task.ValidRunID), so what
// reaches the record write below is never a value that could name another node.
// The instant is checked where the clock is (the handler), because a body reader
// has none.
func readPauseRequestCall(body []byte) (PauseRequestCall, error) {
	if len(body) > maxMintRequestBytes {
		return PauseRequestCall{}, errors.New("the body is larger than the bytes this service accepts")
	}
	var req PauseRequestCall
	if err := decodeStrict(body, &req); err != nil {
		return PauseRequestCall{}, errors.New("the body is not one JSON object of this route's fields: a pause is asked for by naming the repository, the run and the instant it should be resumed at")
	}
	if req.Slug == "" || !token.ValidSegment(req.Slug) {
		return PauseRequestCall{}, errors.New("the call names no repository: a pause is one run's, and the run is recorded in its repository")
	}
	if !task.ValidRunID(req.Run) {
		return PauseRequestCall{}, errors.New("the call names no run id")
	}
	if req.ResumeAt <= 0 {
		return PauseRequestCall{}, errors.New("the call names no instant to resume the run at")
	}
	return req, nil
}

// pauseRequest is the route's handler: verify the launcher, read the body,
// check that a pause here could be resumed at all, and record the request.
func (s *Server) pauseRequest(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		// No line: the call is refused before its caller was verified, which is
		// the one refusal on this route with nothing to name.
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := s.launcherCaller(ctx, tok)
	if err != nil {
		// The class's own refusal, answered as the grant route answers one: a
		// typed refusal and no line, because nothing has been verified.
		s.refuseLauncher(w, err)
		return
	}
	if r.Header.Get(HeaderRunIdentity) != "" || r.Header.Get(HeaderRunJob) != "" {
		s.refusePauseRequest(ctx, w, caller.Account, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+pauseRequestNoRunIdentity)
		return
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		s.refusePauseRequest(ctx, w, caller.Account, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	req, err := readPauseRequestCall(cl.body)
	if err != nil {
		s.refusePauseRequest(ctx, w, caller.Account, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	// From here the repository and the run are known, so every refusal below
	// names them: a line an operator reads says which run's pause was refused.
	refuse := func(status int, typ, message string) {
		s.refusePauseRequest(ctx, w, caller.Account, req.Run, req.Slug, status, typ, message)
	}
	// The stop switches, read HERE because this route is answered ahead of the
	// shared parse that reads them for every other route. A stopped service
	// decides nothing, and a request is a decision to suspend a run.
	on, which, err := s.cfg.Kills.Stop(ctx, req.Slug)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the operator's stop switches could not be read")
		return
	}
	if on {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	// What a pause here would be resumed by, asked before it is recorded: the
	// project's own switch says whether a resident orchestrator stands (D3186),
	// and the launcher's class says whether a resume could ever be granted to
	// this run (pauseAction's service-account arm). Neither answer is about the
	// request's shape, and both are refusals of it: a request recorded where
	// nothing can resume the run is a run suspended for good.
	if set, err := s.pauseSettingsOf(ctx); err != nil {
		s.log.Error("credsvc: the pause settings could not be read for a launcher's request", "repository", req.Slug, "run", req.Run, "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, "the project's pause settings could not be read")
		return
	} else if !set.resident {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+pauseRequestNoOrchestrator)
		return
	}
	if caller.Principal.Kind == routing.PrincipalServiceAccount {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+pauseRequestLauncherIsMachine)
		return
	}
	if req.ResumeAt <= s.now().UnixMilli() {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+pauseRequestInstantPast)
		return
	}
	store := s.pauseRequestStore()
	if store == nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, pauseRequestNoStore)
		return
	}
	// The record is the service's own: the principal read from the caller's
	// verified identity and never from the body (there is no member for one), and
	// the instant the launcher asked its run back at. A second request for the
	// same run replaces the first (creds.WritePauseRequest): a launcher that
	// asks again is one who changed their mind about the instant.
	if err := store.WritePauseRequest(ctx, req.Slug, req.Run, creds.PauseRequest{Launcher: caller.Principal, ResumeAt: req.ResumeAt}); err != nil {
		s.log.Error("credsvc: a launcher's pause request could not be recorded", "repository", req.Slug, "run", req.Run, "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, pauseRequestUnwritten)
		return
	}
	s.log.Info("credsvc: a launcher asked its run to pause", "repository", req.Slug, "run", req.Run,
		"launcher", caller.Account, "resume_at", time.UnixMilli(req.ResumeAt).UTC().Format(time.RFC3339))
	w.WriteHeader(http.StatusOK)
}

// refusePauseRequest writes the route's one line for a refusal: the verified
// caller, the run and the repository when they are known, the purpose and the
// status — and no credential and no job, which is the shape this purpose's line
// has (PurposePauseRequest).
func (s *Server) refusePauseRequest(ctx context.Context, w http.ResponseWriter, caller, run, repository string, status int, typ, message string) {
	if err := s.audit.Write(ctx, AuditEvent{
		Caller: caller, Run: run, Repository: repository, Purpose: PurposePauseRequest, Status: typ,
	}); err != nil {
		// The service's own log line is where an operator reads a line it could
		// not record, for the reason refusePauseCancel gives: the answer to the
		// caller is settled either way.
		s.log.Error("credsvc: a refused pause request could not be audited", "error", err)
	}
	s.refuse(w, status, typ, message)
}
