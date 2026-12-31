package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// This file is C1.17's share of the credentials cascade (docs/credentials-
// service, D138): the runner's half of a wait. The service answers a typed
// `exhausted_until` while a stage runs (C1.10, C1.11); stage ends that stage
// — it did not fail — waits for the reset the answer names inside the job's
// own timeout, and runs the stage again on the session it had started, with
// --resume. The wait-or-switch decision itself, the threshold and the
// `oauth-only` policy that ignores it (D152) belong to the service, which is
// where the credentials' state is: what reaches this file is already that
// decision, and the runner never writes a mark of its own (D136).

// credsWait is how the wait sleeps: the run's context, and the delay the
// service named. It is a var so a test can replace it — a real wait is
// minutes or hours long, and no test may take that long (export_test.go's
// SetCredsWait).
var credsWait = func(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// exhaustedError ends the stage that was running when the credential service
// answered its typed `exhausted_until` (C1.10). It is not a failure: stage
// carries out the action the answer names, which is the wait for Until and
// the resume of the stage's session (D3184).
type exhaustedError struct {
	// Until is the earliest reset the service found, in UTC.
	Until time.Time
	// Action is the action the service decided for this run (C3, R19): one of
	// runstore's three, and empty from a service of a release behind, which
	// the run waits out as it always has.
	Action runstore.PauseAction
	// ResumeAt is the instant the service will resume the run at, carried
	// with a pause and zero for the other two actions. The job reads it and
	// never chooses it (R8).
	ResumeAt time.Time
	// Why is the cause the service named for the suspension, one short closed
	// line (C3): the credential's name, the upstream status and the reset
	// source. Empty from a service that carries none, which is every release
	// before this one, and the run then records and prints no cause.
	Why string
	// Tried is every credential the service dropped on the way to this answer,
	// with the reason each was dropped (C1.10's tried list). Why names the one
	// whose exhaustion decided the answer; Tried is what names the members the
	// chain never reached — a pool member the repository is not admitted to is
	// one no reset frees, so a halt that named only the exhausted credential
	// would send the operator to wait for the wrong thing.
	Tried []credsvc.Tried
	// Model is the refused call's model, "" when the service cannot be asked
	// about it again (gateway.Exhausted.Model).
	Model string
	// Requested says this suspension is the run's LAUNCHER's own ask rather
	// than a refused credential's (contract-pause, the message channel's pause
	// flag, PR22): no credential ran out, nothing was refused, and neither
	// Until nor ResumeAt is this run's figure — the instant is the service's
	// own record of the request, and the run never reads it. It is set by the
	// message channel alone (yield.go) and changes nothing about what the run
	// does: it suspends itself exactly as it does for a refusal, and only the
	// sentences it writes say which of the two happened.
	Requested bool
}

func (e *exhaustedError) Error() string {
	if e.Requested {
		return "the run's launcher asked it to suspend itself"
	}
	return "no credential is usable before " + e.Until.UTC().Format(time.RFC3339)
}

// whyOrDash is the cause as a log value: the line itself when there is one, a
// dash when there is not, so a release-behind service's answer reads as an
// absent cause rather than a blank field.
func whyOrDash(why string) string {
	if why == "" {
		return "-"
	}
	return why
}

// withWhy appends the cause the service named to a sentence the run writes,
// keeping the sentence's own words and adding nothing when there is no cause
// (a service of a release behind, or an answer that carried none). It is how
// a halt's detail, the suspend log line and pauseNotTaken's sentence carry the
// cause on to the person who reads them (C3, D3184).
func withWhy(sentence, why string) string {
	if why == "" {
		return sentence
	}
	return sentence + "; " + why
}

// skippedMembers names every credential the service dropped for a reason other
// than exhaustion, one clause each, in the order the service considered them.
//
// The exhausted ones are not repeated here: the answer's own why names the
// credential whose reset decided it (C3), and the reason the run has to be told
// about is the one no reset frees — a pool member the repository is not
// admitted to, which the incident of 2026-12-06 left out of the halt entirely,
// so the operator waited on a usage window that was never the whole problem.
// The clauses are this package's own words and the member's name is the
// service's; the reasons are the contract's closed set.
func skippedMembers(tried []credsvc.Tried) string {
	var parts []string
	for _, tr := range tried {
		var clause string
		switch tr.Reason {
		case credsvc.ReasonNotAdmitted:
			clause = "not admitted by the project's allow_repos"
		case credsvc.ReasonBroken:
			clause = "broken: its last call was refused and only the operator clears it"
		case credsvc.ReasonStopped:
			clause = "stopped: an operator's switch holds it"
		default:
			continue
		}
		parts = append(parts, tr.Name+": "+clause)
	}
	return strings.Join(parts, "; ")
}

// cause is the cause the run writes about this answer: the service's own why,
// and the members the service dropped for a reason that why does not name.
func (e *exhaustedError) cause() string {
	switch skipped := skippedMembers(e.Tried); {
	case skipped == "":
		return e.Why
	case e.Why == "":
		return skipped
	default:
		return e.Why + "; " + skipped
	}
}

// noteExhausted is where the credential service's typed answer arrives, and
// the only way a stage learns of it: it ends the stage in flight, which the
// caller's own loop then answers with the action beside it (followExhaustedAnswer).
// C1.15's upstream calls it from the gateway's request path, where the
// service's answer to a forwarded call is read (ReadExhaustedUntil); a test
// drives it through RunHandle.NoteExhausted. Nothing in this release calls it
// outside tests: C1.15 wires the gateway's answer to it and C1.19 adds the
// end-to-end test, so until those land a wait can only be reached from a
// test's own call.
//
// It records nothing and writes nothing: it ends the stage in flight, which
// is the whole of the runner's reaction, and the answer only ever arrives
// while a call — and so a stage — is running, so there is no answer to keep
// for later. A halt recorded first wins, exactly as it does everywhere else:
// that path cancels the stage itself, and stage's own checks decide.
func (r *run) noteExhausted(e credsvc.ExhaustedUntil, action runstore.PauseAction, resumeAt time.Time, model string) {
	if e.ResetAt.IsZero() {
		// ReadExhaustedUntil refuses an answer with no reset instant, so a
		// zero one is a caller's bug: it is not a reason to end a stage.
		r.d.Log.Warn("the credential service answered exhausted-until with no reset instant; ignoring it")
		return
	}
	r.mu.Lock()
	stop := r.haltStage
	r.mu.Unlock()
	if stop == nil {
		// No stage is in flight, so there is nothing to end: the answer is
		// dropped rather than kept, and the stage that meets the same
		// exhaustion next gets its own answer.
		r.d.Log.Warn("the credential service answered exhausted-until between stages; ignoring it")
		return
	}
	stop(&exhaustedError{Until: e.ResetAt.UTC(), Action: action, ResumeAt: resumeAt.UTC(), Why: e.Why, Tried: e.Tried, Model: model})
}

// followExhaustedAnswer carries out the action the exhausted answer named, and
// reports the error that ends the stage when the action is one: nil is the
// wait, which the caller takes next (D3184).
//
// The action is the credentials service's decision and never the runner's
// (R19): the service weighs the reset against pause.wait_in_job, its own
// resident orchestrator and the chain's spent pause time, and this is where
// the answer is acted on. The runner owns two rules. R10 is about the two
// answers a hotfix may not take: it never waits and never pauses, because time
// is the whole of what it has and neither a job spent idling nor a run of
// tomorrow is open to it, and it halts like any other run. R18's is about a
// pause the runner cannot take: a stage this image cannot resume is one whose
// pause would leave a record nothing picks up, so the answer is waited out in
// the job instead (see the ActionPause arm below).
//
// A pause suspends the run (suspend.go, R12): it saves the session, pushes the
// work in progress, writes pause.json, tells the service it has saved, ends
// `paused` and releases its lease, and the service resumes the chain later as
// a new run (D3185). stage and session are what the pause records: the stage a
// resumed run enters, and the session it restores. A pause this image could not
// pick up — one in a stage resumeStage refuses, like a finalize — is not taken at
// all: the run waits the answer's reset out in the job instead (R18), which is
// the wait it would have taken had the service decided one. Triage is not such a
// stage: its pause is taken and the resume re-enters the review loop the round
// was judged in (config.IsResumableStage).
//
// An empty action is a service of a release behind, which decides no action
// and is waited out as it always was, and an action outside the three cannot
// arrive: the gateway refuses one before it hands an answer over.
func (r *run) followExhaustedAnswer(ctx context.Context, stage, session string, ex exhaustedError) error {
	until := ex.Until.UTC().Format(time.RFC3339)
	if ex.Action != runstore.ActionHalt && r.reachedRigor() == rigor.Hotfix {
		return r.haltNoCredential(withWhy(fmt.Sprintf(
			"a hotfix run never waits for a credential and never pauses: the credential service answered that no credential is usable before %s", until), ex.cause()))
	}
	switch ex.Action {
	case runstore.ActionHalt:
		return r.haltNoCredential(withWhy(fmt.Sprintf(
			"no credential is usable before %s; the run halts in stage %s rather than wait for it", until, stage), ex.cause()))
	case runstore.ActionPause:
		if _, err := resumeStage(stage); err != nil {
			// A pause records the stage a resumed run must enter, so a pause in
			// a stage this image cannot enter would leave a record nothing picks
			// up (suspend.go, R18) and Suspend would end the run for it. The
			// action is not overruled: the reset the answer named is still the
			// one to wait for, and waiting it out in the job is what this run
			// would have done had the service said wait — the action of a
			// release behind, and the behaviour of every release before the
			// pause. The wait is bounded as every wait is (waitForCredential):
			// a reset beyond the job's own clock ends the run there, which is
			// the halt this run cannot avoid and the one R10 gives a hotfix
			// above.
			return nil
		}
		return Suspend(ctx, r, stage, session, ex)
	}
	return nil
}

// unreachableError ends the stage that was running when a call could not reach
// the credentials service at all (D2983). Like an exhausted answer it is not a
// failure: stage waits for Until and resumes the stage's session.
//
// What bounds it is not this file. An exhausted answer's wait is the runner's
// to bound (maxCredentialResumes) because the service's answer can name an
// instant that has already passed; an unreachable one cannot loop the same way,
// because the gateway answers a call that meets the spent bound by halting the
// run, naming the service: the wait below ends at Until, the resumed stage
// makes its call, and that call either reaches the service or ends the run
// (internal/gateway's serviceUnreachable, serviceUnreachableBound).
type unreachableError struct {
	// Until is when the wait ends: the bound, measured by the gateway from
	// the first call that could not reach the service, in UTC.
	Until time.Time
	// Service is which credentials service could not be reached, as the
	// gateway names it ("project's" or "workspace's"): the run's log line and
	// the halt's detail name the same one.
	Service string
}

func (e *unreachableError) Error() string {
	return "the " + e.Service + " could not be reached before " + e.Until.UTC().Format(time.RFC3339)
}

// noteUnreachable is where a call that could not reach the credentials service
// arrives (D2983), the way noteExhausted is where the service's typed answer
// arrives: C1.15's upstream hands the gateway's Unreachable answer to it, and a
// test drives it through RunHandle.NoteUnreachable. It ends the stage in
// flight, which is the whole of the runner's reaction; stage waits for the
// instant the answer names and resumes the stage's session, which is the retry.
//
// The two guards are noteExhausted's, for its reasons: a zero instant is a
// caller's bug rather than a reason to end a stage, and an answer that arrives
// with no stage in flight is dropped rather than kept — the stage that meets
// the same outage next gets its own answer, and the gateway's bound is measured
// from the outage and not from the answer.
func (r *run) noteUnreachable(u gateway.Unreachable) {
	if u.RetryAt.IsZero() {
		r.d.Log.Warn("a call could not reach the credentials service with no instant to wait for; ignoring it")
		return
	}
	r.mu.Lock()
	stop := r.haltStage
	r.mu.Unlock()
	if stop == nil {
		r.d.Log.Warn("a call could not reach the credentials service between stages; ignoring it")
		return
	}
	stop(&unreachableError{Until: u.RetryAt.UTC(), Service: u.Service})
}

// waitingUntil records on the run's registry entry the instant it expects to
// resume at, or clears it (a zero instant), for the dashboard's "waiting for
// a credential, expected resume T" view (C1.3, D152). Nothing here fails the
// run: the entry is a display, and a write the rules refuse is the session's
// own business (checkCascadeKeys, internal/budget).
//
// Only a run that is waiting ever calls this, and only a cascade run can
// wait: the typed answer that starts a wait comes from the credentials
// service (C1.10, C1.15), which is in the path of a cascade run alone. So
// the child is written for exactly the runs whose deployed rules carry it
// (C1.3), without a second test of the run's routing that could disagree with
// that.
// A run with no budget session — a local run — has no entry to write.
func (r *run) setWaitingUntil(at time.Time) {
	r.mu.Lock()
	sess := r.sess
	r.mu.Unlock()
	if sess == nil {
		return
	}
	var ms int64
	if !at.IsZero() {
		ms = at.UnixMilli()
	}
	sess.Update(func(e *budget.AgentEntry) { e.WaitingUntil = ms })
}

// waitForCredential waits for the reset the credential service named and
// reports the error to end the run with: nil once the wait is over and the
// stage may be resumed, the run's own context error when the execution was
// cancelled or stopped, a HaltError when something halted the run while it
// waited, and a HaltError of its own when the wait does not fit in the job.
//
// No threshold is applied here. Which wait is too long to wait out, and
// whether another credential may serve the call instead — the routing chain,
// which serves a source outright and never as a fallback (R4) — is the
// service's decision, taken where the credentials' state is. What the runner
// owns is
// the job's own clock: a wait that would end after the job must already be
// over resumes nothing, so it halts the run named (HaltNoCredential) instead
// of idling into a timeout whose message would blame the wrong limit.
//
// A wait for another run's lease ends early: that run can finish at any moment,
// so the service is asked every leaseAskEvery whether the credential is free. A
// usage limit's reset is known, so that wait is one sleep.
func (r *run) waitForCredential(ctx context.Context, name string, ex exhaustedError) error {
	until := ex.Until
	if final := r.budget.finalizeAt(); !until.Before(final) {
		return r.haltNoCredential(fmt.Sprintf("no credential was usable before this job's own timeout: the credential service answered that the earliest reset is %s, and this job must be finished by %s (see 'fugaro accounts ls' for the accounts' states; a model route in the project's routing table decides whether another credential may serve the call)",
			until.UTC().Format(time.RFC3339), final.UTC().Format(time.RFC3339)))
	}
	// A halt recorded between the stage's own check and here (a kill switch,
	// a cap, the backend's grace, all of them other goroutines) ends the wait
	// before it begins: the sleep below is hours long, and running the stage
	// once more only to have its own check halt it is a stage the run did not
	// need. A halt recorded after this is caught by haltCh below.
	if h := r.haltValue(); h != nil {
		return &HaltError{*h}
	}
	d := until.Sub(r.d.Now())
	what, wait := "waiting for a credential", sleepFor(d)
	if holder := credsvc.LeaseHolder(ex.Why); holder != "" {
		what = budget.AccountHeldPrefix + holder
		if ex.Model != "" {
			wait = func(ctx context.Context) error { return r.waitForLease(ctx, d, ex.Model) }
		}
		r.setAction(what)
		defer r.setAction("")
	}
	r.d.Log.Info(what, "stage", name, "resume_at", until.UTC().Format(time.RFC3339), "wait", d.String())
	r.setWaitingUntil(until)
	defer r.setWaitingUntil(time.Time{})
	// The sleep is the wait; the runner watches beside it, because neither
	// the sleep nor the run's context hears a halt: a kill switch, a cap or
	// the backend's grace recorded while the run idles must end the wait at
	// once, not when the reset arrives.
	done, stopSleep := credsSleep(ctx, wait)
	defer stopSleep()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.haltCh():
		return &HaltError{*r.haltValue()}
	}
}

// leaseAskEvery is how often a run waiting for another run's lease asks whether
// the credential is free.
const leaseAskEvery = 45 * time.Second

// leaseAskBudget bounds one ask.
const leaseAskBudget = 10 * time.Second

// waitForLease sleeps for d, or until the service says the credential is free.
func (r *run) waitForLease(ctx context.Context, d time.Duration, model string) error {
	for ; d > leaseAskEvery; d -= leaseAskEvery {
		if err := credsWait(ctx, leaseAskEvery); err != nil {
			return err
		}
		asked := r.d.Now()
		if r.credentialReady(ctx, model) {
			return nil
		}
		d -= r.d.Now().Sub(asked)
	}
	return credsWait(ctx, d)
}

// credentialReady asks the service whether a call of model would be served now;
// yes also takes the slot for this run. Every failure is a no, a service that
// lacks the route included: the run then sleeps to the instant it was given.
func (r *run) credentialReady(ctx context.Context, model string) bool {
	svc, url, err := r.workflowSecretsService()
	if err != nil || svc == nil {
		return false
	}
	body, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, leaseAskBudget)
	defer cancel()
	status, _, err := svc.Post(ctx, url, credsvc.CredentialReadyPath, body)
	return err == nil && status == http.StatusOK
}

// setAction writes the action the run's registry entry shows.
func (r *run) setAction(s string) {
	r.mu.Lock()
	sess := r.sess
	r.mu.Unlock()
	if sess != nil {
		sess.Update(func(e *budget.AgentEntry) { e.Action = s })
	}
}

// waitForService waits out the instant an unreachable answer named and reports
// the error to end the run with, exactly as waitForCredential does for a reset:
// nil once the wait is over and the stage may be resumed, the run's own context
// error when the execution was cancelled or stopped, and a HaltError when
// something halted the run while it waited.
//
// Nothing is written to the run's registry entry for it (setWaitingUntil):
// nothing here is waiting for a credential, and the dashboard's "waiting for a
// credential, expected resume T" would say the run was short of one when the
// service it waits for is a service that is down.
//
// The one halt of its own is the job's clock, the same one waitForCredential
// reads: a wait that would end after this job must already be over resumes
// nothing, and idling into the job's own end would spend the timeout that the
// bound exists to be shorter than. It is the halt a service that could not be
// reached gets, the same reason and the same words the gateway's own halt uses
// (ReasonBudgetUnavailable, stateDetailUnreachable): the run names the service
// either way.
func (r *run) waitForService(ctx context.Context, name, service string, until time.Time) error {
	if final := r.budget.finalizeAt(); !until.Before(final) {
		h := runstore.Halt{Reason: runstore.HaltBudgetUnavailable, Scope: "run", At: r.d.Now().UTC(),
			Detail: fmt.Sprintf("the %s could not be reached: this run waits for it until %s, which is after this job's own timeout %s, so nothing would be resumed inside the job (check the service in that project: its revision, its invoker grants and its own log)",
				service, until.UTC().Format(time.RFC3339), final.UTC().Format(time.RFC3339))}
		r.haltNow(h)
		return &HaltError{h}
	}
	if h := r.haltValue(); h != nil {
		return &HaltError{*h}
	}
	d := until.Sub(r.d.Now())
	r.d.Log.Info("waiting for the credentials service", "stage", name, "service", service,
		"resume_at", until.UTC().Format(time.RFC3339), "wait", d.String())
	done, stopSleep := credsSleep(ctx, sleepFor(d))
	defer stopSleep()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-r.haltCh():
		return &HaltError{*r.haltValue()}
	}
}

func sleepFor(d time.Duration) func(context.Context) error {
	return func(ctx context.Context) error { return credsWait(ctx, d) }
}

// credsSleep starts the wait's sleep and returns its result and the function
// that ends it. The sleep runs on a context of its own, derived from ctx, so
// that it ends with the wait whichever way waitForCredential's select
// returns: what it waits for is the reset the service named, minutes or hours
// away, and a sleep left running behind a wait that ended on a halt would be
// a goroutine and a timer left behind for the rest of the job.
func credsSleep(ctx context.Context, wait func(context.Context) error) (<-chan error, func()) {
	sleepCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- wait(sleepCtx) }()
	return done, stop
}
