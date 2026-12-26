package credsvc

// The pause: the action the credentials service decides when every source a
// run's chain can reach is exhausted, the record it writes when the run tells it
// it has saved, and the grant that lets the resident orchestrator resume it
// later (docs/model-credentials-routing/contract-pause.md, plan task PR3).
//
// THREE THINGS LIVE HERE AND THEY ARE ONE DECISION READ THREE TIMES.
//
// The DECISION (pauseAction) is the service's and never the job's (R19): the
// job follows the action it is given and decides nothing about time itself. The
// three settings it is made with are the project's own (PR9's
// projectpolicy.Pause): a reset nearer than wait_in_job is waited out inside the
// job as it always has been (D3184), a reset beyond max_pause — or one whose
// pause would take the chain's total past it, or an installation with no
// resident orchestrator to resume it (D3186, D3187) — is a halt, and everything
// between is a pause whose resume instant is never nearer than min_pause (D3190
// as amended).
//
// The RECORD is written when the run posts /pause, which is the run's own word
// that it has saved its session, pushed its checkpoint and written pause.json:
// the service then writes what it decided — the resume instant it computed, the
// launcher and the pool of the run's own slip (R8) — under creds/pauses/, and
// the node the orchestrator reads under runstore.PauseNodeRoot (R19, D3189).
// The record is what a resume days later is granted from, and it is why the
// resume survives the service scaling to zero: nothing here is held in memory
// across the two calls that matter.
//
// The GRANT (slip.go's resume arm) is the one the resident orchestrator asks
// for, and it is granted from that record and never from the ask: the launcher
// recorded there is the resumed run's launcher (D3191), so a run that continues
// a person's paused run spends that person's tokens and draws on that person's
// pool, whoever the orchestrator is.
//
// WHAT A REFUSAL COSTS. A refused /pause writes no node and no record, and the
// run that posted it must not end `paused`: it ends as a credential-starved run
// does, naming the refusal (PR2's pauseNotTaken). A pause nothing would resume
// is the one failure this part of the contract exists to prevent, so every
// refusal here is answered with the run's own class of code and recorded’s
// exactly one audit line.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// PurposePause is the run's own report that it has saved what a resume needs
// (runstore.PausePath, R12). Its line is the run's, like every other call a job
// of this installation makes, and the act it records issues no credential: the
// answer is the service's own record of a pause, which is why the one line a
// refusal of it writes carries no credential and no tier (checked).
const PurposePause = "pause"

// pauseRecords is the store of the service's own pause records, as this file
// reads it. It is the slip store's own database (creds.RTDBStore is one), asked
// as an interface so that a deployment wired without one refuses a pause rather
// than writing half of it: a pause whose record is nowhere is a pause nothing
// can resume.
type pauseRecords interface {
	WritePause(ctx context.Context, slug, run string, p creds.Pause) error
	Pause(ctx context.Context, slug, run string) (creds.Pause, bool, error)
	Resume(ctx context.Context, slug, run, by string, now time.Time) error
}

// pauseStore is the deployment's own record store, or nil for a service that
// has none. A store that is not one is nil rather than an error for the
// recorder's reason: the routes that read it answer a refusal naming their own
// state.
func (s *Server) pauseStore() pauseRecords {
	p, _ := s.cfg.Slips.(pauseRecords)
	return p
}

// orchestratorInstalled is the verifier's answer to whether this installation
// runs a resident orchestrator at all (D3186): an installation whose roster of
// orchestrator accounts is empty has none, and a project served by such an
// installation never pauses.
//
// It is an optional reading and not a required one because the Verifier
// interface is C1's own file: a verifier that cannot answer is read as one whose
// installation may have an orchestrator, and what decides there is the project's
// own switch (OrchestratorOn), which is the half a person writes. A deployment
// that answers, answers with the roster its own configuration holds.
type orchestratorInstalled interface{ OrchestratorInstalled() bool }

func (s *Server) hasOrchestrator() bool {
	if o, ok := s.cfg.Auth.(orchestratorInstalled); ok {
		return o.OrchestratorInstalled()
	}
	return true
}

// pauseSettings is the decision's whole input besides the reset instant and the
// chain (PR9's block).
type pauseSettings struct {
	waitInJob time.Duration
	minPause  time.Duration
	maxPause  time.Duration
	// steps is the project's `pause.on_exhausted` list (OnExhaustedSteps): the
	// ordered steps the service takes when a credential is exhausted past the
	// in-job floor. This release serves the two terminal steps halt and pause,
	// so the first step decides; an absent or empty member reads as the
	// one-element [pause] every release has behaved as (D3853).
	steps []string
	// pauseOff is the project's `pause.mode: off` (PauseOff): a run whose
	// credential is exhausted beyond the in-job floor halts at once rather than
	// suspending, so no pause is recorded and nothing resumes it. No migration
	// step rewrites the switch into `on_exhausted: [halt]` yet —
	// migrateV12ToV13 is shape-free — so it is still the only thing that halts
	// such a project, and it may be dropped only when the step that rewrites it
	// lands in the same release as the reader that drops it. The in-job wait is
	// unchanged and still applies when this is true.
	pauseOff bool
	// resident is whether anything would resume a pause this service records:
	// an installation with no resident orchestrator suspends nothing (D3186).
	resident bool
}

// pauseSettingsOf reads the project's pause settings. An absent policy and an
// absent block are both the plan's defaults (projectpolicy's accessors answer
// them), and only a document that could not be READ is an error: the caller
// then answers the pre-pause behaviour rather than a guess at the operator's
// switch — a run held in its job for the reset it was told about is the
// behaviour of every release before this one.
func (s *Server) pauseSettingsOf(ctx context.Context) (pauseSettings, error) {
	shared, found, err := s.cfg.Policy.Shared(ctx)
	if err != nil {
		return pauseSettings{}, err
	}
	var p *projectpolicy.Pause
	resident := s.hasOrchestrator()
	if found && shared != nil {
		p = shared.Pause
		resident = resident && shared.OrchestratorOn()
	}
	return pauseSettings{
		waitInJob: p.WaitInJobDuration(),
		minPause:  p.MinPauseDuration(),
		maxPause:  p.MaxPauseDuration(),
		steps:     p.OnExhaustedSteps(),
		pauseOff:  p.PauseOff(),
		resident:  resident,
	}, nil
}

// pauseChain is what one run's pause is measured against: the chain it belongs
// to and how much of that chain's time has already been spent suspended.
//
// The credentials service cannot walk the runs bucket a chain lives in (it holds
// no reader of it), so it takes the chain forward the one way it can: a run
// whose slip names `resumes` — a run the orchestrator launched to continue a
// pause — inherits the chain and the paused time of the pause it continues. A
// run that continues none roots a chain of its own, which is its own run id
// (runstore.Chain's Root).
type pauseChain struct {
	root          string
	pausedSeconds int64
}

// chainOf reads what the chain of the calling run is: the record of the pause
// its own slip names, when it names one.
//
// An unreadable record is an error and not an empty chain: the difference is a
// chain whose paused time restarts with every follow-up, which is how a bound
// on a chain's total suspended time is evaded. The caller answers the pre-pause
// behaviour for it, as it does for an unreadable policy.
func (s *Server) chainOf(ctx context.Context, slug, run, resumes string) (pauseChain, error) {
	if resumes == "" {
		return pauseChain{root: run}, nil
	}
	store := s.pauseStore()
	if store == nil {
		return pauseChain{}, errors.New("this service holds no record of the pauses it decided")
	}
	prev, found, err := store.Pause(ctx, slug, resumes)
	if err != nil {
		return pauseChain{}, err
	}
	if !found {
		// The pause this run continues is not one this service wrote: the run
		// keeps a chain of its own rather than inheriting a stranger's bound.
		// It cannot be resumed for the same reason (no record, no grant), so
		// what this reads is a bound and not a permission.
		return pauseChain{root: run}, nil
	}
	return pauseChain{root: prev.Chain, pausedSeconds: prev.PausedSeconds}, nil
}

// pauseDecision is what the service decided about one exhausted answer: the
// action the run is told to take, and the instant a pause ends at.
type pauseDecision struct {
	action   runstore.PauseAction
	resumeAt time.Time
	chain    pauseChain
	// seconds is how long this pause lasts, which is the chain's paused time
	// this pause adds: the decision's own figure, and not recomputed later.
	seconds int64
}

// pauseAction decides between waiting, pausing and halting (D3184-D3190, R12,
// R19). reset is the instant the exhausted answer names — the earliest a
// credential of the chain's sources becomes usable again — and now is the
// service's clock.
//
// The order is the contract's and each step is a refusal to suspend:
//
//   - the reset is near, so the run waits for it inside its own job as it
//     always has (D3184). A wait needs nothing of this service, which is why it
//     is asked first and why an installation with no orchestrator still answers
//     it;
//   - the project's on-exhausted list starts with `halt`, or the project wrote
//     the retired `pause.mode: off` no step rewrites yet, so a reset beyond the
//     in-job floor is the halt at once, with no record and nothing to resume
//     (D3853, and the owner's answer of 2026-12-07 for the switch);
//   - the chain has no orchestrator to be resumed by, so a pause here would be
//     a chain nobody continues (D3186);
//   - the run's launcher is a service account, whose runs are never resumed: a
//     slip's owner is a launcher's verified numeric account id and a service
//     account has none (noGrantForTheOrchestrator), so a pause recorded for one
//     is a record the resume grant refuses — the stranding this part of the
//     contract exists to prevent, refused here rather than written there;
//   - the reset is further away than a chain may stay paused in total
//     (D3187);
//   - the pause this would record would take the chain's total past that bound
//     (D3190);
//   - otherwise it pauses, and no sooner than min_pause: a resume instant the
//     caller can compute is one a run may be resumed at, and one nearer than
//     the minimum would spin a chain against a state that has not moved (D3190
//     as amended).
func (s *Server) pauseAction(now, reset time.Time, d pauseChain, set pauseSettings, launcher routing.Principal) pauseDecision {
	away := reset.Sub(now)
	if away <= set.waitInJob {
		return pauseDecision{action: runstore.ActionWait, chain: d}
	}
	if set.pauseOff || firstStepHalts(set.steps) {
		// Pausing is off, or the list the project wrote ends the run: a reset
		// beyond the in-job floor is the halt, the project's own answer rather
		// than a pause nothing would continue. The wait above is unchanged, so a
		// nearer reset is still waited out.
		return pauseDecision{action: runstore.ActionHalt, chain: d}
	}
	if launcher.Kind == routing.PrincipalServiceAccount {
		// The launcher the run's own slip records decides this, and not the
		// job's: a service account's run has no owner a resumed run's slip
		// could be written with, so a pause of it would be a chain nothing
		// resumes (grantResume refuses exactly this record).
		return pauseDecision{action: runstore.ActionHalt, chain: d}
	}
	if !set.resident || away > set.maxPause {
		return pauseDecision{action: runstore.ActionHalt, chain: d}
	}
	length := away
	if length < set.minPause {
		length = set.minPause
	}
	if time.Duration(d.pausedSeconds)*time.Second+length > set.maxPause {
		return pauseDecision{action: runstore.ActionHalt, chain: d}
	}
	return pauseDecision{
		action:   runstore.ActionPause,
		resumeAt: now.Add(length),
		chain:    d,
		seconds:  int64(length / time.Second),
	}
}

// firstStepHalts reports whether the project's on-exhausted list ends the run
// rather than suspending it (D3853): the first terminal step decides, and the
// `continue:` steps before it are served by continueCredential, not here.
func firstStepHalts(steps []string) bool {
	for _, st := range steps {
		if !strings.HasPrefix(st, projectpolicy.PauseStepContinue) {
			return st == projectpolicy.PauseStepHalt
		}
	}
	return false
}

// RouteClassContinue is the route class a call served past a token's included
// usage is logged under (O1): billed to the account as extra usage, a figure
// Fugaro cannot vouch for, so no USD is recorded for it and the budget block is
// unchanged. The account's own extra-usage limit is the only cap.
const RouteClassContinue = runstore.RouteClassContinue

// continueCredential serves an exhausted selection from the list's leading
// `continue:<token>@<expiry>` step (T6): the candidate named, a subscription
// token of this call's own list, with an unexpired mark. It answers only where
// the wait is beyond the in-job floor, so a near reset is still waited out, and
// never a token this call has already sent to: that token's own 429 is the
// extra-usage limit, and the list's next step decides.
func (s *Server) continueCredential(ctx context.Context, sel *creds.Selector, id Identity, cl *call, cands []creds.Credential, sent map[string]bool, err error) (creds.Credential, bool) {
	var until *creds.ExhaustedUntil
	// A due probe runs first, and a lease-only wait has no usage limit to pass.
	if !errors.As(err, &until) || until.LeaseOnly || until.Probe || sel == nil {
		return creds.Credential{}, false
	}
	set, perr := s.pauseSettingsOf(ctx)
	if perr != nil || until.At.Sub(s.now()) <= set.waitInJob {
		return creds.Credential{}, false
	}
	for _, st := range projectpolicy.LeadingContinueSteps(set.steps) {
		token, expires, ok := projectpolicy.ContinueStep(st)
		if !ok || !s.now().Before(expires) || sent[token] {
			continue
		}
		for _, c := range cands {
			if c.Name == token && c.Tier == creds.TierA {
				// The token's own state decides, never the step alone: only an
				// exhausted mark with a free slot is served, and the lease is
				// taken so the tier's concurrency cap holds.
				if sel.ServeExhausted(ctx, creds.Run{Slug: id.Slug, ID: id.Run}, c) != nil {
					continue
				}
				s.log.Info("credsvc: a call is served past the included usage, billed to the account as extra usage",
					"repository", id.Slug, "run", id.Run, "stage", cl.stageName,
					"credential", token, "route_class", RouteClassContinue,
					"expires", expires.UTC().Format(time.RFC3339))
				return c, true
			}
		}
	}
	return creds.Credential{}, false
}

// pauseAsked is what the service last answered one run: the decision the run
// was told, and whether the run has since told the service it saved.
//
// It lives in memory, and it is the one half of this contract that does. The
// question it answers is a question about the CALL — did I last tell this run to
// pause, and has it already answered me — and a service that has restarted has
// no answer to it, which is the safe direction: a /pause it cannot place is
// refused, and a refused /pause ends the run as a credential-starved one rather
// than leaving a chain nothing records a resume for. What a resume reads is the
// record on disk, which does survive.
type pauseAsked struct {
	action   runstore.PauseAction
	resumeAt time.Time
	chain    pauseChain
	seconds  int64
	// why is the cause the run was suspended for (PauseMemberWhy), carried
	// from the answer into the node the service writes when the run reports it
	// has saved. It is display text and names a credential, never a value.
	why string
	// taken is the once-per-answer mark: the run's own /pause has been honoured
	// for this answer, and a second one is refused.
	taken bool
}

// pauseBook is the service's record of the answers it has given, keyed by the
// repository and the run.
type pauseBook struct {
	mu sync.Mutex
	by map[string]pauseAsked
}

func pauseKey(slug, run string) string { return slug + "\x00" + run }

func (b *pauseBook) put(slug, run string, a pauseAsked) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.by == nil {
		b.by = map[string]pauseAsked{}
	}
	b.by[pauseKey(slug, run)] = a
}

// take is the rule "only if it last answered that run pause, and once per
// answer": it answers the decision the run was told when the answer was a pause
// this run has not yet answered, and false for every other state.
func (b *pauseBook) take(slug, run string) (pauseAsked, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.by[pauseKey(slug, run)]
	if !ok || a.action != runstore.ActionPause || a.taken {
		return pauseAsked{}, false
	}
	a.taken = true
	b.by[pauseKey(slug, run)] = a
	return a, true
}

// forget drops a run's answer, which is what the run's outcome does: a run that
// has ended leaves nothing for a /pause to be honoured from.
func (b *pauseBook) forget(slug, run string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.by, pauseKey(slug, run))
}

// answerExhausted decides what an exhausted answer carries and records the
// decision, which is the whole of what the service tells a run to do: the
// action, and — for a pause — the instant the run will be resumed at.
//
// It is asked for a staged call only (the answer's own rule, C3's
// PauseMemberAction): a gateway of a release behind decodes the refusal
// strictly, so a member it does not know would halt a run this release means to
// pause. A caller that sent no stage is answered exactly as it was before this
// contract existed, actionless, and its run waits in its job.
//
// launcher is the run's own launcher, out of the slip the call presents and
// never out of the job (R8): a run a service account launched is halted rather
// than paused, because nothing could resume it.
//
// stage is the caller's validated stage name, and "" when it sent none. It is
// carried only into the decision's log line, so a pause can be traced to the
// stage that met it.
//
// why is the cause the answer will carry beside its action (pauseCause), and
// tried is every credential the selection considered with the reason each was
// dropped. Both reach the decision's own log line, which is the line an
// operator reads to see which account ran out and what else the chain tried.
func (s *Server) answerExhausted(ctx context.Context, slug, run, resumes string, launcher routing.Principal, stage, why string, tried []Tried, now, reset time.Time, leaseOnly bool) (runstore.PauseAction, time.Time) {
	set, err := s.pauseSettingsOf(ctx)
	if err != nil {
		// The settings could not be read, which is this service's own state:
		// the run is told to wait, which is what every release before this one
		// told it, and nothing is recorded. A pause decided on a settings read
		// that failed would be a resume instant nobody could stand behind.
		s.log.Error("credsvc: the pause settings could not be read", "repository", slug, "run", run, "error", err)
		return "", time.Time{}
	}
	d, err := s.chainOf(ctx, slug, run, resumes)
	if err != nil {
		s.log.Error("credsvc: the chain of a paused run could not be read", "repository", slug, "run", run, "error", err)
		return "", time.Time{}
	}
	// A wait only other runs' leases cause, no longer than a lease lasts, is
	// waited out in the job whatever wait_in_job says: once per run and stage,
	// so a holder that keeps renewing cannot hold the run for ever.
	var dec pauseDecision
	if leaseOnly && reset.Sub(now) <= creds.DefaultLeaseTTL && s.leaseWaits.first(slug, run, stage) {
		dec = pauseDecision{action: runstore.ActionWait, chain: d}
	} else {
		dec = s.pauseAction(now, reset, d, set, launcher)
	}
	// The decision's own line (the owner's ruling of 2026-12-04): every input
	// that chose it, and the action it chose, so a run that was suspended,
	// waited or halted can be read back afterwards. resume_at is the pause's
	// instant and "-" for a wait or a halt, which record none.
	resumeAt := "-"
	if dec.action == runstore.ActionPause {
		resumeAt = dec.resumeAt.UTC().Format(time.RFC3339)
	}
	s.log.Info(decisionLine(slug, run, stage, dec.action, reset, tried),
		"repository", slug,
		"run", run,
		"action", string(dec.action),
		"reset_at", reset.UTC().Format(time.RFC3339),
		"resume_at", resumeAt,
		"wait_in_job", set.waitInJob.String(),
		"min_pause", set.minPause.String(),
		"max_pause", set.maxPause.String(),
		"stage", stage,
		// resumable is whether the stage the pause was decided in is one a
		// resumed run can enter (config.IsResumableStage). A pause in a stage no
		// resume can pick up is a record nothing acts on, which is the failure
		// this part of the contract exists to prevent, so the line says which of
		// the two it decided: the runner refuses such a pause at the writer, and
		// this is the same fact read at the decision.
		"resumable", config.IsResumableStage(stage),
		"resident", set.resident,
		// tried is every credential the selection considered with the reason
		// each was dropped, and it is the field an operator reads to see WHICH
		// account was exhausted and what else the chain tried. Names and
		// classes, never a value.
		"tried", triedLine(tried),
		// why is the cause the answer carries beside the action; it names the
		// credential that ran out, the instant it is usable again and what was
		// tried, and it is never empty on this path.
		"why", whyOrDash(why),
	)
	if dec.action != runstore.ActionPause {
		// A wait and a halt are the run's answer and nothing of this service's:
		// nothing is recorded, because nothing would resume them.
		return dec.action, time.Time{}
	}
	s.pauses.put(slug, run, pauseAsked{
		action:   dec.action,
		resumeAt: dec.resumeAt,
		chain:    dec.chain,
		seconds:  dec.seconds,
		why:      why,
	})
	return dec.action, dec.resumeAt
}

// pauseRoute is the run's own report that it has saved (runstore.PausePath,
// R12). It is a route of the run and not of a launcher: it goes through the
// shared parse, so the two identities have been verified, the repository has
// been fixed, the stop switches have been read and the run's slip has been
// verified — the slip is the whole of what the service records about the run's
// grant.
//
// The call carries no member: everything about the pause (the launcher, the
// pool, the resume instant) is the service's own record of the run's grant (R8).
func (s *Server) pauseRoute(ctx context.Context, w http.ResponseWriter, r *http.Request, id Identity) {
	if r.ContentLength > 0 {
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusRequestRefused, ErrorRequestRefused,
			"this route takes no body: a pause is the run's own report that it has saved, and everything the service records about it is its own")
		return
	}
	b, ok := callSlipOf(ctx)
	if !ok || b.slip == nil {
		// A run with no slip has no grant for this service to record a pause
		// from, and the launcher, the pool and the resume instant are exactly
		// what it would have to invent (R8). A pause from one is refused, so
		// the run ends as a credential-starved one rather than leaving a chain
		// nothing could resume.
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusRequestRefused, ErrorRequestRefused,
			"this run holds no grant of this service's, and the launcher and the pool a pause is recorded with are read from the run's own slip")
		return
	}
	if b.slip.Slug != id.Slug || b.slip.Run != id.Run {
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusUnverified, ErrorUnverifiedRunIdentity,
			"the grant this call presents is not the calling run's own")
		return
	}
	if !b.slip.Launcher.Valid() {
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusRequestRefused, ErrorRequestRefused,
			"the run's grant names no launcher, and a pause is recorded with the launcher whose pool a resume draws on")
		return
	}
	store := s.pauseStore()
	if store == nil || s.cfg.DB == nil {
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusUnavailable, ErrorStateUnavailable,
			"this service holds no record of the pauses it decided")
		return
	}
	asked, ok := s.pauses.take(id.Slug, id.Run)
	requested := false
	if !ok {
		// No answer of this service's decided a pause for this run. The other
		// way one exists is the launcher's own request (pauseRequest): the
		// launcher left it through the credentials service's own route, which is
		// the only place an instant the job cannot choose can come from, and this
		// is where it is honoured — against the slip this call presents, which is
		// the launcher the service verified for THIS run and never the job's word
		// about who launched it (R7, R8).
		var found bool
		req, found, err := s.pauseRequestOf(ctx, id.Slug, id.Run)
		switch {
		case err != nil:
			s.log.Error("credsvc: the pause request of a run could not be read", "repository", id.Slug, "run", id.Run, "error", err)
			s.refuseCall(ctx, w, id, PurposePause, "", "", StatusUnavailable, ErrorStateUnavailable, "the pause of this run could not be read")
			return
		case !found:
			// The two halves of the rule, and they are one refusal: a run this
			// service has not just answered `pause` and whose launcher asked for
			// none is a run nothing decided a resume instant for, and one that
			// has already reported its pause has nothing left to record
			// (contract-pause, "the service honours it only for a run it last
			// answered pause, and once per answer").
			s.refuseCall(ctx, w, id, PurposePause, "", "", StatusRequestRefused, ErrorRequestRefused,
				"this service did not just answer that this run should pause, and no launcher asked for a pause of it, so a pause here is one nothing would resume")
			return
		case req.Launcher != b.slip.Launcher:
			// The request is not this run's own launcher's (D3197's rule, read at
			// the one place a run's verified launcher is in hand). A pause is
			// written with the launcher whose pool a resume draws on, and a
			// request from another principal is a pause of somebody else's run:
			// the run ends as a credential-starved one, and the line says the
			// request was not its launcher's.
			s.log.Error("credsvc: a pause request was not the run's own launcher's",
				"repository", id.Slug, "run", id.Run, "caller", req.Launcher.ID)
			s.refuseCall(ctx, w, id, PurposePause, "", "", StatusRequestRefused, ErrorRequestRefused,
				"the pause asked for this run was asked for by another launcher, and a pause is resumed as the launcher whose run it is")
			return
		}
		d, err := s.chainOf(ctx, id.Slug, id.Run, b.slip.Resumes)
		if err != nil {
			s.log.Error("credsvc: the chain of a requested pause could not be read", "repository", id.Slug, "run", id.Run, "error", err)
			s.refuseCall(ctx, w, id, PurposePause, "", "", StatusUnavailable, ErrorStateUnavailable, "the pause of this run could not be read")
			return
		}
		// The instant is the launcher's own figure, read out of the service's own
		// record of its request and never out of this call (R8, D3189), and the
		// span it adds to the chain is the distance to it: what the chain's total
		// suspended time grows by is the time this run really stays suspended.
		at := time.UnixMilli(req.ResumeAt)
		seconds := int64(at.Sub(s.now()) / time.Second)
		if seconds < 0 {
			// A launcher that asked for an instant that has since passed asked
			// for a pause that is over as soon as it is written; the record
			// charges the chain nothing, and the instant stands as asked.
			seconds = 0
		}
		asked = pauseAsked{
			action:   runstore.ActionPause,
			resumeAt: at,
			chain:    d,
			seconds:  seconds,
			// No cause: nothing was refused and no credential ran out, so the
			// member an exhausted answer fills with the credential's name stays
			// empty and the node says why the pause exists in its own field
			// (Reason below).
		}
		requested = true
	}
	rec := creds.Pause{
		Launcher:      b.slip.Launcher,
		Pool:          b.slip.NamedPool,
		ResolvedPool:  b.slip.ResolvedPool,
		ResumeAt:      asked.resumeAt.UnixMilli(),
		Chain:         asked.chain.root,
		PausedSeconds: asked.chain.pausedSeconds + asked.seconds,
		Why:           asked.why,
	}
	node := runstore.PauseNode{
		Launcher:      rec.Launcher.ID,
		Pool:          rec.Pool,
		ResumeAt:      rec.ResumeAt,
		Chain:         rec.Chain,
		PausedSeconds: runstore.Amount(rec.PausedSeconds),
		// The cause the answer carried (PauseMemberWhy): the node is the one
		// place a view reads a pause from, so a run that says why it was
		// suspended says it here too, and a reader of a node that carries none
		// prints nothing rather than inventing one.
		Why: asked.why,
		// Why the pause exists at all, for the one pause no credential decided
		// (PauseMemberReason): a view draws it as the launcher's own, distinct
		// from the refusals beside it. Absent on every other pause.
		Reason: reasonOf(requested),
	}
	raw, err := node.Bytes()
	if err != nil {
		s.log.Error("credsvc: the paused node of a run could not be built", "repository", id.Slug, "run", id.Run, "error", err)
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusUnavailable, ErrorStateUnavailable, "the pause could not be recorded")
		return
	}
	if err := store.WritePause(ctx, id.Slug, id.Run, rec); err != nil {
		// A record already written for this run is the once that matters most:
		// a second one would be a second resume instant for one pause.
		s.log.Error("credsvc: the pause of a run could not be recorded", "repository", id.Slug, "run", id.Run, "error", err)
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusRequestRefused, ErrorRequestRefused,
			"this run has already paused, and a pause is resumed once")
		return
	}
	if err := s.cfg.DB.Patch(ctx, "", map[string]any{runstore.PauseNodePath(id.Slug, id.Run): json.RawMessage(raw)}); err != nil {
		// The node is written LAST and it is the gate: the orchestrator resumes
		// nothing without one, and so does the resume grant (identity_orchestrated
		// reads it). A failure here therefore leaves a record nothing acts on,
		// which is the safe direction of the two.
		s.log.Error("credsvc: the paused node of a run could not be written", "repository", id.Slug, "run", id.Run, "error", err)
		s.refuseCall(ctx, w, id, PurposePause, "", "", StatusUnavailable, ErrorStateUnavailable, "the pause could not be recorded")
		return
	}
	s.log.Info("credsvc: a run reported that it had paused", "repository", id.Slug, "run", id.Run,
		"launcher", rec.Launcher.ID, "chain", rec.Chain, "paused_seconds", rec.PausedSeconds,
		"resume_at", asked.resumeAt.UTC().Format(time.RFC3339), "why", whyOrDash(asked.why),
		// requested is whether this pause is the launcher's own ask rather than a
		// refusal's, which is the one fact a reading of the node tells from the
		// two and an operator greps here.
		"requested", requested)
	if requested {
		// The request has been answered: the pause it asked for is recorded and
		// its node is the gate the orchestrator reads from here on, so what a
		// second /pause would be honoured from is the record itself (a store that
		// already holds one refuses the write above). Dropping it is what keeps a
		// run that resumed and paused again from meeting a stale request, and a
		// request that could not be dropped is one line and not a refusal: the
		// pause stands either way, and a lingering request is inert for a run id
		// nothing launches twice.
		if err := s.endPauseRequest(ctx, id.Slug, id.Run); err != nil {
			s.log.Error("credsvc: the pause request of a run could not be dropped", "repository", id.Slug, "run", id.Run, "error", err)
		}
	}
	s.releaseOwnLease(ctx, creds.Run{Slug: id.Slug, ID: id.Run})
	w.WriteHeader(http.StatusOK)
}

// reasonOf names why the pause the service is recording exists, for the one
// pause no credential decision made: the launcher's own request
// (runstore.PauseReasonRequested). Every other pause carries none, which is what
// keeps a refusal's pause and a request's apart in every view that reads a node.
func reasonOf(requested bool) string {
	if requested {
		return runstore.PauseReasonRequested
	}
	return ""
}

// pauseRequestBook is the reading half of the launcher's pause requests, which
// the run's own /pause makes of the store. It is a face of its own beside
// pauseRequests, the cancel's shape: a deployment wired without one has no
// request for any run and its /pause is answered exactly as it was before the
// launcher's way of asking existed.
type pauseRequestBook interface {
	PauseRequest(ctx context.Context, slug, run string) (creds.PauseRequest, bool, error)
	EndPauseRequest(ctx context.Context, slug, run string) error
}

// pauseRequestOf reads a run's pending launcher pause request, or reports that
// there is none (found false, err nil).
func (s *Server) pauseRequestOf(ctx context.Context, slug, run string) (creds.PauseRequest, bool, error) {
	b, ok := s.cfg.Slips.(pauseRequestBook)
	if !ok {
		return creds.PauseRequest{}, false, nil
	}
	return b.PauseRequest(ctx, slug, run)
}

// endPauseRequest drops the request a run's pause was honoured from, and does
// nothing where the deployment holds no book: a request that was never readable
// is one there is nothing to drop.
func (s *Server) endPauseRequest(ctx context.Context, slug, run string) error {
	b, ok := s.cfg.Slips.(pauseRequestBook)
	if !ok {
		return nil
	}
	return b.EndPauseRequest(ctx, slug, run)
}

// decisionLineMax bounds the pause decision's message. The line is one sentence
// a person reads in a log viewer, and the tried list is the only part that can
// grow with the project's bundle, so a long one is cut rather than allowed to
// push the sentence past a screen.
const decisionLineMax = 200

// decisionLine is the one Info line a pause decision writes, as one sentence:
// the run it was decided for, the stage that met it, the instant every source
// is usable again, and every credential the selection tried with the class it
// was dropped for. Those are the facts an operator could not read from the
// pause alone (the pauses of 2026-12-08, adb9/d00a/6d17/28a9), and the same
// facts are on the record's own fields beside it. Names and classes, never a
// value.
func decisionLine(slug, run, stage string, action runstore.PauseAction, reset time.Time, tried []Tried) string {
	head := fmt.Sprintf("credsvc: a pause was decided for %s run %s at stage %s: reset %s, action %s",
		slug, run, stage, reset.UTC().Format(time.RFC3339), action)
	names := triedLine(tried)
	if names == "" {
		return head
	}
	room := decisionLineMax - len(head) - len("; tried ")
	if room <= 0 {
		return head
	}
	if len(names) > room {
		names = strings.ToValidUTF8(names[:room], "")
	}
	return head + "; tried " + names
}

// whyOrDash renders a why for a log line: the cause, or "-" when the answer
// carried none, so a line about a decision always says whether a cause was
// recorded rather than leaving the field out.
func whyOrDash(why string) string {
	if why == "" {
		return "-"
	}
	return why
}

// resumeRequest is the part of a grant's ask this file reads: a grant that
// names `resumes` continues the pause of the run it names, and one that names
// none is a launcher's ordinary grant for a new run.
func resumeValid(run string) bool {
	return run != "" && task.ValidRunID(run)
}

// grantResume grants the slip of a run that continues a pause (D3185, D3189,
// D3191), and it is the whole of what "only the orchestrator's class may resume"
// means at this route.
//
// EVERYTHING IS READ FROM THE SERVICE'S OWN RECORD (R8). The launcher the
// resumed run spends tokens as, the pool its launch named, the chain it belongs
// to and the instant it may start at are the record of the pause it names —
// never the ask, and never the paused run's own job, whose agent could name
// another person there and spend their tokens (F37). What the ask decides is
// which run this slip is for, which job account it will call as, and what it may
// be served — the launcher builds those from the paused run's task, which is the
// same task the paused run's own launch recorded.
//
// The record is the only authorization input: a pause this service did not write
// has no record, and a resume of one is refused rather than granted on the
// record the paused run's own container left in its bucket, which is a hostile
// agent's (R23, F52).
func (s *Server) grantResume(ctx context.Context, w http.ResponseWriter, caller grantCaller, req SlipGrantRequest) {
	refuse := func(status int, typ, message string) {
		s.refuseGrant(ctx, w, caller.Account, status, typ, message)
	}
	if caller.Sub != "" {
		// A person's or a roster service account's grant is an ordinary
		// launch's and never a resume's: a resume is the resident orchestrator's
		// act (D3186, R13), and a launcher that names `resumes` is asking this
		// service to continue a chain on another person's tokens.
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			"only the resident orchestrator's class may take a run's grant with `resumes`, and this caller's class is admitted the grant of a new run alone")
		return
	}
	s.resumeGrant(ctx, w, pauseResumeAsk{caller: caller, req: req}, refuse)
}

// pauseResumeCancelled refuses a pause its launcher cancelled (D3197), whether
// the cancel came before the grant's read or won at its write.
const pauseResumeCancelled = "the pause this grant continues was cancelled by its launcher, so nothing resumes it"

// pauseResumePoolGone refuses the second grant of a pause whose pool went after
// the first.
const pauseResumePoolGone = "the pool of its pause is gone or empty; restore it, or end the pause with fugaro cancel"

// pauseResumeNamedTwice refuses the orchestrator's first grant of a run another
// pause also names.
const pauseResumeNamedTwice = "another pause names this run too, so its ticket may be gone; ask for both again"

// pauseResumeAsk is one ask to continue a pause: the caller the service verified, the
// grant it names, and — for the launcher-class route and for it alone — the
// principal the pause must have been recorded for.
//
// The launcher field is nil for the orchestrator's ask, whose authority is its
// class and the record itself, and set for the manual route's (`fugaro resume`),
// whose whole authority is that the caller is the pause's own launcher (D3197's
// mirror, D3186 revisited). Every other rule below is one rule for both, so the
// two ways a pause is resumed cannot come apart.
type pauseResumeAsk struct {
	caller   grantCaller
	req      SlipGrantRequest
	launcher *routing.Principal
}

// resumeGrant is the whole of what resuming a pause is, whichever caller asked:
// the pause's own rules, the once-only mark, and the resumed run's slip. The
// refuse callback is the asking route's own, because the audit line and the
// message a caller reads belong to the route it knocked on and to nothing else.
func (s *Server) resumeGrant(ctx context.Context, w http.ResponseWriter, ask pauseResumeAsk, refuse func(status int, typ, message string)) {
	req := ask.req
	if !resumeValid(req.Resumes) || req.Resumes == req.Run {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			"the grant names no run id it continues, and a resumed run continues the pause of another run")
		return
	}
	store := s.pauseStore()
	if store == nil {
		refuse(StatusUnavailable, ErrorStateUnavailable,
			"this service holds no record of the pauses it decided")
		return
	}
	now := s.now()
	rec, found, err := store.Pause(ctx, req.Slug, req.Resumes)
	switch {
	case err != nil:
		s.log.Error("credsvc: the pause of a resumed run could not be read", "repository", req.Slug, "run", req.Resumes, "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, "the pause this grant continues could not be read")
		return
	case !found:
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			"this service recorded no pause of that run, so there is nothing for this grant to continue")
		return
	case ask.launcher != nil && rec.Launcher != *ask.launcher:
		// The manual route's own check (D3197's mirror): the launcher asks this
		// service to resume a pause it took, and only that launcher may. It is
		// asked BEFORE the pause's own rules so that a caller who is not the
		// launcher is told that, and not the state of another person's chain.
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+pauseResumeNotTheirs)
		return
	case rec.Cancelled:
		// The launcher's own cancel (D3197): a pause that was cancelled is
		// never resumed.
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			pauseResumeCancelled)
		return
	case now.UnixMilli() < rec.ResumeAt:
		// The instant is the service's own and the answer names it, so a caller
		// that asked early knows when to ask again (fugaro resume).
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			"the pause this grant continues is not due yet, and the instant it is due at is this service's own")
		return
	case rec.ResumedBy != "" && rec.ResumedBy != req.Run:
		// The mark of use, read before the slip is asked for: the loser of the
		// race is answered with its own status, because it is the one refusal of
		// this route a caller acts on differently (StatusPauseAlreadyResumed).
		// The run that holds the mark passes: its start may have failed after the
		// grant, and it is granted again under every rule below (D5180).
		refuse(StatusPauseAlreadyResumed, ErrorRequestRefused, requestRefused+
			"the pause this grant continues has already been resumed, and a pause is resumed once")
		return
	case rec.Launcher.Kind == routing.PrincipalServiceAccount:
		// A slip's owner is the launcher's verified numeric account id, and a
		// service account has none (noGrantForTheOrchestrator). A resumed run's
		// slip would be one every call of it fails to audit, which is a run that
		// dies at its first model call: refused here rather than granted into a
		// record nothing can serve.
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+
			"the pause this grant continues was taken by a service account's run, and a resumed run's grant records the launcher it serves as a launcher's own account id")
		return
	}
	// The run the resumed run spends tokens as is the paused run's launcher
	// (D3191), which is also the only owner a per-user credential of this grant
	// can belong to: a name of another account's is refused here exactly as it is
	// on an ordinary grant (R7).
	if err := checkGrantedNames(req.Credentials, rec.Launcher.ID); err != nil {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	// The pool the resumed run's credentials are decided from is the one the
	// PAUSED run's launcher resolves for this project, out of the pool its own
	// launch named (PL6, D3191): the orchestrator's designation decides nothing.
	named := rec.Pool
	if named == "" {
		named = rec.ResolvedPool
	}
	pool, found, err := designatedPool(ctx, rec.Launcher, named)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable,
			"the pool a resumed run draws on could not be resolved")
		return
	}
	if rec.ResumedBy == req.Run && named != "" && !found {
		// A held pause no longer counts as a user of its pool, so the pool can be
		// gone by the time its run asks again (F24).
		refuse(StatusRequestRefused, ErrorNoPool, pauseResumePoolGone)
		return
	}
	// The mark of use is taken BEFORE the slip is written, so that two asks in
	// one instant cannot both be granted: the loser is refused by the record it
	// read again under the compare-and-set, and the winner's mark is what
	// carries the chain forward. It is also what makes the manual route and the
	// orchestrator's tick mutually exclusive — a second ask for another run,
	// whoever makes it, is refused here, and one for the run that holds the mark
	// writes nothing.
	if err := store.Resume(ctx, req.Slug, req.Resumes, req.Run, now); err != nil {
		s.log.Error("credsvc: the pause of a resumed run could not be marked resumed", "repository", req.Slug, "run", req.Resumes, "error", err)
		if pauseRefusalIsAsk(err) {
			// Two asks in one instant, and this one lost: the same answer the
			// read above gives the loser of a slower race, so the daemon's pass
			// reads both as the pause being on its way already.
			status, message := StatusRequestRefused, "the pause this grant continues was taken by another ask in this instant"
			switch {
			case errors.Is(err, creds.ErrPauseResumed):
				status = StatusPauseAlreadyResumed
			case errors.Is(err, creds.ErrPauseCancelled):
				message = pauseResumeCancelled
			}
			refuse(status, ErrorRequestRefused, requestRefused+message)
			return
		}
		refuse(StatusUnavailable, ErrorStateUnavailable,
			"the pause this grant continues could not be marked resumed")
		return
	}
	// The orchestrator may have taken the run's ticket before this first grant,
	// and until the mark above a cancel of another pause that names the run could
	// withdraw it (withdrawResumer). The next try takes a new ticket, which that
	// cancel leaves alone, and passes here because the run holds its pause.
	if cancels := s.pauseCancelStore(); cancels != nil && ask.launcher == nil && rec.ResumedBy == "" {
		twice, err := cancels.OtherPauseHeldBy(ctx, req.Slug, req.Resumes, req.Run)
		if err != nil {
			s.log.Error("credsvc: the pauses that name a resumed run could not be read", "repository", req.Slug, "run", req.Run, "error", err)
			refuse(StatusUnavailable, ErrorStateUnavailable, "the pauses that name this run could not be read")
			return
		}
		if twice {
			s.log.Warn("credsvc: a resumed run is named by two pauses", "repository", req.Slug, "run", req.Run, "resumes", req.Resumes)
			refuse(StatusUnavailable, ErrorStateUnavailable, pauseResumeNamedTwice)
			return
		}
	}
	id, err := newSlipID()
	if err != nil {
		s.log.Error("credsvc: a slip id could not be drawn", "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, "no slip could be written for this call")
		return
	}
	runtime := clampRuntime(req.MaxRuntimeSeconds)
	sl := creds.Slip{
		ID:              id,
		Owner:           rec.Launcher.ID,
		Launcher:        rec.Launcher,
		Slug:            req.Slug,
		Run:             req.Run,
		ExpectedAccount: req.Account,
		Allowed:         append([]string(nil), req.Credentials...),
		Pool:            pool.Pool,
		Resumes:         req.Resumes,
		SlipChain: creds.SlipChain{
			Sources:      append([]creds.GrantSource(nil), req.Sources...),
			NamedPool:    rec.Pool,
			ResolvedPool: rec.ResolvedPool,
		},
		MaxRuntime: runtime,
	}
	if err := s.cfg.Slips.Create(ctx, sl); err != nil {
		s.log.Error("credsvc: a resumed run's slip could not be written", "slip", id, "run", req.Run, "repository", req.Slug, "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, "no slip could be written for this call")
		return
	}
	s.log.Info("credsvc: a resumed run was granted", "slip", id, "run", req.Run, "resumes", req.Resumes,
		"repository", req.Slug, "launcher", rec.Launcher.ID, "pool", pool.Pool, "named_pool", rec.Pool)
	body, err := json.Marshal(SlipGrantResponse{Slip: id, MaxRuntimeSeconds: int64(runtime.Seconds())})
	if err != nil {
		s.log.Error("credsvc: the grant's answer could not be built", "error", err)
		refuse(StatusUnavailable, ErrorStateUnavailable, "the grant's answer could not be built")
		return
	}
	writeSlipAnswer(w, body)
}

// pauseRefusalIsAsk reports whether a refusal of the resume mark is the ASK's
// rather than this service's state, which is the difference between a launcher
// that asked twice and a store that could not be written. Each sentinel is the
// record's own answer about the ask or about the ask's caller.
func pauseRefusalIsAsk(err error) bool {
	return errors.Is(err, creds.ErrNoPause) || errors.Is(err, creds.ErrPauseResumed) ||
		errors.Is(err, creds.ErrPauseCancelled) || errors.Is(err, creds.ErrPauseEarly)
}
