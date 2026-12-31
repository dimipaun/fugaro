package credsvc

// The manual resume route (contract-pause "Resuming"; the mirror of the cancel
// route, D3197).
//
// A pause is resumed by the resident orchestrator at its resume instant, and
// that is the only resumer D3186 names. On 2026-12-06 fifteen pauses stood for
// hours because the orchestrator was down: no person and no coding agent could
// resume one, and `fugaro run --pr` continues the branch without the saved
// session and leaves the pause node standing. This route is the launcher's own
// way out — the exact mirror of its cancel.
//
// The caller is verified as the launcher class the cancel route verifies (a
// person's own Google ID token, a roster service account's, or the resident
// orchestrator's own), and the principal it presents is held to the launcher the
// SERVICE ITSELF recorded for that run's pause (R8). The rules the resume then
// applies are `resumeGrant`'s and not a second copy of them: the node is one the
// service wrote, the run really ended `paused`, `resume_at` has passed, the node
// is not cancelled, and a pause is resumed by one run. The resumed run is the same
// chain and the same repository, drawing on the original launcher's pool (D3191),
// and the record the slip is written from is the pause's own.
//
// THE ORCHESTRATOR'S TICK AND THE MANUAL RESUME NEVER BOTH WIN. The mark of use
// is taken under the record's own compare-and-set before the slip is written, so
// whichever asks second is refused by the record — and the orchestrator's pass
// treats that refusal as the run it is about to start, not as an error: what the
// pass reads first is whether a run already names this pause under `resumes`
// (orchestrator/duePauses), and a pause a person resumed by hand is skipped
// exactly as one the pass resumed itself.
//
// The route is the LAUNCHER class's, like the cancel and the grant: the resumed
// run is a new one, and the caller holds no run identity for it — it presents its
// own Google ID token rather than a run's — so it is answered ahead of the shared
// parse (launcherCaller).

import (
	"context"
	"net/http"

	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/routing"
)

// PurposePauseResume is a launcher's own resume of its run's pause, over the
// route of this file. It is a purpose of its own and not the grant's, for the
// reason the purpose set exists: an operator greps it, and a manual resume is not
// an ordinary grant a launcher asked for.
//
// Its line names the verified caller, the run of the PAUSED run the resume
// continues and the repository, and NO job and NO credential — the act is a
// launcher's own statement about a run it launched, made with no run identity at
// all. It is the shape the caller-without-job rule admits
// (callerWithoutJobPurpose), and a successful resume writes no audit line of its
// own: the slip's own creation is the grant route's ordinary success, recorded by
// the service's log line and by the slip route's line, not by an OK event whose
// rule wants a credential this act never names.
const PurposePauseResume = "pause_resume"

// PauseResumePath is the route a paused run's launcher resumes its pause
// through: one POST whose body is a grant's own ask with `resumes` naming the
// paused run, answered with the resumed run's slip (SlipGrantResponse).
//
// The body is SlipGrantRequest rather than a shape of its own because the act
// produces exactly a grant: the resumed run needs a slip to draw its chain's
// credentials on, and the fields a launch already builds for a slip — the new
// run, the account it will call as, the credentials it may ask for, the runtime
// and the launch's named pool — are the fields this route decides from.
const PauseResumePath = "/v1/pause/resume"

// pauseResumeNotTheirs is the one refusal this route has that the orchestrator's
// does not: the caller's principal is not the launcher the pause was recorded
// for. It names whose act this is and never who the launcher is, which is what
// keeps one person's address out of another's terminal (the package's no-echo
// rule).
const (
	pauseResumeNotTheirs = "the pause of that run was recorded for another launcher, and only the launcher whose run paused may resume its pause"
	// pauseResumeNoRunIdentity is the cancel route's own sentence: a resume is
	// the launcher's own act about a run it launched, made with no run identity
	// at all, and a caller presenting one knocked on the wrong route.
	pauseResumeNoRunIdentity = "this route takes no run identity: a resume is the launcher's own act, and a caller presenting one is a call of a shape it does not have"
)

// pauseResume is the route's handler: verify the launcher, read the ask, and
// resume the pause it names.
//
// The ask is the grant reader's own (readGrantRequest), and the one member this
// route adds to it is `resumes`: an ask that names none is not a resume at all
// and is refused before anything of the installation is read.
func (s *Server) pauseResume(ctx context.Context, w http.ResponseWriter, r *http.Request) {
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
		s.refusePauseResume(ctx, w, caller.Account, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+pauseResumeNoRunIdentity)
		return
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		s.refusePauseResume(ctx, w, caller.Account, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	req, err := readGrantRequest(cl.body)
	if err != nil {
		s.refusePauseResume(ctx, w, caller.Account, "", "", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	// The run and the repository an audit line may carry are set together or not
	// at all (audit.go), so an ask naming no readable run id leaves the line with
	// neither — the shape the cancel route's own unreadable-body refusal has. The
	// repository is known by then, and it is deliberately dropped: the read
	// mint's repository-and-no-run line is the one line of that shape, and this
	// route is not it.
	lineRun, lineRepo := req.Resumes, req.Slug
	if !resumeValid(lineRun) {
		lineRun, lineRepo = "", ""
	}
	refuse := func(status int, typ, message string) {
		s.refusePauseResume(ctx, w, caller.Account, lineRun, lineRepo, status, typ, message)
	}
	if !resumeValid(req.Resumes) {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			"this route resumes a pause, and the ask names none: name the paused run with `resumes`")
		return
	}
	// The stop switches, read HERE because this route is answered ahead of the
	// shared parse, the cancel route's own rule: an operator who stopped the
	// service stopped what it decides, and starting a run is a decision.
	on, which, err := s.cfg.Kills.Stop(ctx, req.Slug)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the operator's stop switches could not be read")
		return
	}
	if on {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	// The resume is not named here, as on the grant route.
	held, err := s.launchHeld(ctx, req.Slug, "", "")
	if err != nil {
		s.log.Error("credsvc: the holds could not be read for a pause resume", "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, holdUnread)
		return
	}
	if held {
		refuse(StatusUnavailable, identitywire.LaunchHeld, identitywire.LaunchHeldMessage)
		return
	}
	// The class decides the authority. A caller that presents the resident
	// orchestrator's own identity (an ask whose Sub is empty opens this route for
	// the daemon's own resume) is judged by its class and the record alone, as
	// the grant route judges it; every other caller must be the pause's own
	// launcher, and `resumeGrant` is handed the principal to hold the record to.
	var launcher *routing.Principal
	if caller.Sub != "" {
		p := caller.Principal
		launcher = &p
	}
	s.resumeGrant(ctx, w, pauseResumeAsk{caller: caller, req: req, launcher: launcher}, refuse)
}

// refusePauseResume writes the route's one line for a refusal: the verified
// caller, the pause's own run and repository when they are known, the purpose
// and the status — and no credential and no job, which is the shape this
// purpose's line has (PurposePauseResume).
func (s *Server) refusePauseResume(ctx context.Context, w http.ResponseWriter, caller, run, repository string, status int, typ, message string) {
	auditStatus, reason := holdAudit(typ)
	if err := s.audit.Write(ctx, AuditEvent{
		Caller: caller, Run: run, Repository: repository, Purpose: PurposePauseResume, Status: auditStatus, Reason: reason,
	}); err != nil {
		// The service's own log line is where an operator reads a line it could
		// not record, for the reason refuseGrant gives: the answer to the caller
		// is settled either way.
		s.log.Error("credsvc: a refused pause resume could not be audited", "error", err)
	}
	s.refuse(w, status, typ, message)
}
