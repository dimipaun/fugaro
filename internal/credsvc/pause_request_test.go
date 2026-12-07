package credsvc

// PR22's service half: the route a run's launcher asks it to pause through, and
// the /pause that honours the request (docs/model-credentials-routing,
// contract-pause, the launcher's own pause).
//
// Two things are pinned here and they are the two halves of one rule. The route
// records the LAUNCHER's own act — the principal this service verified and the
// instant that launcher asked its run back at — and the request survives the
// call, because the run meets it minutes later and Cloud Run may scale to zero
// in between. The /pause then honours it against the slip the run itself
// presents, which is the launcher this service recorded for THAT run (R7, R8):
// a request from another principal is refused, so a stranger's ask ends a run
// as a credential-starved one rather than parking somebody else's chain.
//
// Every refusal after the caller is verified writes exactly one audit line of
// the pause request's own purpose, naming the run and the repository it is
// about when they are known and no credential and no job, and no value of the
// call's. A success writes no audit line at all: the act touches no bundle
// entry, which is the shape PurposePauseRequest has.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// anotherLauncherAccount is a second PERSON on the fixture's roster: an address
// the launcher class admits, whose token carries another account id, so the
// principal it verifies to is not the fixture run's launcher's.
const anotherLauncherAccount = "launcher-2@example.invalid"

// pauseRequestRecordedRun is the run a request case is about.
const pauseRequestRecordedRun = "20261120-090000-abcd"

// pauseRequestBody is the route's own body: the repository, the run and the
// instant the launcher wants it back at.
func pauseRequestBody(t *testing.T, slug, run string, resumeAt int64) string {
	t.Helper()
	return mustBody(t, PauseRequestCall{Slug: slug, Run: run, ResumeAt: resumeAt})
}

// requestAs sends one pause-request call as the caller holding tok.
func (s *pauses) requestAs(t *testing.T, body, tok string) (*http.Response, []byte) {
	t.Helper()
	return s.slipPost(t, PauseRequestPath, body, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
	})
}

// requestOK is a launcher's own request, failing the test on a refusal.
func (s *pauses) requestOK(t *testing.T, slug, run string, resumeAt int64) {
	t.Helper()
	resp, body := s.requestAs(t, pauseRequestBody(t, slug, run, resumeAt), s.launcherToken())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the request is answered %d, want 200: %s", resp.StatusCode, body)
	}
}

// request reads a request back through the store the service wrote it with,
// which is what the later /pause reads it from.
func (s *pauses) request(t *testing.T, slug, run string) (creds.PauseRequest, bool) {
	t.Helper()
	rec, found, err := s.store.PauseRequest(context.Background(), slug, run)
	if err != nil {
		t.Fatalf("reading the pause request of %s/%s back: %v", slug, run, err)
	}
	return rec, found
}

// wantOneRequestLine holds a refusal to the rule every refusal of this service
// is held to (C1.13): exactly one audit line, of the pause request's own
// purpose, naming the caller it was verified for, the run and the repository
// when they are known, and no credential and no job.
func wantOneRequestLine(t *testing.T, s *pauses, before int, status, caller, run, repository string) {
	t.Helper()
	lines := parseAuditLines(t, s.audit.String()[before:])
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit line(s), want exactly one", len(lines))
	}
	wantSlipLine(t, lines[0], PurposePauseRequest, status, map[string]any{
		"run": run, "repository": repository, "caller": caller,
		"job": "", "credential": "", "tier": "",
	})
}

// TestALauncherAsksItsRunToPause is PR22's service red step: a launcher's own
// token records the request — the principal the service verified and the
// instant the launcher named — and the answer carries no member, because
// everything a resume needs is the service's own record of the RUN's later
// call. A success writes no audit line: the act issues no credential and reads
// no bundle entry (PurposePauseRequest).
func TestALauncherAsksItsRunToPause(t *testing.T) {
	s := newPauses(t, nil)
	at := s.now.Add(90 * time.Minute)
	before := s.audit.Len()

	s.requestOK(t, s.slug, pauseRequestRecordedRun, at.UnixMilli())

	rec, found := s.request(t, s.slug, pauseRequestRecordedRun)
	if !found {
		t.Fatal("the request is not in the store: the run meets it minutes later, through the same store, after this service may have scaled to zero")
	}
	if rec.Launcher != personLauncher {
		t.Errorf("the request's launcher is %+v, want the principal this service verified, %+v", rec.Launcher, personLauncher)
	}
	if rec.ResumeAt != at.UnixMilli() {
		t.Errorf("the request's instant is %d, want the launcher's own figure %d", rec.ResumeAt, at.UnixMilli())
	}
	if got := s.audit.String()[before:]; got != "" {
		t.Errorf("a recorded request wrote %q, want no audit line: the act issues no credential", got)
	}
	// A second request for the same run replaces the first: one launcher who
	// changed their mind, and one run answers one request however often it was
	// asked.
	later := s.now.Add(2 * time.Hour).UnixMilli()
	s.requestOK(t, s.slug, pauseRequestRecordedRun, later)
	if again, _ := s.request(t, s.slug, pauseRequestRecordedRun); again.ResumeAt != later {
		t.Errorf("the second request left the instant at %d, want %d", again.ResumeAt, later)
	}
}

// TestThePauseHonoursTheLaunchersRequest is the other half of PR22's red step,
// end to end inside the service: the launcher asks, the run reports its own
// pause, and the pause is recorded with the LAUNCHER's instant and marked as
// the launcher's own.
//
// The instant is the launcher's and not the service's, which is what the near
// instant below pins: it is closer than min_pause, so a service that applied
// its own decision to the request would move it out to half an hour. The node
// is what the orchestrator resumes from, so the two facts a view reads — the
// instant and the reason — are asserted there as well as in the record.
func TestThePauseHonoursTheLaunchersRequest(t *testing.T) {
	s := newPauses(t, nil) // defaults: wait_in_job 5m, min_pause 30m, max_pause 6h
	sl := s.claimedSlip(t, 3600, testSlipCredential)
	at := s.now.Add(10 * time.Minute)
	s.requestOK(t, s.slug, s.run, at.UnixMilli())

	resp, body := s.pauseCall(t, sl)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the run's own report is answered %d, want 200: %s", resp.StatusCode, body)
	}

	rec, found := s.record(t, s.slug, s.run)
	if !found {
		t.Fatal("the pause left no record")
	}
	if rec.ResumeAt != at.UnixMilli() {
		t.Errorf("the record's resume instant is %d, want the launcher's own %d: a request is not the service's decision, so min_pause does not move it",
			rec.ResumeAt, at.UnixMilli())
	}
	if rec.Launcher != personLauncher {
		t.Errorf("the record's launcher is %+v, want the run's slip launcher %+v", rec.Launcher, personLauncher)
	}
	if rec.PausedSeconds != int64(10*time.Minute/time.Second) {
		t.Errorf("the chain is charged %d seconds, want the distance to the launcher's instant (600)", rec.PausedSeconds)
	}
	if rec.Why != "" {
		t.Errorf("the record carries the cause %q, want none: no credential was refused", rec.Why)
	}

	n, ok := s.node(t, s.slug, s.run)
	if !ok {
		t.Fatal("the pause wrote no node: nothing would resume this run")
	}
	if n.Reason != runstore.PauseReasonRequested {
		t.Errorf("the node's reason is %q, want %q: a view draws the launcher's own pause apart from a refusal's by this member", n.Reason, runstore.PauseReasonRequested)
	}
	if n.ResumeAt != at.UnixMilli() || n.Why != "" {
		t.Errorf("the node is %+v, want the launcher's instant %d and no cause", n, at.UnixMilli())
	}

	// The request has been answered, so it is gone: a second /pause is honoured
	// from the record (which refuses it), and a run that resumes and pauses
	// again never meets a stale request.
	if _, found := s.request(t, s.slug, s.run); found {
		t.Error("the request survived the pause it asked for: the run that answered it would meet it again")
	}
	// And the refused second report leaves the record where it was.
	resp, body = s.pauseCall(t, sl)
	wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)
	if again, _ := s.record(t, s.slug, s.run); again.ResumeAt != rec.ResumeAt {
		t.Errorf("a second report moved the record: %+v, want %+v", again, rec)
	}
}

// TestAPauseRequestFromAnotherLauncherIsRefused is PR22's "a different
// principal is refused", read at the one place the run's own launcher is in
// hand. The route cannot compare the caller with the run's launcher — it has no
// index of runs (D143) — so the comparison is made here, against the slip the
// run's own call presents, and a mismatch ends the run as a credential-starved
// one rather than parking a chain for somebody who did not launch it.
func TestAPauseRequestFromAnotherLauncherIsRefused(t *testing.T) {
	s := newPauses(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.LauncherAccounts = []string{testLauncherAccount, anotherLauncherAccount}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("the fixture's classes cannot be configured: %v", err)
		}
		cfg.Auth, s.auth = a, a
	})
	sl := s.claimedSlip(t, 3600, testSlipCredential)
	at := s.now.Add(time.Hour)

	// Another person's request, verifiable and recorded: the other account id is
	// what the launcher class answers with, so the principal it verifies to is
	// not this run's.
	other := s.launcherToken(func(c map[string]any) {
		c["email"] = anotherLauncherAccount
		c["sub"] = otherLauncherSub
	})
	resp, body := s.requestAs(t, pauseRequestBody(t, s.slug, s.run, at.UnixMilli()), other)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the second launcher's request is answered %d: %s", resp.StatusCode, body)
	}
	if rec, _ := s.request(t, s.slug, s.run); rec.Launcher.ID != otherLauncherSub {
		t.Fatalf("the request's launcher is %+v, want the second launcher %q", rec.Launcher, otherLauncherSub)
	}

	resp, body = s.pauseCall(t, sl)
	wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)
	if _, found := s.record(t, s.slug, s.run); found {
		t.Error("a stranger's ask paused the run: the pause is resumed as the launcher whose run it is")
	}
	if _, ok := s.node(t, s.slug, s.run); ok {
		t.Error("a stranger's ask wrote a node")
	}
	if _, found := s.request(t, s.slug, s.run); !found {
		t.Error("the refused pause dropped a request it did not answer")
	}
}

// TestThePauseRequestBodyIsStrict is the route's body: the three names it
// carries, held to the shapes the paths and the node are safe against, and
// nothing else — a body naming a principal is a request of a shape this route
// does not have, because the principal is the one the service verified.
func TestThePauseRequestBodyIsStrict(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"no repository", `{"run":"` + pauseRequestRecordedRun + `","resume_at":1800000000000}`},
		{"a repository of two segments", `{"slug":"a/b","run":"` + pauseRequestRecordedRun + `","resume_at":1800000000000}`},
		{"no run", `{"slug":"repo","resume_at":1800000000000}`},
		{"a run id of another grammar", `{"slug":"repo","run":"not a run","resume_at":1800000000000}`},
		{"no instant", `{"slug":"repo","run":"` + pauseRequestRecordedRun + `"}`},
		{"an instant of another shape", `{"slug":"repo","run":"` + pauseRequestRecordedRun + `","resume_at":"tomorrow"}`},
		{"a principal the body would name", `{"slug":"repo","run":"` + pauseRequestRecordedRun + `","resume_at":1800000000000,"principal":"someone"}`},
		{"not one object", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPauses(t, nil)
			before := s.audit.Len()
			resp, body := s.requestAs(t, tc.body, s.launcherToken())
			wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)
			// The body is refused before the run and the repository are known, so
			// the line carries neither.
			wantOneRequestLine(t, s, before, ErrorRequestRefused, testLauncherAccount, "", "")
			if _, found := s.request(t, "repo", pauseRequestRecordedRun); found {
				t.Error("a refused body was recorded anyway")
			}
		})
	}
}

// TestAPauseRequestWithNoOrchestratorIsRefused is D3186 read forward: an
// installation with no resident orchestrator resumes nothing, so a request
// recorded here would be a run suspended for good. It is refused at the route,
// where the person who typed the command is reading, and never at the /pause
// that would end the run for it.
func TestAPauseRequestWithNoOrchestratorIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		off     func(*pauses)
		caller  func(*pauses) string
		account string
	}{
		{name: "the installation runs no orchestrator", off: func(s *pauses) {
			s.withoutOrchestrator()
		}, caller: func(s *pauses) string { return s.launcherToken() }, account: testLauncherAccount},
		{name: "a service account asks", caller: func(s *pauses) string { return s.orchestratorToken() }, account: testOrchestratorSA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPauses(t, nil)
			if tc.off != nil {
				tc.off(s)
			}
			before := s.audit.Len()
			at := s.now.Add(time.Hour)
			resp, body := s.requestAs(t, pauseRequestBody(t, s.slug, pauseRequestRecordedRun, at.UnixMilli()), tc.caller(s))
			wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

			if _, found := s.request(t, s.slug, pauseRequestRecordedRun); found {
				t.Error("a refused request was recorded: the run would suspend itself against a pause nothing resumes")
			}
			wantOneRequestLine(t, s, before, ErrorRequestRefused, tc.account, pauseRequestRecordedRun, s.slug)
		})
	}
}

// TestAPauseRequestAlreadyPastIsRefused: the instant the pause is asked for at
// is the whole of what the request means, so one that is not in the future is
// refused where the clock is — at the route, while a person is still reading —
// rather than at the /pause minutes later.
func TestAPauseRequestAlreadyPastIsRefused(t *testing.T) {
	s := newPauses(t, nil)
	for _, at := range []time.Time{s.now, s.now.Add(-time.Minute)} {
		before := s.audit.Len()
		resp, body := s.requestAs(t, pauseRequestBody(t, s.slug, pauseRequestRecordedRun, at.UnixMilli()), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)
		if _, found := s.request(t, s.slug, pauseRequestRecordedRun); found {
			t.Errorf("a request for %s was recorded: the run would be resumed at once or never", at)
		}
		wantOneRequestLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pauseRequestRecordedRun, s.slug)
	}
}

// TestAPauseRequestWithARunIdentityIsRefused: the route is the LAUNCHER
// class's, and a launcher holds no run identity — it presents its own Google ID
// token and the run it asks about is one it launched — so a call carrying one
// is a call of a shape this route does not have.
func TestAPauseRequestWithARunIdentityIsRefused(t *testing.T) {
	s := newPauses(t, nil)
	before := s.audit.Len()
	at := s.now.Add(time.Hour)
	resp, body := s.slipPost(t, PauseRequestPath, pauseRequestBody(t, s.slug, s.run, at.UnixMilli()),
		s.launcherBearer(), func(r *http.Request) {
			r.Header.Set(HeaderRunIdentity, s.run)
		})
	wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

	if _, found := s.request(t, s.slug, s.run); found {
		t.Error("a call presenting a run identity recorded a request")
	}
	wantOneRequestLine(t, s, before, ErrorRequestRefused, testLauncherAccount, "", "")
}

// TestAPauseRequestNobodyIsVerifiedForIsUnverified: a call with no bearer at
// all is refused before any caller was verified, which is the one refusal on
// this route with no line to write.
func TestAPauseRequestNobodyIsVerifiedForIsUnverified(t *testing.T) {
	s := newPauses(t, nil)
	before := s.audit.Len()
	at := s.now.Add(time.Hour)
	resp, body := s.slipPost(t, PauseRequestPath, pauseRequestBody(t, s.slug, s.run, at.UnixMilli()))
	wantRefusal(t, resp, body, StatusUnverified, ErrorUnverifiedJobIdentity)
	if got := s.audit.String()[before:]; got != "" {
		t.Errorf("a call refused before its caller was verified wrote %q, want no line", got)
	}
}

// TestAPauseRequestOfAStoppedRepositoryIsRefused is the designation route's own
// rule read forward: an operator who stopped the service stopped what it
// decides, and suspending a run is a decision.
func TestAPauseRequestOfAStoppedRepositoryIsRefused(t *testing.T) {
	s := newPauses(t, nil)
	s.kills.repos[s.slug] = true
	before := s.audit.Len()
	at := s.now.Add(time.Hour)
	resp, body := s.requestAs(t, pauseRequestBody(t, s.slug, pauseRequestRecordedRun, at.UnixMilli()), s.launcherToken())
	wantRefusal(t, resp, body, StatusUnavailable, ErrorStateUnavailable)

	if _, found := s.request(t, s.slug, pauseRequestRecordedRun); found {
		t.Error("a stopped service recorded a request")
	}
	wantOneRequestLine(t, s, before, ErrorStateUnavailable, testLauncherAccount, pauseRequestRecordedRun, s.slug)
}

// TestAnAnsweredPauseIsNotARequestedOne: a run the service answered `pause`
// because a credential ran out pauses as it always did, with the service's own
// instant and no reason on the node (D3186's pause) — a pending request of
// somebody's must not turn that into the launcher's own. The answer wins: the
// run is suspending because no credential is usable, and the record says so.
func TestAnAnsweredPauseIsNotARequestedOne(t *testing.T) {
	s := newPauses(t, nil)
	sl := s.claimedSlip(t, 3600, testSlipCredential)
	// A request is pending, and the service answers an exhausted pause anyway.
	s.requestOK(t, s.slug, s.run, s.now.Add(3*time.Hour).UnixMilli())
	reset := s.now.Add(2 * time.Hour)
	if a, _ := s.answerPause(t, "", reset); a != runstore.ActionPause {
		t.Fatalf("the fixture means to be answered a pause, got %q", a)
	}

	resp, body := s.pauseCall(t, sl)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the run's own report is answered %d, want 200: %s", resp.StatusCode, body)
	}
	rec, _ := s.record(t, s.slug, s.run)
	if rec.ResumeAt != reset.UnixMilli() {
		t.Errorf("the record's instant is %d, want the service's own decision %d", rec.ResumeAt, reset.UnixMilli())
	}
	n, ok := s.node(t, s.slug, s.run)
	if !ok {
		t.Fatal("the pause wrote no node")
	}
	if n.Reason != "" {
		t.Errorf("the node carries reason %q, want none: this pause is a refused credential's and not the launcher's ask", n.Reason)
	}
	// The pending request is untouched: this run's pause was not honoured from
	// it, and a later report of a pause that IS the request's must still find it.
	if _, found := s.request(t, s.slug, s.run); !found {
		t.Error("an answered pause dropped a request it did not honour")
	}
}

// TestAnUnreadableRequestRefusesThePause: a request the store cannot read is
// not "no request" — the run would end as a credential-starved one, which is
// the safe direction — and the failure is one line in the service's own log. A
// request carrying a value the contract cannot place is the same refusal.
func TestAnUnreadableRequestRefusesThePause(t *testing.T) {
	s := newPauses(t, nil)
	sl := s.claimedSlip(t, 3600, testSlipCredential)
	// A request written under the run's own path with a member this release
	// does not model: the strict decoder refuses it rather than dropping the
	// instant nobody would read.
	raw := json.RawMessage(`{"launcher":{"kind":"person","id":"` + testLauncherSub + `"},"resume_at":1800000000000,"tier":"paid"}`)
	s.db.Set(creds.PathPauseRequest(s.slug, s.run), raw)

	resp, body := s.pauseCall(t, sl)
	wantRefusal(t, resp, body, StatusUnavailable, ErrorStateUnavailable)
	if _, found := s.record(t, s.slug, s.run); found {
		t.Error("a pause was recorded from a request this release cannot read")
	}
}

// TestAPauseRequestNamesNoValue pins the route's refusals and its line to the
// contract's no-echo rule: the sentences name the field or the fact and never a
// value of the call's, and the recorded line carries names alone.
func TestAPauseRequestNamesNoValue(t *testing.T) {
	for _, sentence := range []string{
		pauseRequestNoRunIdentity, pauseRequestNoOrchestrator, pauseRequestLauncherIsMachine,
		pauseRequestInstantPast, pauseRequestNoStore, pauseRequestUnwritten,
	} {
		if strings.ContainsAny(sentence, "0123456789") {
			t.Errorf("the refusal %q carries a figure, and a refusal names a field and never its content", sentence)
		}
		if len(sentence) > 200 {
			t.Errorf("the refusal %q is %d characters, longer than a person reads at a terminal", sentence, len(sentence))
		}
	}
	// The purpose is one an operator greps and one the auditor admits: a line
	// under a purpose that is not in the vocabulary is refused, which would be
	// a route whose every refusal goes unrecorded.
	if !ValidPurpose(PurposePauseRequest) {
		t.Errorf("PurposePauseRequest %q is not a purpose this service records an act under", PurposePauseRequest)
	}
}
