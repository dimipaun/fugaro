package credsvc

// PR10's service half: the route a paused run's launcher cancels its pause
// through (docs/model-credentials-routing, contract-pause "Cancelling", D3197).
//
// What the route is held to is one sentence: the launcher's own act, and
// nobody else's. The service has no admin surface (D143), so it cannot tell a
// project admin from anyone else, and the plan gives an admin no way to cancel
// another person's pause — the caller is verified against the launcher the
// SERVICE ITSELF recorded for that run's pause (R8), which is the principal its
// own slip named and never the run's word about itself.
//
// Every refusal after the caller is verified writes exactly one audit line of
// the pause cancel's own purpose, carrying the run and the repository it is
// about and no credential and no job, and no value of the call's.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// otherLauncherSub is a second person on the fixture's roster: a launcher whose
// token verifies, and whose principal is not the pause's own.
const otherLauncherSub = "104329501182774832336"

// cancelBody is the route's own body: the repository and the run whose pause is
// cancelled.
func cancelBody(t *testing.T, slug, run string) string {
	t.Helper()
	return mustBody(t, PauseCancelRequest{Slug: slug, Run: run})
}

// cancelAs sends one cancel call as the caller holding tok.
func (s *pauses) cancelAs(t *testing.T, body, tok string) (*http.Response, []byte) {
	t.Helper()
	return s.slipPost(t, PauseCancelPath, body, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
	})
}

// cancelOK is the launcher's own cancel, failing the test on a refusal.
func (s *pauses) cancelOK(t *testing.T, slug, run string) {
	t.Helper()
	resp, body := s.cancelAs(t, cancelBody(t, slug, run), s.launcherToken())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the cancel is answered %d, want 200: %s", resp.StatusCode, body)
	}
}

// wantOneCancelLine holds a refusal to the rule every refusal of this service is
// held to (C1.13): exactly one audit line, of the cancel's own purpose, naming
// the caller it was verified for, the run and the repository it is about, and no
// credential and no job.
func wantOneCancelLine(t *testing.T, s *pauses, before int, status, caller, run, repository string) {
	t.Helper()
	lines := parseAuditLines(t, s.audit.String()[before:])
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit line(s), want exactly one", len(lines))
	}
	wantSlipLine(t, lines[0], PurposePauseCancel, status, map[string]any{
		"run": run, "repository": repository, "caller": caller,
		"job": "", "credential": "", "tier": "",
	})
}

// TestOnlyTheLauncherCancelsAPause is PR10's service test: the launcher whose
// run paused may cancel its pause, and a caller whose principal is another's is
// refused — the orchestrator's own token and a second launcher's alike, which is
// what "an admin does not cancel another person's pause" comes to where the
// service has no admin surface at all (D143, D3197).
//
// The mark is the record AND the node: the record is what a resume grant reads
// and is refused on, and the node is the gate the resident orchestrator's tick
// reads.
func TestOnlyTheLauncherCancelsAPause(t *testing.T) {
	const pausedRun = "20261120-090000-abcd"

	// paused is the fixture with one run's pause recorded as the service would
	// have recorded it: the launcher is the fixture's person, and the instant is
	// one a resume would otherwise be granted at.
	paused := func(t *testing.T) *pauses {
		t.Helper()
		s := newPauses(t, nil)
		s.writePause(t, s.slug, pausedRun, creds.Pause{
			Launcher: personLauncher, Pool: "team", Chain: pausedRun,
			ResumeAt: s.now.Add(time.Hour).UnixMilli(), PausedSeconds: 1800,
		})
		return s
	}

	t.Run("the launcher's own cancel marks the pause and its node", func(t *testing.T) {
		s := paused(t)
		s.cancelOK(t, s.slug, pausedRun)

		rec, found := s.record(t, s.slug, pausedRun)
		if !found {
			t.Fatal("the cancel left no record: the mark is what a resume is refused on")
		}
		if !rec.Cancelled {
			t.Error("the record is not marked cancelled, so a resume would still be granted")
		}
		if rec.ResumedBy != "" {
			t.Errorf("the cancel marked the pause resumed by %q", rec.ResumedBy)
		}
		if rec.Launcher != personLauncher || rec.Chain != pausedRun {
			t.Errorf("the cancel rewrote the record: %+v", rec)
		}

		n, ok := s.node(t, s.slug, pausedRun)
		if !ok {
			t.Fatal("the cancel wrote no node: the orchestrator's tick would still resume this run")
		}
		if !n.Cancelled {
			t.Error("the node is not marked cancelled")
		}
		// The node is rebuilt from the record and not patched, so the two cannot
		// disagree about the pause the mark is set on.
		if n.Launcher != rec.Launcher.ID || n.Pool != rec.Pool || n.Chain != rec.Chain ||
			n.ResumeAt != rec.ResumeAt || int64(n.PausedSeconds) != rec.PausedSeconds {
			t.Errorf("the node and the record disagree: node %+v, record %+v", n, rec)
		}

		// A cancel is idempotent: a caller that lost the answer to its own call
		// may ask again, and the mark set twice is the mark.
		s.cancelOK(t, s.slug, pausedRun)
		if again, _ := s.record(t, s.slug, pausedRun); !again.Cancelled || again.ResumedBy != "" {
			t.Errorf("a second cancel moved the record: %+v", again)
		}
	})

	t.Run("another launcher's cancel is refused", func(t *testing.T) {
		s := paused(t)
		before := s.audit.Len()
		resp, body := s.cancelAs(t, cancelBody(t, s.slug, pausedRun),
			s.launcherToken(func(c map[string]any) { c["sub"] = otherLauncherSub }))
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRun); rec.Cancelled {
			t.Error("a caller whose principal is another's cancelled the pause (D3197)")
		}
		if _, ok := s.node(t, s.slug, pausedRun); ok {
			t.Error("a refused cancel wrote a node")
		}
		wantOneCancelLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRun, s.slug)
	})

	t.Run("the orchestrator's own token is refused", func(t *testing.T) {
		// D3197 read as the plan writes it: the service has no admin surface, so
		// the installation's own daemon — the one class that resumes a pause —
		// is refused here with everyone else. Its principal is the account it
		// runs as, and the pause's launcher is a person.
		s := paused(t)
		before := s.audit.Len()
		resp, body := s.cancelAs(t, cancelBody(t, s.slug, pausedRun), s.orchestratorToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRun); rec.Cancelled {
			t.Error("the orchestrator cancelled a person's pause")
		}
		wantOneCancelLine(t, s, before, ErrorRequestRefused, testOrchestratorSA, pausedRun, s.slug)
	})

	t.Run("a run this service recorded no pause of", func(t *testing.T) {
		s := newPauses(t, nil)
		before := s.audit.Len()
		resp, body := s.cancelAs(t, cancelBody(t, s.slug, pausedRun), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if _, ok := s.node(t, s.slug, pausedRun); ok {
			t.Error("a cancel of a run with no pause wrote a node")
		}
		wantOneCancelLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRun, s.slug)
	})

	t.Run("a held pause whose resumer cannot be read is refused", func(t *testing.T) {
		// This fixture keeps no launch marks, so nothing says whether the resumer
		// has started, and nothing is marked.
		s := newPauses(t, nil)
		s.writePause(t, s.slug, pausedRun, creds.Pause{
			Launcher: personLauncher, Chain: pausedRun, ResumedBy: "20261120-120000-beef",
		})
		before := s.audit.Len()
		resp, body := s.cancelAs(t, cancelBody(t, s.slug, pausedRun), s.launcherToken())
		wantRefusal(t, resp, body, StatusUnavailable, ErrorStateUnavailable)

		if rec, _ := s.record(t, s.slug, pausedRun); rec.Cancelled || rec.ResumedBy == "" {
			t.Errorf("the cancel disturbed a held pause: %+v", rec)
		}
		wantOneCancelLine(t, s, before, ErrorStateUnavailable, testLauncherAccount, pausedRun, s.slug)
	})

	t.Run("a caller presenting a run identity is refused", func(t *testing.T) {
		// The route is the LAUNCHER class's: a launcher holds no run identity —
		// the run it cancels is one it launched, and it presents its own Google
		// ID token rather than a run's — so a call carrying one is a call of a
		// shape this route does not have.
		s := paused(t)
		before := s.audit.Len()
		resp, body := s.slipPost(t, PauseCancelPath, cancelBody(t, s.slug, pausedRun),
			s.launcherBearer(), func(r *http.Request) {
				r.Header.Set(HeaderRunIdentity, s.run)
			})
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRun); rec.Cancelled {
			t.Error("a call presenting a run identity cancelled the pause")
		}
		wantOneCancelLine(t, s, before, ErrorRequestRefused, testLauncherAccount, "", "")
	})
}

// TestThePauseCancelBodyIsStrict is the route's body: the two names it carries,
// held to the shapes the paths built from them are safe against, and nothing
// else — a body naming a principal is a request of a shape this route does not
// have, which is the whole of "an admin does not cancel another person's pause".
func TestThePauseCancelBodyIsStrict(t *testing.T) {
	const pausedRun = "20261120-090000-abcd"
	for _, tc := range []struct {
		name string
		body string
	}{
		{"no repository", `{"run":"` + pausedRun + `"}`},
		{"a repository of two segments", `{"slug":"a/b","run":"` + pausedRun + `"}`},
		{"no run", `{"slug":"repo"}`},
		{"a run id of another grammar", `{"slug":"repo","run":"not a run"}`},
		{"a principal the body would name", `{"slug":"repo","run":"` + pausedRun + `","principal":"someone"}`},
		{"not one object", `[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPauses(t, nil)
			before := s.audit.Len()
			resp, body := s.cancelAs(t, tc.body, s.launcherToken())
			wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)
			// The body is refused before the run and the repository are known, so
			// the line carries neither.
			wantOneCancelLine(t, s, before, ErrorRequestRefused, testLauncherAccount, "", "")
		})
	}
}

// TestACancelNobodyIsVerifiedForIsUnverified: a call with no bearer at all is
// refused before any caller was verified, which is the one refusal on this route
// with no line to write.
func TestACancelNobodyIsVerifiedForIsUnverified(t *testing.T) {
	s := newPauses(t, nil)
	before := s.audit.Len()
	resp, body := s.slipPost(t, PauseCancelPath, cancelBody(t, s.slug, "20261120-090000-abcd"))
	wantRefusal(t, resp, body, StatusUnverified, ErrorUnverifiedJobIdentity)
	if got := s.audit.String()[before:]; got != "" {
		t.Errorf("a call refused before its caller was verified wrote %q, want no line", got)
	}
}

// TestACancelOfAStoppedRepositoryIsRefused is the designation route's own rule:
// an operator who stopped the service stopped what it decides, and ending a
// pause is a decision.
func TestACancelOfAStoppedRepositoryIsRefused(t *testing.T) {
	const pausedRun = "20261120-090000-abcd"
	s := newPauses(t, nil)
	s.writePause(t, s.slug, pausedRun, creds.Pause{
		Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}, Chain: pausedRun,
	})
	s.kills.repos[s.slug] = true
	before := s.audit.Len()
	resp, body := s.cancelAs(t, cancelBody(t, s.slug, pausedRun), s.launcherToken())
	wantRefusal(t, resp, body, StatusUnavailable, ErrorStateUnavailable)
	if rec, _ := s.record(t, s.slug, pausedRun); rec.Cancelled {
		t.Error("a stopped service cancelled a pause")
	}
	wantOneCancelLine(t, s, before, ErrorStateUnavailable, testLauncherAccount, pausedRun, s.slug)
}

// steppedPauses is the real pause store with one step a test runs right before
// or right after its next read of a pause, which is how the orders of a cancel,
// a grant, a launch and a claim are driven.
type steppedPauses struct {
	*creds.RTDBStore
	before, after func()
}

func (p *steppedPauses) Pause(ctx context.Context, slug, run string) (creds.Pause, bool, error) {
	before := p.before
	p.before = nil
	if before != nil {
		before()
	}
	rec, found, err := p.RTDBStore.Pause(ctx, slug, run)
	after := p.after
	p.after = nil
	if after != nil {
		after()
	}
	return rec, found, err
}

// cancelRig is a due pause of resumedRun nobody holds, and the four calls on it,
// each over its own route: what each answered is kept for the test to read.
type cancelRig struct {
	*launchRig
	pauses *steppedPauses
	slip   string

	grantCode, launchCode, claimCode, cancelCode int
	grantBody, launchBody, cancelBody            string
	cancelLines                                  int
}

func newCancelRig(t *testing.T) *cancelRig {
	t.Helper()
	r := &cancelRig{launchRig: newResumeRig(t)}
	designatePools(t, &recordingPools{pool: "cascade"})
	r.pauses = &steppedPauses{RTDBStore: r.slips}
	r.server.cfg.Slips = r.pauses
	r.putPause(t, func(p *creds.Pause) { p.ResumedBy = "" })
	// With no context repositories a launch reads the pause once, at its start.
	r.putResumeTask(resumedRun)
	return r
}

func (r *cancelRig) grant(t *testing.T) {
	resp, body := r.identityE2E.post(t, PauseResumePath, mustBody(t, SlipGrantRequest{
		Slug: r.slug, Run: r.run, Account: ProfileJobAccount(testFirebase), MaxRuntimeSeconds: 3600, Resumes: resumedRun,
	}), r.launcherToken())
	r.grantCode, r.grantBody, r.slip = resp.StatusCode, string(body), ""
	var ans SlipGrantResponse
	if resp.StatusCode == http.StatusOK && json.Unmarshal(body, &ans) == nil {
		r.slip = ans.Slip
	}
}

func (r *cancelRig) launch(t *testing.T) {
	a := r.ask()
	a.Slip = r.slip
	resp, body := r.post(t, r.launcherToken(), a)
	r.launchCode, r.launchBody = resp.StatusCode, string(body)
}

// claimLast claims the ticket the last execution carries.
func (r *cancelRig) claimLast(t *testing.T) {
	specs := r.be.launches()
	resp, _ := r.claim(t, envOf(specs[len(specs)-1])[identitywire.TicketEnv], testNonce, r.asAccount(ProfileJobAccount(testFirebase), false))
	r.claimCode = resp.StatusCode
}

func (r *cancelRig) cancel(t *testing.T) {
	resp, body := r.identityE2E.post(t, PauseCancelPath, cancelBody(t, r.slug, resumedRun), r.launcherToken())
	r.cancelCode, r.cancelBody = resp.StatusCode, string(body)
	r.cancelLines = 0
	for _, l := range r.lines(t) {
		if l["purpose"] == PurposePauseCancel {
			r.cancelLines++
		}
	}
}

func (r *cancelRig) pause(t *testing.T) creds.Pause {
	t.Helper()
	p, found, err := r.slips.Pause(context.Background(), r.slug, resumedRun)
	if err != nil || !found {
		t.Fatalf("reading the pause: found %v err %v", found, err)
	}
	return p
}

func (r *cancelRig) hasRecord(t *testing.T) bool {
	t.Helper()
	_, found, err := r.store.Get(context.Background(), r.slug, r.run)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// nodeCancelled is the gate the orchestrator's tick reads.
func (r *cancelRig) nodeCancelled(t *testing.T) bool {
	t.Helper()
	raw, err := json.Marshal(r.db.Value(runstore.PauseNodePath(r.slug, resumedRun)))
	if err != nil {
		t.Fatal(err)
	}
	n, err := runstore.ParsePauseNode(raw)
	return err == nil && n.Cancelled
}

func (r *cancelRig) wantCancelled(t *testing.T) {
	t.Helper()
	if r.cancelCode != http.StatusOK || !r.pause(t).Cancelled || !r.nodeCancelled(t) || r.hasRecord(t) {
		t.Errorf("the cancel is answered %d %s: pause %+v, node cancelled %v, record left %v; want 200, both marks and no record",
			r.cancelCode, r.cancelBody, r.pause(t), r.nodeCancelled(t), r.hasRecord(t))
	}
}

// D5188: a held pause whose resumer never started is ended by its launcher.
func TestCancelEndsAPauseWhoseResumerNeverStarted(t *testing.T) {
	for name, before := range map[string]func(*testing.T, *cancelRig){
		"no record": func(*testing.T, *cancelRig) {},
		"an unclaimed record": func(t *testing.T, r *cancelRig) {
			if err := r.store.Put(context.Background(), r.slug, r.run, ticketRecord(testLauncherAccount)); err != nil {
				t.Fatal(err)
			}
		},
		"an ambiguous launch": func(t *testing.T, r *cancelRig) {
			r.be.failWith(errors.New("the platform did not answer"))
			r.launch(t)
			if m, _ := r.mark(t); m.State != launchAmbiguous || !r.hasRecord(t) {
				t.Fatalf("the mark is %+v, want an ambiguous launch with its record", m)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCancelRig(t)
			r.grant(t)
			before(t, r)
			r.cancel(t)
			r.wantCancelled(t)
			if r.grant(t); r.grantCode != StatusRequestRefused {
				t.Errorf("the holder's next grant is answered %d, want a refusal", r.grantCode)
			}
		})
	}
}

func TestCancelNamesTheResumerThatIsGoing(t *testing.T) {
	for name, claimed := range map[string]bool{"started": false, "claimed": true} {
		t.Run(name, func(t *testing.T) {
			r := newCancelRig(t)
			r.grant(t)
			r.launch(t)
			if claimed {
				r.claimLast(t)
				// The claim alone says so, whatever became of the mark.
				p, _ := launchMarkPath(r.slug, r.run)
				r.db.Set(p, nil)
			}
			r.cancel(t)
			if r.cancelCode != StatusRequestRefused || !strings.Contains(r.cancelBody, r.run) || r.cancelLines != 1 {
				t.Errorf("the cancel is answered %d %s with %d lines, want one refusal that names %s", r.cancelCode, r.cancelBody, r.cancelLines, r.run)
			}
			if r.pause(t).Cancelled || !r.hasRecord(t) {
				t.Error("a refused cancel marked the pause or withdrew a going run's identity")
			}
		})
	}
}

// The first cancel marked the pause and could not withdraw; the second finishes
// it, even where the resumer's launch has been marked started since.
func TestCancelAgainFinishesAFailedWithdrawal(t *testing.T) {
	r := newCancelRig(t)
	r.grant(t)
	r.be.failWith(errors.New("the platform did not answer"))
	r.launch(t)
	path, _ := issuancePath(r.slug, r.run)
	failing := &hookDB{DB: r.server.cfg.DB.(creds.DB), beforePut: func(p string) error {
		if p == path {
			return errors.New("the database did not answer")
		}
		return nil
	}}
	r.server.cfg.Identity.Store = NewIssuanceStore(failing)
	r.cancel(t)
	if r.cancelCode != StatusUnavailable || !strings.Contains(r.cancelBody, "run the command again") || r.cancelLines != 1 {
		t.Errorf("the cancel is answered %d %s with %d lines, want one that says to run it again", r.cancelCode, r.cancelBody, r.cancelLines)
	}
	if !r.pause(t).Cancelled || !r.nodeCancelled(t) || !r.hasRecord(t) {
		t.Error("want the pause and its node marked and the record still there")
	}
	m, etag, _, err := marksOf(t, r.store).GetLaunchMark(context.Background(), r.slug, r.run)
	if err != nil {
		t.Fatal(err)
	}
	m.State = launchStarted
	if err := marksOf(t, r.store).UpdateLaunchMark(context.Background(), r.slug, r.run, etag, m); err != nil {
		t.Fatal(err)
	}
	r.server.cfg.Identity.Store = r.store
	r.cancel(t)
	r.wantCancelled(t)
	if r.claimLast(t); r.claimCode == http.StatusOK {
		t.Error("the withdrawn identity was claimed")
	}
}

// Whatever the order, a run whose pause was cancelled gets no identity, unless
// it had claimed one, and then the cancel says so.
func TestCancelAndLaunchInEveryOrder(t *testing.T) {
	const ok, refused, noRecord = http.StatusOK, StatusRequestRefused, http.StatusForbidden
	for _, tc := range []struct {
		name  string
		drive func(*testing.T, *cancelRig)
		// The answers: a zero claim is a run that never had a ticket to claim.
		cancel, launch, claim, starts int
		cancelled                     bool
	}{
		{"cancel, grant, launch", func(t *testing.T, r *cancelRig) {
			r.cancel(t)
			r.grant(t)
			r.launch(t)
		}, ok, refused, 0, 0, true},
		{"cancel reads, grant, cancel marks, launch", func(t *testing.T, r *cancelRig) {
			r.pauses.after = func() { r.grant(t) }
			r.cancel(t)
			r.launch(t)
		}, ok, refused, 0, 0, true},
		{"grant, cancel, launch", func(t *testing.T, r *cancelRig) {
			r.grant(t)
			r.cancel(t)
			r.launch(t)
		}, ok, refused, 0, 0, true},
		{"grant, launch writes its record, cancel, launch reads again", func(t *testing.T, r *cancelRig) {
			r.grant(t)
			r.pauses.before = func() {
				if !r.hasRecord(t) {
					t.Error("the launch read the pause before it wrote its record")
				}
				r.cancel(t)
			}
			r.launch(t)
		}, ok, refused, 0, 0, true},
		{"grant, launch read again, cancel, start", func(t *testing.T, r *cancelRig) {
			r.grant(t)
			r.be.hook = func(context.Context, backend.LaunchSpec) error { r.cancel(t); return nil }
			r.launch(t)
			r.claimLast(t)
		}, ok, ok, noRecord, 1, true},
		{"cancel reads, grant, launch, cancel marks", func(t *testing.T, r *cancelRig) {
			r.pauses.after = func() { r.grant(t); r.launch(t) }
			r.cancel(t)
			r.claimLast(t)
		}, ok, ok, noRecord, 1, true},
		{"cancel reads, grant, launch, claim, cancel marks", func(t *testing.T, r *cancelRig) {
			r.pauses.after = func() { r.grant(t); r.launch(t); r.claimLast(t) }
			r.cancel(t)
		}, refused, ok, ok, 1, true},
		{"grant, launch, cancel, claim", func(t *testing.T, r *cancelRig) {
			r.grant(t)
			r.launch(t)
			r.cancel(t)
			r.claimLast(t)
		}, refused, ok, ok, 1, false},
		{"grant, launch, claim, cancel", func(t *testing.T, r *cancelRig) {
			r.grant(t)
			r.launch(t)
			r.claimLast(t)
			r.cancel(t)
		}, refused, ok, ok, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCancelRig(t)
			tc.drive(t, r)
			got := []int{r.cancelCode, r.launchCode, r.claimCode, len(r.be.launches())}
			if want := []int{tc.cancel, tc.launch, tc.claim, tc.starts}; !slices.Equal(got, want) {
				t.Errorf("cancel, launch, claim and starts are %v, want %v (cancel %s, launch %s)", got, want, r.cancelBody, r.launchBody)
			}
			if got := r.pause(t).Cancelled; got != tc.cancelled {
				t.Errorf("the pause is cancelled: %v, want %v", got, tc.cancelled)
			}
			if tc.cancel == ok {
				r.wantCancelled(t)
			} else if !strings.Contains(r.cancelBody, r.run) || tc.cancelled != strings.Contains(r.cancelBody, "cancelled, but ") || r.cancelLines != 1 {
				t.Errorf("the refused cancel says %s in %d lines, want the run and what became of the pause in one", r.cancelBody, r.cancelLines)
			}
		})
	}
}

// The withdrawal at the store: an unclaimed record goes, a claimed one stays,
// and one ticket's withdrawal never reaches a newer record.
func TestAWithdrawnIdentityCannotBeClaimed(t *testing.T) {
	ctx, run := context.Background(), ticketTestRun()
	claim := identitywire.Claim{At: time.Unix(1, 0), NonceHash: identitywire.Digest("n")}
	put := func(t *testing.T) (IssuanceStore, *hookDB, identitywire.Record) {
		t.Helper()
		client, _, _ := ticketStore(t)
		db := &hookDB{DB: client}
		store, rec := NewIssuanceStore(db), ticketRecord(testLauncherAccount)
		if err := store.Put(ctx, ticketTestSlug, run, rec); err != nil {
			t.Fatal(err)
		}
		claim.Account = rec.ExpectedAccount
		return store, db, rec
	}
	t.Run("unclaimed", func(t *testing.T) {
		store, _, rec := put(t)
		if err := marksOf(t, store).Withdraw(ctx, ticketTestSlug, run, rec.TicketHash); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Claim(ctx, ticketTestSlug, run, claim); !errors.Is(err, identitywire.ErrNoRecord) {
			t.Errorf("a claim after the withdrawal answers %v, want %v", err, identitywire.ErrNoRecord)
		}
		if err := marksOf(t, store).Withdraw(ctx, ticketTestSlug, run, rec.TicketHash); err != nil {
			t.Errorf("a second withdrawal answers %v, want none", err)
		}
	})
	t.Run("a newer record", func(t *testing.T) {
		store, _, _ := put(t)
		if err := marksOf(t, store).Withdraw(ctx, ticketTestSlug, run, identitywire.Digest("an-older-ticket")); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Claim(ctx, ticketTestSlug, run, claim); err != nil {
			t.Errorf("the newer record's claim answers %v, want it served", err)
		}
	})
	t.Run("a claim that wins the race", func(t *testing.T) {
		store, db, rec := put(t)
		db.beforePut = func(string) error {
			db.beforePut = nil
			_, err := store.Claim(ctx, ticketTestSlug, run, claim)
			return err
		}
		if err := marksOf(t, store).Withdraw(ctx, ticketTestSlug, run, rec.TicketHash); !errors.Is(err, identitywire.ErrClaimed) {
			t.Errorf("a withdrawal that lost to a claim answers %v, want %v", err, identitywire.ErrClaimed)
		}
		if rec, found, _ := store.Get(ctx, ticketTestSlug, run); !found || rec.Claimed.Account == "" {
			t.Error("the claimed record was withdrawn")
		}
	})
}

// A cancel that wins at the grant's own write is named as one, and not as
// another ask that took the pause.
func TestCancelThatWinsAtTheGrantsWriteIsNamed(t *testing.T) {
	r := newCancelRig(t)
	r.pauses.after = func() { r.cancel(t) }
	r.grant(t)
	if r.grantCode != StatusRequestRefused || !strings.Contains(r.grantBody, pauseResumeCancelled) {
		t.Errorf("the grant is answered %d %s, want the cancel named", r.grantCode, r.grantBody)
	}
}

// resumed_by is the word of whoever took the grant, so a launcher can name any
// run there: a record that is not this pause's resumer is left alone, on the
// first cancel and on the second, and the pause is still cancelled.
func TestCancelLeavesARunThatIsNotItsResumerAlone(t *testing.T) {
	attempt := identitywire.AttemptID("wi-1:1")
	for name, rec := range map[string]identitywire.Record{
		"another person's":           {Caller: testOtherLauncher, Class: identitywire.ClassPerson},
		"the orchestrator's attempt": {Caller: testOrchestratorSA, Class: identitywire.ClassOrchestrator, Attempt: attempt},
	} {
		for _, state := range []string{"", launchStarted} {
			t.Run(name+" "+state, func(t *testing.T) {
				r := newCancelRig(t)
				rec.At, rec.TicketHash = r.now, identitywire.Digest("their-ticket")
				if err := r.store.Put(context.Background(), r.slug, r.run, rec); err != nil {
					t.Fatal(err)
				}
				if state != "" {
					if err := marksOf(t, r.store).CreateLaunchMark(context.Background(), r.slug, r.run, launchMark{Caller: rec.Caller, State: state, At: r.now, Nonce: "n"}); err != nil {
						t.Fatal(err)
					}
				}
				r.grant(t)
				if got := r.pause(t).ResumedBy; got != r.run {
					t.Fatalf("the pause is held by %q, want the named run", got)
				}
				for _, nth := range []string{"first", "second"} {
					r.cancel(t)
					if r.cancelCode != http.StatusOK || r.cancelBody != "" || !r.pause(t).Cancelled || !r.nodeCancelled(t) {
						t.Errorf("the %s cancel is answered %d %q, want the pause cancelled and nothing said of the run", nth, r.cancelCode, r.cancelBody)
					}
					if !r.hasRecord(t) || r.recordOf(t).TicketHash != rec.TicketHash {
						t.Errorf("the %s cancel withdrew a record that is not this pause's resumer's", nth)
					}
				}
			})
		}
	}
}

// The orchestrator resumes everybody's pauses: its record is withdrawn only
// while no other pause names the run.
func TestCancelOfAPauseTheOrchestratorResumed(t *testing.T) {
	const theirs = "20260101-000000-eeee"
	for name, twice := range map[string]bool{"this pause's": false, "another pause's": true} {
		t.Run(name, func(t *testing.T) {
			r := newCancelRig(t)
			r.grant(t)
			if twice {
				r.db.Set(creds.PathPause(r.slug, theirs), creds.Pause{
					Launcher: routing.Principal{Kind: routing.PrincipalPerson, ID: otherLauncherSub}, ResumeAt: 1, Chain: theirs, ResumedBy: r.run,
				})
			}
			a := r.ask()
			a.Slip, a.Resumes = r.slip, resumedRun
			r.be.failWith(errors.New("the platform did not answer"))
			r.answered(t, r.orchestratorToken(), a, StatusUnavailable, identitywire.LaunchUnknown)
			r.cancel(t)
			if !twice {
				r.wantCancelled(t)
				return
			}
			for range 2 {
				if r.cancelCode != StatusRequestRefused || !strings.Contains(r.cancelBody, pauseCancelHeldTwice(r.run)) || !r.pause(t).Cancelled || !r.hasRecord(t) {
					t.Errorf("the cancel is answered %d %s, want the pause cancelled, the record kept and the run named", r.cancelCode, r.cancelBody)
				}
				r.cancel(t)
			}
		})
	}
}

// The CLI prints its own words ahead of the service's (pauseRouteRefusal).
func TestCancelSentencesFitOneLine(t *testing.T) {
	const run = "20261120-090000-abcd"
	for typ, sentences := range map[string][]string{
		ErrorRequestRefused:   {pauseCancelGoing(run), pauseCancelTooLate(run), pauseCancelHeldTwice(run)},
		ErrorStateUnavailable: {pauseCancelUnread, pauseCancelUnwithdrawn},
	} {
		for _, s := range sentences {
			if line := "the installation's credentials service refused this call (" + typ + ", 400): " + s; len(line) > 140 {
				t.Errorf("%d characters: %s", len(line), line)
			}
		}
	}
}
