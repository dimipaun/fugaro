package credsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// holdScopes are the two holds a launch of slug honours, each set and lifted.
func holdScopes(s *svc) map[string]func(on bool) {
	return map[string]func(on bool){
		"project":    func(on bool) { s.holds.global = on },
		"repository": func(on bool) { s.holds.repos[s.slug] = on },
	}
}

// wantHeld holds one refusal to the hold's answer and its one audit line.
func wantHeld(t *testing.T, s *svc, before int, status int, body []byte) {
	t.Helper()
	if status != StatusUnavailable {
		t.Fatalf("a held launch is answered %d, want %d: %s", status, StatusUnavailable, body)
	}
	if e := refusal(t, status, body); e.Error != identitywire.LaunchHeld || !strings.HasSuffix(e.Message, identitywire.LaunchHeldMessage) || len(e.Message) > 140 {
		t.Errorf("a held launch is answered %+v", e)
	}
	oneHoldLine(t, s, before, true)
}

func oneHoldLine(t *testing.T, s *svc, before int, held bool) {
	t.Helper()
	lines := parseAuditLines(t, s.audit.String()[before:])
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit lines, want 1", len(lines))
	}
	checkAuditShape(t, lines[0])
	reason, _ := lines[0]["reason"].(string)
	if lines[0]["status"] != ErrorStateUnavailable || strings.HasPrefix(reason, identitywire.LaunchHeld) != held {
		t.Errorf("the line is status %v reason %q", lines[0]["status"], reason)
	}
}

func wantHoldUnread(t *testing.T, s *svc, before int, status int, body []byte) {
	t.Helper()
	if status != StatusUnavailable || refusal(t, status, body).Error != ErrorStateUnavailable {
		t.Errorf("an unreadable hold is answered %d %s, want %s", status, body, ErrorStateUnavailable)
	}
	oneHoldLine(t, s, before, false)
}

func TestHoldRefusesTheProbe(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	probe := func(slug string) (int, []byte, int) {
		before := r.audit.Len()
		resp, body := r.post(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true, Slug: slug})
		return resp.StatusCode, body, before
	}
	admitted := func(slug string) {
		t.Helper()
		if code, body, _ := probe(slug); code != http.StatusOK {
			t.Errorf("a probe of %q is answered %d %s, want admitted", slug, code, body)
		}
	}
	r.holds.global = true
	for _, slug := range []string{"", r.slug} {
		code, body, before := probe(slug)
		wantHeld(t, r.svc, before, code, body)
	}
	r.holds.global, r.holds.repos[r.slug] = false, true
	code, body, before := probe(r.slug)
	wantHeld(t, r.svc, before, code, body)
	admitted("")
	r.holds.repos[r.slug] = false
	admitted(r.slug)

	for _, bad := range []string{".", "a/b"} {
		r.answered(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true, Slug: bad}, StatusRequestRefused, identitywire.LaunchBadAsk)
	}
	r.holds.err = errors.New("unread")
	code, body, before = probe("")
	wantHoldUnread(t, r.svc, before, code, body)
}

func TestHoldRefusesTheStart(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	post := func() (int, []byte, int) {
		before := r.audit.Len()
		resp, body := r.post(t, r.launcherToken(), r.ask())
		return resp.StatusCode, body, before
	}
	for name, set := range holdScopes(r.svc) {
		t.Run(name, func(t *testing.T) {
			set(true)
			defer set(false)
			code, body, before := post()
			wantHeld(t, r.svc, before, code, body)
			r.nothingStarted(t)
		})
	}
	r.holds.err = errors.New("unread")
	code, body, before := post()
	wantHoldUnread(t, r.svc, before, code, body)
	r.nothingStarted(t)
	r.holds.err = nil
	r.launched(t, r.launcherToken(), r.ask())
}

// A launch accepted before the hold is a run in progress, so its repeat is told
// so, and never that nothing started.
func TestHoldOfALaunchedRunSaysLaunched(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	r.launched(t, r.launcherToken(), r.ask())
	before, _ := r.mark(t)
	r.holds.global = true
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	if after, _ := r.mark(t); after != before || len(r.be.launches()) != 1 {
		t.Errorf("the mark went from %+v to %+v over %d starts, want it unchanged and 1", before, after, len(r.be.launches()))
	}

	t.Run("no mark", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		r.holds.global = true
		r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, identitywire.LaunchHeld)
		r.nothingStarted(t)
	})
	t.Run("a mark that cannot be read", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		path, err := launchMarkPath(r.slug, r.run)
		if err != nil {
			t.Fatal(err)
		}
		r.db.Set(path, "stray")
		r.holds.global = true
		r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
		if len(r.be.launches()) != 0 {
			t.Error("a held launch started a job")
		}
	})
}

// A mark this caller could take over is a launch whose answer was lost: its run
// may be going, so a held start of it never says that nothing started.
func TestHoldOfAnUnansweredLaunch(t *testing.T) {
	ambiguous := func(r *launchRig) launchMark {
		return launchMark{Caller: testLauncherAccount, State: launchAmbiguous, At: r.now, Nonce: "dead"}
	}
	pastLease := func(r *launchRig) launchMark {
		return launchMark{Caller: testLauncherAccount, State: launchStarting, At: r.now.Add(-launchMarkLease - time.Second), Nonce: "dead"}
	}
	claimed := func(rec *identitywire.Record) { rec.Claimed.Account = testJobSA }
	for _, tc := range []struct {
		name   string
		mark   func(*launchRig) launchMark
		record any
		status int
		code   string
	}{
		{"ambiguous, claimed", ambiguous, claimed, StatusRequestRefused, identitywire.LaunchLaunched},
		{"past its lease, claimed", pastLease, claimed, StatusRequestRefused, identitywire.LaunchLaunched},
		{"ambiguous, registered", ambiguous, func(rec *identitywire.Record) { rec.JobID = testJobID }, StatusRequestRefused, identitywire.LaunchLaunched},
		{"ambiguous, unclaimed", ambiguous, func(*identitywire.Record) {}, StatusUnavailable, identitywire.LaunchUnknown},
		{"ambiguous, no record", ambiguous, nil, StatusUnavailable, identitywire.LaunchUnknown},
		{"ambiguous, unreadable record", ambiguous, "stray", StatusUnavailable, ErrorStateUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLaunchRig(t)
			r.served(t)
			if err := marksOf(t, r.store).CreateLaunchMark(context.Background(), r.slug, r.run, tc.mark(r)); err != nil {
				t.Fatal(err)
			}
			switch rec := tc.record.(type) {
			case func(*identitywire.Record):
				full := identitywire.Record{Caller: testLauncherAccount, Class: identitywire.ClassPerson, At: r.now,
					Claims: token.Claims{Slug: r.slug, Run: r.run, Repo: testRepo}}
				rec(&full)
				r.db.Set(identitywire.PathRecord(r.slug, r.run), full)
			case string:
				r.db.Set(identitywire.PathRecord(r.slug, r.run), rec)
			}
			before, _ := r.mark(t)
			node := fmt.Sprint(r.db.Value(identitywire.PathRecord(r.slug, r.run)))
			r.holds.global = true
			r.answered(t, r.launcherToken(), r.ask(), tc.status, tc.code)
			if after, _ := r.mark(t); after != before || len(r.be.launches()) != 0 || fmt.Sprint(r.db.Value(identitywire.PathRecord(r.slug, r.run))) != node {
				t.Errorf("the mark went from %+v to %+v over %d starts, or the record changed", before, after, len(r.be.launches()))
			}
		})
	}
}

// A service wired with no hold reader refuses as an outage.
func TestHoldUnwiredRefuses(t *testing.T) {
	r := newLaunchRig(t, func(_ *svc, cfg *Config) { cfg.Holds = nil })
	r.served(t)
	r.answered(t, r.launcherToken(), r.ask(), StatusUnavailable, ErrorStateUnavailable)
	r.nothingStarted(t)
}

func TestHoldRefusesTheSlipGrant(t *testing.T) {
	s := pausedWith(t, -time.Minute)
	designatePools(t, &recordingPools{pool: "cascade"})
	asks := map[string]struct{ body, tok string }{
		"first launch": {grantBody(t, s.slug, s.run, testJobSA, 3600), s.launcherToken()},
		"resume":       {resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.orchestratorToken()},
	}
	for name, a := range asks {
		check := func(t *testing.T, answer func(*testing.T, *svc, int, int, []byte)) {
			before := s.audit.Len()
			resp, body := s.grantAs(t, a.body, a.tok)
			answer(t, s.svc, before, resp.StatusCode, body)
			if ids := s.slipIDs(t); len(ids) != 0 {
				t.Errorf("a held grant wrote %v", ids)
			}
			if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
				t.Errorf("a held grant used up the pause for %q", rec.ResumedBy)
			}
		}
		for scope, set := range holdScopes(s.svc) {
			t.Run(name+" "+scope, func(t *testing.T) {
				set(true)
				defer set(false)
				check(t, wantHeld)
			})
		}
		t.Run(name+" unread", func(t *testing.T) {
			s.holds.err = errors.New("unread")
			defer func() { s.holds.err = nil }()
			check(t, wantHoldUnread)
		})
	}
	for name, a := range asks {
		if resp, body := s.grantAs(t, a.body, a.tok); resp.StatusCode != http.StatusOK {
			t.Errorf("%s after the hold is answered %d: %s", name, resp.StatusCode, body)
		}
	}
	// The pause is this run's now, and a second ask for it still waits.
	s.holds.global = true
	before := s.audit.Len()
	resp, body := s.grantAs(t, asks["resume"].body, asks["resume"].tok)
	wantHeld(t, s.svc, before, resp.StatusCode, body)
	if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != resumedRunForTest {
		t.Errorf("a held second ask left the pause to %q", rec.ResumedBy)
	}
}

func TestHoldRefusesThePersonsResume(t *testing.T) {
	s := pausedWith(t, -time.Minute)
	designatePools(t, &recordingPools{pool: "cascade"})
	ask := resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume)
	check := func(t *testing.T, answer func(*testing.T, *svc, int, int, []byte)) {
		before := s.audit.Len()
		resp, body := s.resumeAs(t, ask, s.launcherToken())
		answer(t, s.svc, before, resp.StatusCode, body)
		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" || len(s.slipIDs(t)) != 0 {
			t.Errorf("a held resume marked the pause %q or wrote %v", rec.ResumedBy, s.slipIDs(t))
		}
	}
	for name, set := range holdScopes(s.svc) {
		t.Run(name, func(t *testing.T) {
			set(true)
			defer set(false)
			check(t, wantHeld)
		})
	}
	s.holds.err = errors.New("unread")
	check(t, wantHoldUnread)
	s.holds.err = nil
	s.resumeAnswerOK(t, s.launcherToken(), ask)

	// The mark is this run's now, and a second ask for it still waits.
	s.holds.global = true
	before := s.audit.Len()
	resp, body := s.resumeAs(t, ask, s.launcherToken())
	wantHeld(t, s.svc, before, resp.StatusCode, body)
	if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != resumedRunForTest {
		t.Errorf("a held second ask left the pause to %q", rec.ResumedBy)
	}
}

func TestHoldRefusesTheTicket(t *testing.T) {
	f := newTickets(t)
	asks := map[string]identitywire.TicketRequest{
		"cloud": f.goodAsk(),
		"local": f.localAsk("all"),
	}
	post := func(t *testing.T, ask identitywire.TicketRequest) (int, []byte, int) {
		before := f.audit.Len()
		rec, body := f.ask(t, f.person(testLauncherAccount), ask)
		return rec.Code, body, before
	}
	for name, ask := range asks {
		for scope, set := range holdScopes(f.svc) {
			t.Run(name+" "+scope, func(t *testing.T) {
				set(true)
				defer set(false)
				code, body, before := post(t, ask)
				wantHeld(t, f.svc, before, code, body)
				f.nothingWritten(t)
			})
		}
	}
	f.holds.err = errors.New("unread")
	code, body, before := post(t, asks["cloud"])
	wantHoldUnread(t, f.svc, before, code, body)
	f.nothingWritten(t)
	f.holds.err = nil
	for name, ask := range asks {
		if code, body, _ := post(t, ask); code != http.StatusOK {
			t.Errorf("%s after the hold is answered %d: %s", name, code, body)
		}
	}
}

func TestHoldLetsAGrantedResumeStart(t *testing.T) {
	ticket := func(r *ticketRig) (int, []byte, int) {
		a := r.resumeTicket()
		a.Job = testJobName
		before := r.audit.Len()
		resp, body := r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, a), r.launcherToken())
		return resp.StatusCode, body, before
	}
	rig := func(t *testing.T, by string) *ticketRig {
		r := newTicketRig(t, false)
		// With no context repositories the hold alone reads whose the pause is.
		r.db.Set(identitywire.PathRecord(r.slug, resumedRun), nil)
		r.putPause(t, func(p *creds.Pause) { p.ResumedBy = by })
		r.holds.repos[r.slug] = true
		return r
	}
	run := newTicketRig(t, false).run

	t.Run("start, marked for this run", func(t *testing.T) {
		for _, who := range []string{"a person", "the orchestrator"} {
			r := rig(t, run)
			a := r.resumeAsks()[who]
			r.launched(t, a.bearer, a.req)
		}
	})
	t.Run("ticket, marked for this run", func(t *testing.T) {
		if code, body, _ := ticket(rig(t, run)); code != http.StatusOK {
			t.Errorf("a granted resume's ticket is answered %d: %s", code, body)
		}
	})
	for name, by := range map[string]string{"another run": "20260101-000000-ffff", "no run": ""} {
		t.Run("marked for "+name, func(t *testing.T) {
			r := rig(t, by)
			for _, a := range r.resumeAsks() {
				before := r.audit.Len()
				resp, body := r.post(t, a.bearer, a.req)
				wantHeld(t, r.svc, before, resp.StatusCode, body)
			}
			code, body, before := ticket(r)
			wantHeld(t, r.svc, before, code, body)
			r.nothingStarted(t)
		})
	}
	t.Run("a pause that does not exist", func(t *testing.T) {
		r := rig(t, run)
		r.db.Set(creds.PathPause(r.slug, resumedRun), nil)
		for _, a := range r.resumeAsks() {
			before := r.audit.Len()
			resp, body := r.post(t, a.bearer, a.req)
			wantHeld(t, r.svc, before, resp.StatusCode, body)
		}
		code, body, before := ticket(r)
		wantHeld(t, r.svc, before, code, body)
		r.nothingStarted(t)
		// A pause nobody wrote is marked for no run, which is no run's grant.
		if held, err := r.server.launchHeld(t.Context(), r.slug, "", resumedRun); err != nil || !held {
			t.Errorf("a resume of no pause for no run: held %v, %v", held, err)
		}
	})
	t.Run("a pause that cannot be read", func(t *testing.T) {
		r := rig(t, run)
		r.putPause(t, func(p *creds.Pause) { p.Chain = "" })
		a := r.resumeAsks()["a person"]
		before := r.audit.Len()
		resp, body := r.post(t, a.bearer, a.req)
		wantHoldUnread(t, r.svc, before, resp.StatusCode, body)
		code, body, before := ticket(r)
		wantHoldUnread(t, r.svc, before, code, body)
		r.nothingStarted(t)
	})
	t.Run("a task that names no run id", func(t *testing.T) {
		r := rig(t, run)
		r.putResumeSlip(t, "slipbad", "../x")
		r.putResumeTask("../x")
		a := r.ask()
		a.Slip = "slipbad"
		before := r.audit.Len()
		resp, body := r.post(t, r.launcherToken(), a)
		wantHeld(t, r.svc, before, resp.StatusCode, body)
		r.nothingStarted(t)
	})
}

func TestHoldLeavesARunInProgress(t *testing.T) {
	t.Run("a ticket claim", func(t *testing.T) {
		r := newLaunchRig(t)
		r.served(t)
		r.launched(t, r.launcherToken(), r.ask())
		r.holds.global = true
		ticket := envOf(r.be.launches()[0])[identitywire.TicketEnv]
		if resp, body := r.claim(t, ticket, testNonce, r.asAccount(ProfileJobAccount(testFirebase), false)); resp.StatusCode != http.StatusOK {
			t.Errorf("a launched run's claim is answered %d: %s", resp.StatusCode, body)
		}
	})
	t.Run("a slip claim and a model call", func(t *testing.T) {
		s := newSlips(t, testLauncherAccount)
		slip := s.grantOK(t, grantBody(t, s.slug, s.run, testJobSA, 3600)).Slip
		s.holds.global, s.holds.repos[s.slug] = true, true
		s.claimOK(t, slip, claimBody(t, ""))
		if resp, body := s.call(t, callBody("held")); resp.StatusCode != http.StatusOK {
			t.Errorf("a running run's model call is answered %d: %s", resp.StatusCode, body)
		}
	})
}

// The real reader over the real node: it honours the service's own clock, and
// nothing a person wrote there leaves the service.
func TestHoldAnswerCarriesNoPersonText(t *testing.T) {
	r := newLaunchRig(t, func(_ *svc, cfg *Config) { cfg.Holds = RTDBHolds{DB: cfg.DB.(*rtdb.Client)} })
	r.served(t)
	h := budget.Hold{On: true, By: "dana", Reason: "secret plan", Until: r.now.Add(time.Minute).UnixMilli()}
	ticket := r.identityE2E.ask()
	posts := map[string]func() (*http.Response, []byte){
		"probe": func() (*http.Response, []byte) {
			return r.post(t, r.launcherToken(), identitywire.LaunchRequest{Probe: true, Slug: r.slug})
		},
		"start": func() (*http.Response, []byte) { return r.post(t, r.launcherToken(), r.ask()) },
		"slip": func() (*http.Response, []byte) {
			return r.identityE2E.post(t, SlipPath, grantBody(t, r.slug, r.run, testJobSA, 3600), r.launcherToken())
		},
		"resume": func() (*http.Response, []byte) {
			return r.identityE2E.post(t, PauseResumePath, resumeBody(t, r.slug, r.run, resumedRun), r.launcherToken())
		},
		"ticket": func() (*http.Response, []byte) {
			return r.identityE2E.post(t, identitywire.TicketPath, mustBody(t, ticket), r.launcherToken())
		},
	}
	for _, path := range []string{budget.PathHoldGlobal, budget.PathHoldRepo(r.slug)} {
		r.db.Set(path, h)
		for name, post := range posts {
			t.Run(path+" "+name, func(t *testing.T) {
				before := r.audit.Len()
				resp, body := post()
				wantHeld(t, r.svc, before, resp.StatusCode, body)
				for where, text := range map[string]string{"answer": string(body), "audit": r.audit.String(), "log": r.logs.String()} {
					if strings.Contains(text, "dana") || strings.Contains(text, "secret plan") {
						t.Errorf("the %s carries what a person wrote: %s", where, text)
					}
				}
			})
		}
		r.db.Set(path, nil)
	}
	r.nothingStarted(t)

	h.Until = r.now.UnixMilli()
	r.db.Set(budget.PathHoldGlobal, h)
	r.launched(t, r.launcherToken(), r.ask())
	if held, err := (RTDBHolds{DB: r.server.cfg.DB.(*rtdb.Client)}).Held(context.Background(), "", r.now.Add(-time.Second)); err != nil || !held {
		t.Errorf("before its end, with no repository: held %v, %v", held, err)
	}
}
