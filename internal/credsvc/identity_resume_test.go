package credsvc

// PR4's issuer test: the ticket route serves a resume only where the node is one
// the credentials service itself wrote (D3189, the one case added to D3136).
//
// The class is judged against two records, and this file is about the second:
// the orchestrator's own state node is what a re-issue is bound to, and this
// service's own record of the pauses it wrote is what a resume is bound to. What
// is pinned here is the whole of that judgement — a pause this service recorded
// is served, one it did not is refused, a record it cannot read is the SERVICE's
// failure, an ask that names both references is refused, and the class that is
// not the orchestrator's never reaches this arm — and, beside it, the route's own
// shape checks for the member.
//
// The fixtures are identity_orchestrated_test.go's (the record, the item, the
// slug, the ask) and identity_ticket_test.go's (the route over a fake database),
// because what is under test is the same class and the same route.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
)

// pausesFake is this service's own record of the pauses it wrote, as a test
// hands it over: the nodes it holds, the failure a read may answer with, and the
// reads it was asked for — because an ask refused without one is a refusal that
// costs the database nothing, and an ask that reads the orchestrator's record
// instead is reading the wrong one.
type pausesFake struct {
	held  map[string]bool
	err   error
	reads []string
}

func (p *pausesFake) Paused(_ context.Context, slug, run string) error {
	p.reads = append(p.reads, slug+" "+run)
	if p.err != nil {
		return p.err
	}
	if !p.held[slug+" "+run] {
		return ErrNoPause
	}
	return nil
}

// resumeAsk is an ask of the orchestrator's class for a resume: the run the
// ticket is for, and the paused run it continues. It names no attempt, because a
// run re-issues an attempt of the orchestrator's own record or continues a pause
// this service wrote, and never both (D3189).
func resumeAsk(slug, run, resumes string) identitywire.TicketRequest {
	return identitywire.TicketRequest{
		Slug:              slug,
		Run:               run,
		Account:           testJobSA,
		Launcher:          "orchestrator",
		MaxRuntimeSeconds: 3600,
		Resumes:           resumes,
	}
}

// TestTheIssuerServesOnlyAServiceWrittenPause is D3189's headline: the
// orchestrator's class is served a resume for a pause this service recorded and
// for nothing else.
//
// The whole of the evidence is that record, and the test states it two ways: the
// orchestrator's own node is not read at all for a resume — the record carries no
// attempt of a run that has not started, and a resume derived from it is the case
// the class was not widened by (F52) — and a pause this service holds no node for
// is refused, whatever the ask says about it.
func TestTheIssuerServesOnlyAServiceWrittenPause(t *testing.T) {
	const (
		repo      = "acme/web"
		pausedRun = "20261120-090000-abcd"
		resumedBy = "20261120-120000-beef"
	)
	slug := orchestratedSlug(t, "github", repo)
	// The record of the run that suspended itself: the paused run was an attempt
	// of the item, and nothing has reported on it — which is what a run that
	// suspended looks like from here, and why the record cannot be the evidence a
	// resume is served on (a resume's own run is a new one and is not in it).
	item := orchestratedItem("wi-1", repo)
	rec := func() *recordFake {
		return &recordFake{state: orchestrator.State{
			WorkItems: []orchestrator.WorkItem{item},
			Intents:   []orchestrator.Intent{orchestratedAttempt(item, 1, pausedRun, "")},
		}}
	}
	caller := IdentityCaller{Address: "orch@example.invalid", Class: identitywire.ClassOrchestrator}

	t.Run("a pause this service recorded is served", func(t *testing.T) {
		record, pauses := rec(), &pausesFake{held: map[string]bool{slug + " " + pausedRun: true}}
		check, next := orchestratedScopeOver(t, record, pauses)
		if err := check.Check(context.Background(), caller, resumeAsk(slug, resumedBy, pausedRun)); err != nil {
			t.Fatalf("the ask to resume a pause this service recorded was refused: %v", err)
		}
		if record.reads != 0 {
			t.Errorf("the orchestrator's own record was read %d time(s) for a resume, want none: the record carries no attempt of a run that has not started, and a resume is served on this service's own record of the pause (D3189)", record.reads)
		}
		if len(pauses.reads) != 1 || pauses.reads[0] != slug+" "+pausedRun {
			t.Errorf("this service's record was asked about %v, want the repository and the paused run the ask names", pauses.reads)
		}
		if len(next.calls) != 0 {
			t.Errorf("the other classes' check judged an orchestrator's ask: %+v", next.calls)
		}
	})

	t.Run("a pause this service did not record is refused", func(t *testing.T) {
		// The ask names a paused run this service holds no node for — the case a
		// resume derived from the paused run's own bucket would be, and the case
		// the class is refused whole: the ask's word about a run it says it
		// suspended is not evidence of anything (R23, F52).
		record, pauses := rec(), &pausesFake{}
		check, _ := orchestratedScopeOver(t, record, pauses)
		err := check.Check(context.Background(), caller, resumeAsk(slug, resumedBy, pausedRun))
		if !errors.Is(err, ErrOrchestratedAsk) {
			t.Fatalf("an ask to resume a pause this service recorded nothing for is answered %v, want %v", err, ErrOrchestratedAsk)
		}
		if !strings.Contains(err.Error(), pausedRun) {
			t.Errorf("the refusal does not name the run it refused to resume: %v", err)
		}
		if record.reads != 0 {
			t.Errorf("the orchestrator's own record was read %d time(s) for a refused resume, want none", record.reads)
		}
	})

	t.Run("a record this service cannot read is the service's failure", func(t *testing.T) {
		// R16's ScopeFault rule: a node that could not be read is not a node this
		// service holds none for, and answering it as a refusal would tell the
		// orchestrator its pause is not recorded when the service could not tell.
		record, pauses := rec(), &pausesFake{err: errors.New("the database could not be read")}
		check, _ := orchestratedScopeOver(t, record, pauses)
		err := check.Check(context.Background(), caller, resumeAsk(slug, resumedBy, pausedRun))
		var fault *OrchestratedFault
		if !errors.As(err, &fault) {
			t.Fatalf("a record that could not be read is answered %v, want the service's own fault", err)
		}
		if errors.Is(err, ErrOrchestratedAsk) {
			t.Errorf("a record that could not be read is answered as a refusal of the caller: %v", err)
		}
		if fault.Caller != caller {
			t.Errorf("the fault carries caller %+v, want the verified caller %+v: it is what the refusal's one audit line is written from", fault.Caller, caller)
		}
	})

	t.Run("an ask that names both references is refused", func(t *testing.T) {
		// The two are judged against different records, so an ask that names both
		// would be judged against whichever arm ran.
		record, pauses := rec(), &pausesFake{held: map[string]bool{slug + " " + pausedRun: true}}
		check, _ := orchestratedScopeOver(t, record, pauses)
		ask := resumeAsk(slug, resumedBy, pausedRun)
		ask.Attempt = "wi-1:1"
		if err := check.Check(context.Background(), caller, ask); !errors.Is(err, ErrOrchestratedAsk) {
			t.Fatalf("an ask naming an attempt and a resume is answered %v, want %v", err, ErrOrchestratedAsk)
		}
		if len(pauses.reads) != 0 {
			t.Errorf("the pause was looked up for an ask that names both references: %v", pauses.reads)
		}
	})

	t.Run("another class never reaches this arm", func(t *testing.T) {
		// The class is the service's own reading of the caller, so a person's ask
		// that names a resume is judged by the check for the other classes — and
		// the route refuses the member for that class before either (the shape
		// checks, below).
		record, pauses := rec(), &pausesFake{held: map[string]bool{slug + " " + pausedRun: true}}
		check, next := orchestratedScopeOver(t, record, pauses)
		person := IdentityCaller{Address: testLauncherAccount, Class: identitywire.ClassPerson}
		if err := check.Check(context.Background(), person, resumeAsk(slug, resumedBy, pausedRun)); !errors.Is(err, errNextJudged) {
			t.Fatalf("a person's ask is answered %v, want it handed to the other classes' check", err)
		}
		if len(next.calls) != 1 || next.calls[0] != person {
			t.Errorf("the other classes' check was asked about %+v, want the caller this service verified", next.calls)
		}
		if len(pauses.reads) != 0 {
			t.Errorf("this service's record of its pauses was read for a class that is not the orchestrator's: %v", pauses.reads)
		}
	})
}

// TestTicketRefusesAResumeOfAnotherClassOrShape is the route's own half: a
// service account names no resume, and nobody names one that is no run id.
func TestTicketRefusesAResumeOfAnotherClassOrShape(t *testing.T) {
	for name, tc := range map[string]struct {
		caller  IdentityCaller
		resumes string
	}{
		"a service account":        {IdentityCaller{Address: testRosterSA, Class: identitywire.ClassServiceAccount}, resumedRun},
		"a person's bad id":        {IdentityCaller{Address: testLauncherAccount, Class: identitywire.ClassPerson}, "../../etc/passwd"},
		"an orchestrator's bad id": {IdentityCaller{Address: testOrchestratorSA, Class: identitywire.ClassOrchestrator}, "../../etc/passwd"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTickets(t)
			ask := f.goodAsk()
			ask.Resumes = tc.resumes
			rec, body := f.ask(t, tc.caller, ask)
			e := f.refused(t, rec, body, tc.caller.Address, StatusRequestRefused, identitywire.RefusalIdentityRefused, ErrorRequestRefused)
			if !strings.Contains(e.Message, "resume") {
				t.Errorf("the refusal does not name the member it refused: %s", e.Message)
			}
			f.nothingWritten(t)
		})
	}
}

// resumeTicket is the ask of a resume of resumedRun for this rig's run.
func (r *launchRig) resumeTicket(contexts ...string) identitywire.TicketRequest {
	a := r.identityE2E.ask()
	a.Resumes, a.ContextRepos, a.Account = resumedRun, contexts, ProfileJobAccount(testFirebase)
	return a
}

// ticketAnswered posts one ask and holds its answer: the ticket of a 200, or the
// code of a refusal, its one audit line and a reason with no path of the
// database in it.
func (r *launchRig) ticketAnswered(t *testing.T, bearer string, a identitywire.TicketRequest, status int, code string) string {
	t.Helper()
	before := len(r.lines(t))
	resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, a), bearer)
	if resp.StatusCode != status {
		t.Fatalf("the ticket ask is answered %d %s, want %d", resp.StatusCode, body, status)
	}
	if status == http.StatusOK {
		var ans identitywire.TicketResponse
		if err := json.Unmarshal(body, &ans); err != nil {
			t.Fatal(err)
		}
		return ans.Ticket
	}
	e := refusal(t, status, body)
	if e.Error != code || strings.Contains(e.Message, r.slug) {
		t.Errorf("the answer is %s, want %s and no path", body, code)
	}
	if n := len(r.lines(t)) - before; n != 1 {
		t.Errorf("the refusal wrote %d audit lines, want 1", n)
	}
	return e.Message
}

func (r *launchRig) ticketRefused(t *testing.T, bearer string, a identitywire.TicketRequest) string {
	t.Helper()
	return r.ticketAnswered(t, bearer, a, StatusRequestRefused, identitywire.RefusalIdentityRefused)
}

func (r *launchRig) bothBearers() map[string]string {
	return map[string]string{"a person": r.launcherToken(), "the orchestrator": r.orchestratorToken()}
}

func TestAPersonsTicketMayNameTheirResume(t *testing.T) {
	r := newResumeRig(t)
	r.ticketAnswered(t, r.launcherToken(), r.resumeTicket(testOtherRepoPath), http.StatusOK, "")
	if got := r.recordOf(t).Claims.ContextRepos; !slices.Equal(got, []string{testOtherRepoPath}) {
		t.Errorf("the ticket is signed %v, want the paused run's list", got)
	}
}

// The principal decides, not the address; and a pause must hold this run.
func TestAPersonsTicketMayNotNameAnothersPause(t *testing.T) {
	for name, mutate := range map[string]func(*creds.Pause){
		"another person's": func(p *creds.Pause) { p.Launcher.ID = otherLauncherSub },
		"the same id, another kind": func(p *creds.Pause) {
			p.Launcher = routing.Principal{Kind: routing.PrincipalServiceAccount, ID: testLauncherSub}
		},
		"held by nobody":  func(p *creds.Pause) { p.ResumedBy = "" },
		"held by another": func(p *creds.Pause) { p.ResumedBy = "20260101-000000-ffff" },
	} {
		for _, contexts := range [][]string{{testOtherRepoPath}, nil} {
			t.Run(name, func(t *testing.T) {
				r := newResumeRig(t)
				if contexts == nil {
					r.putPausedRecord(t)
				}
				r.putPause(t, mutate)
				r.ticketRefused(t, r.launcherToken(), r.resumeTicket(contexts...))
				r.nothingStarted(t)
			})
		}
	}
	// The answer never says whether another's pause is there, or was cancelled.
	t.Run("another person's, in any state", func(t *testing.T) {
		theirs := func(p *creds.Pause) { p.Launcher.ID = otherLauncherSub }
		said := map[string]bool{}
		for name, seed := range map[string]func(*launchRig){
			"standing": func(r *launchRig) { r.putPause(t, theirs) },
			"cancelled": func(r *launchRig) {
				r.putPause(t, func(p *creds.Pause) { theirs(p); p.Cancelled = true })
			},
			"missing": func(r *launchRig) { r.db.Set(creds.PathPause(r.slug, resumedRun), nil) },
		} {
			r := newResumeRig(t)
			seed(r)
			msg := r.ticketRefused(t, r.launcherToken(), r.resumeTicket())
			said[msg] = true
			if !strings.Contains(msg, "you have no pause of that run") {
				t.Errorf("%s: %s", name, msg)
			}
		}
		if len(said) != 1 {
			t.Errorf("the answers differ: %v", said)
		}
	})
	t.Run("their own, cancelled", func(t *testing.T) {
		r := newResumeRig(t)
		r.putPause(t, func(p *creds.Pause) { p.Cancelled = true })
		if msg := r.ticketRefused(t, r.launcherToken(), r.resumeTicket()); !strings.Contains(msg, "the pause was cancelled") {
			t.Errorf("their own cancelled pause: %s", msg)
		}
	})
	t.Run("an address that moved to another account", func(t *testing.T) {
		r := newResumeRig(t)
		r.ticketRefused(t, r.launcherToken(func(c map[string]any) { c["sub"] = otherLauncherSub }), r.resumeTicket(testOtherRepoPath))
		r.nothingStarted(t)
	})
	// Their own pause may be granted to any run ID; the record of that run stays
	// its caller's.
	t.Run("their pause, another person's run", func(t *testing.T) {
		r := newResumeRig(t)
		theirs := ticketRecord(testOtherLauncher)
		if err := r.store.Put(context.Background(), r.slug, r.run, theirs); err != nil {
			t.Fatal(err)
		}
		r.ticketAnswered(t, r.launcherToken(), r.resumeTicket(testOtherRepoPath), StatusRequestRefused, identitywire.RefusalRecordTaken)
		if got := r.recordOf(t); got.TicketHash != theirs.TicketHash || got.Caller != testOtherLauncher {
			t.Errorf("the other person's record is now %+v", got)
		}
	})
}

func TestATicketResumeIsSignedTheRecordedList(t *testing.T) {
	for who, bearer := range newResumeRig(t).bothBearers() {
		t.Run(who, func(t *testing.T) {
			r := newResumeRig(t)
			r.putPausedRecord(t, testOtherRepoPath, testRepoPath)
			r.ticketAnswered(t, bearer, r.resumeTicket(testOtherRepoPath), http.StatusOK, "")
			got := r.recordOf(t)
			if want := []string{testOtherRepoPath, testRepoPath}; !slices.Equal(got.Claims.ContextRepos, want) {
				t.Errorf("the resume is signed %v, want the paused run's %v", got.Claims.ContextRepos, want)
			}
			if got.Attempt != "" {
				t.Errorf("the record carries attempt %q, want none", got.Attempt)
			}
		})
	}
}

func TestATicketResumeMayNotAddAContextRepo(t *testing.T) {
	r := newResumeRig(t)
	for _, bearer := range r.bothBearers() {
		r.ticketRefused(t, bearer, r.resumeTicket(testOtherRepoPath, testRepoPath))
	}
	r.nothingStarted(t)
}

// A 0.49.0 daemon asks before its grant and leaves the list out.
func TestATicketResumeWithNoListIsRefusedWhereTheRecordHasOne(t *testing.T) {
	r := newResumeRig(t)
	for _, bearer := range r.bothBearers() {
		if got := r.ticketRefused(t, bearer, r.resumeTicket()); !strings.Contains(got, "context repositories") {
			t.Errorf("the refusal does not say why: %s", got)
		}
	}
	r.nothingStarted(t)
	for name, paused := range map[string]func(*launchRig){
		"a record with none": func(r *launchRig) { r.putPausedRecord(t) },
		"no record":          func(r *launchRig) { r.db.Set(identitywire.PathRecord(r.slug, resumedRun), nil) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newResumeRig(t)
			paused(r)
			r.putPause(t, func(p *creds.Pause) { p.ResumedBy = "" })
			r.ticketAnswered(t, r.orchestratorToken(), r.resumeTicket(), http.StatusOK, "")
			if got := r.recordOf(t).Claims.ContextRepos; len(got) != 0 {
				t.Errorf("the resume is signed %v, want none", got)
			}
		})
	}
}

// onRead runs do right before the nth read of a pause from here.
func (p *steppedPauses) onRead(n int, do func()) {
	if n > 1 {
		next := do
		do = func() { p.onRead(n-1, next) }
	}
	p.before = do
}

func TestATicketOfACancelledPauseIsRefused(t *testing.T) {
	for name, spoil := range map[string]func(*testing.T, *launchRig){
		"cancelled":  func(t *testing.T, r *launchRig) { r.putPause(t, func(p *creds.Pause) { p.Cancelled = true }) },
		"missing":    func(_ *testing.T, r *launchRig) { r.db.Set(creds.PathPause(r.slug, resumedRun), nil) },
		"unreadable": func(t *testing.T, r *launchRig) { r.putPause(t, func(p *creds.Pause) { p.Chain = "" }) },
	} {
		for who := range newResumeRig(t).bothBearers() {
			for _, contexts := range [][]string{{testOtherRepoPath}, nil} {
				rig := func(t *testing.T) (*launchRig, string) {
					r := newResumeRig(t)
					if contexts == nil {
						r.putPausedRecord(t)
					}
					return r, r.bothBearers()[who]
				}
				t.Run(name+" before, "+who, func(t *testing.T) {
					r, bearer := rig(t)
					spoil(t, r)
					r.ticketRefused(t, bearer, r.resumeTicket(contexts...))
					r.nothingStarted(t)
				})
				t.Run(name+" once the record is written, "+who, func(t *testing.T) {
					r, bearer := rig(t)
					pauses, written := &steppedPauses{RTDBStore: r.slips}, false
					var spoilOnceWritten func()
					spoilOnceWritten = func() {
						if _, written, _ = r.store.Get(context.Background(), r.slug, r.run); written {
							spoil(t, r)
							return
						}
						pauses.before = spoilOnceWritten
					}
					pauses.before = spoilOnceWritten
					r.server.cfg.Slips = pauses
					r.ticketRefused(t, bearer, r.resumeTicket(contexts...))
					if !written {
						t.Error("the pause was not read again once the record was written")
					}
					r.nothingStarted(t)
				})
			}
		}
	}
	t.Run("a newer ask's record is kept", func(t *testing.T) {
		r := newResumeRig(t)
		newer, pauses := identitywire.Digest("a-newer-ticket"), &steppedPauses{RTDBStore: r.slips}
		pauses.onRead(3, func() {
			rec := r.recordOf(t)
			rec.TicketHash = newer
			r.db.Set(identitywire.PathRecord(r.slug, r.run), rec)
			r.putPause(t, func(p *creds.Pause) { p.Cancelled = true })
		})
		r.server.cfg.Slips = pauses
		r.ticketRefused(t, r.launcherToken(), r.resumeTicket(testOtherRepoPath))
		if got := r.recordOf(t).TicketHash; got != newer {
			t.Errorf("the record's ticket is %q, want the newer ask's", got)
		}
	})
}

// A database that did not answer has judged nothing.
func TestATicketResumeThatCannotBeReadIsUnavailable(t *testing.T) {
	for name, fail := range map[string]func(*launchRig){
		"the pause":        func(r *launchRig) { r.server.cfg.Slips = failedPauses{r.slips} },
		"the paused run's": func(r *launchRig) { r.server.cfg.Identity.Store = failedRecords{r.server.cfg.Identity.Store} },
		"no pause store":   func(r *launchRig) { r.server.cfg.Slips = nil },
	} {
		for _, contexts := range [][]string{{testOtherRepoPath}, nil} {
			t.Run(name, func(t *testing.T) {
				for who := range newResumeRig(t).bothBearers() {
					r := newResumeRig(t)
					if contexts == nil {
						r.putPausedRecord(t)
					}
					fail(r)
					r.ticketAnswered(t, r.bothBearers()[who], r.resumeTicket(contexts...), StatusUnavailable, ErrorStateUnavailable)
					r.nothingStarted(t)
				}
			})
		}
	}
	t.Run("a paused run's record of no known shape", func(t *testing.T) {
		r := newResumeRig(t)
		r.db.Set(identitywire.PathRecord(r.slug, resumedRun), json.RawMessage(`{"not_a_field":1}`))
		for _, contexts := range [][]string{{testOtherRepoPath}, nil} {
			r.ticketRefused(t, r.launcherToken(), r.resumeTicket(contexts...))
		}
		r.nothingStarted(t)
	})
}

// ticketRig drives a cancel against a resume that takes a ticket.
type ticketRig struct {
	*cancelRig
	local              bool
	ticket             string
	ticketCode, regist int
}

func newTicketRig(t *testing.T, local bool) *ticketRig {
	r := &ticketRig{cancelRig: newCancelRig(t), local: local}
	r.server.cfg.Identity.BatchEnabled = !local
	r.policy.shared.LocalRuns = &projectpolicy.LocalRuns{Mode: projectpolicy.LocalRunsAll}
	return r
}

func (r *ticketRig) take(t *testing.T) {
	a := r.resumeTicket(testOtherRepoPath)
	if a.Job = testJobName; r.local {
		a.Job, a.Account, a.Placement = "", "", identitywire.PlacementLocal
	}
	resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, a), r.launcherToken())
	r.ticketCode = resp.StatusCode
	var ans identitywire.TicketResponse
	if resp.StatusCode == http.StatusOK && json.Unmarshal(body, &ans) == nil {
		r.ticket = ans.Ticket
	}
}

func (r *ticketRig) register(t *testing.T) {
	resp, _ := r.identityE2E.post(t, identitywire.JobPath, mustBody(t, identitywire.JobRequest{Slug: r.slug, Run: r.run, Job: testJobName, JobID: testJobID}), r.launcherToken())
	r.regist = resp.StatusCode
}

func (r *ticketRig) claimTicket(t *testing.T) {
	who := r.asAccount(ProfileJobAccount(testFirebase), false)
	if r.local {
		who = r.asAccount(testLauncherAccount, true)
	}
	resp, _ := r.claim(t, r.ticket, testNonce, who)
	r.claimCode = resp.StatusCode
}

// Whatever the order, a run whose pause was cancelled gets no identity, unless
// it had claimed one, and then the cancel says so.
func TestCancelAndATicketResumeInEveryOrder(t *testing.T) {
	const ok, refused, noRecord = http.StatusOK, StatusRequestRefused, http.StatusForbidden
	for _, tc := range []struct {
		name  string
		local bool
		drive func(*testing.T, *ticketRig)
		// A zero is a call the order never makes.
		cancel, grant, ticket, regist, claim int
	}{
		{"cancel, grant, ticket", false, func(t *testing.T, r *ticketRig) {
			r.cancel(t)
			r.grant(t)
			r.take(t)
		}, ok, refused, refused, 0, 0},
		{"grant, cancel, ticket", false, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.cancel(t)
			r.take(t)
		}, ok, ok, refused, 0, 0},
		{"the ticket judges the pause, cancel, the ticket's record", false, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.pauses.onRead(2, func() { r.pauses.after = func() { r.cancel(t) } })
			r.take(t)
		}, ok, ok, refused, 0, 0},
		{"the ticket's record, cancel, the ticket reads again", false, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.pauses.onRead(3, func() {
				if !r.hasRecord(t) {
					t.Error("the ticket read the pause again before it wrote its record")
				}
				r.cancel(t)
			})
			r.take(t)
		}, ok, ok, refused, 0, 0},
		{"grant, ticket, cancel, register, claim", false, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.take(t)
			r.cancel(t)
			r.register(t)
			r.claimTicket(t)
		}, ok, ok, ok, refused, noRecord},
		{"grant, ticket, register, cancel, claim", false, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.take(t)
			r.register(t)
			r.cancel(t)
			r.claimTicket(t)
		}, ok, ok, ok, ok, noRecord},
		{"grant, local ticket, cancel, claim", true, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.take(t)
			r.cancel(t)
			r.claimTicket(t)
		}, ok, ok, ok, 0, noRecord},
		{"cancel reads, grant, local ticket, cancel marks, claim", true, func(t *testing.T, r *ticketRig) {
			r.pauses.after = func() { r.grant(t); r.take(t) }
			r.cancel(t)
			r.claimTicket(t)
		}, ok, ok, ok, 0, noRecord},
		{"grant, local ticket, claim at once, cancel", true, func(t *testing.T, r *ticketRig) {
			r.grant(t)
			r.take(t)
			r.claimTicket(t)
			r.cancel(t)
		}, refused, ok, ok, 0, ok},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTicketRig(t, tc.local)
			tc.drive(t, r)
			got := []int{r.cancelCode, r.grantCode, r.ticketCode, r.regist, r.claimCode}
			if want := []int{tc.cancel, tc.grant, tc.ticket, tc.regist, tc.claim}; !slices.Equal(got, want) {
				t.Fatalf("cancel, grant, ticket, registration and claim are %v, want %v (cancel %s, grant %s)", got, want, r.cancelBody, r.grantBody)
			}
			if tc.cancel == ok {
				r.wantCancelled(t)
			} else if !r.hasRecord(t) || !strings.Contains(r.cancelBody, r.run) {
				t.Errorf("the refused cancel says %s, want the run that is going and its record kept", r.cancelBody)
			}
		})
	}
}

// The orchestrator's plain resume takes its ticket before its grant, so a cancel
// of another pause that names the run can withdraw it in between. The grant sees
// that pause and is refused once; the retry's ticket is left alone.
func TestAGrantOfARunTwoPausesNameIsTriedAgain(t *testing.T) {
	const theirs = "20260101-000000-eeee"
	r := newCancelRig(t)
	r.putPausedRecord(t)
	raw, _ := json.Marshal(creds.Pause{Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: otherLauncherSub}, ResumeAt: 1, Chain: theirs, ResumedBy: r.run})
	r.db.Set(creds.PathPause(r.slug, theirs), json.RawMessage(raw))
	take := func() {
		t.Helper()
		r.ticketAnswered(t, r.orchestratorToken(), r.resumeTicket(), http.StatusOK, "")
	}
	grant := func() (int, string) {
		resp, body := r.identityE2E.post(t, PauseResumePath, mustBody(t, SlipGrantRequest{
			Slug: r.slug, Run: r.run, Account: ProfileJobAccount(testFirebase), MaxRuntimeSeconds: 3600, Resumes: resumedRun,
		}), r.orchestratorToken())
		return resp.StatusCode, string(body)
	}
	cancelTheirs := func() {
		r.identityE2E.post(t, PauseCancelPath, cancelBody(t, r.slug, theirs), r.launcherToken(func(c map[string]any) { c["sub"] = otherLauncherSub }))
	}
	take()
	cancelTheirs()
	if r.hasRecord(t) {
		t.Fatal("the cancel left the ticket's record: this test no longer drives the window")
	}
	if code, body := grant(); code != StatusUnavailable || !strings.Contains(body, pauseResumeNamedTwice) {
		t.Fatalf("the first grant is answered %d %s, want it to say the run is named twice", code, body)
	}
	take()
	cancelTheirs()
	if code, body := grant(); code != http.StatusOK || !r.hasRecord(t) {
		t.Errorf("the retry's grant is answered %d %s and its record is there: %v, want 200 and true", code, body, r.hasRecord(t))
	}
}
