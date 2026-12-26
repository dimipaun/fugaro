package credsvc

// The manual resume route (/v1/pause/resume): a pause's own launcher asks the
// service to resume its pause by hand, which is the cancel route's mirror
// (contract-pause "Resuming", D3197 mirrored, D3186 revisited).
//
// What the route is held to is the cancel route's own sentence — the launcher's
// act and nobody else's — plus every rule the orchestrator's resume has: the
// pause is one the service recorded, the node is not cancelled, `resume_at` has
// passed, and a resume is granted ONCE, so the daemon's tick and a hand resume
// cannot both start a run of one chain.
//
// Every refusal after the caller is verified writes exactly one audit line of
// this purpose, carrying the verified caller, the paused run and the repository
// and no credential and no job.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
)

// resumeAs sends one manual resume call as the caller holding tok.
func (s *pauses) resumeAs(t *testing.T, body, tok string) (*http.Response, []byte) {
	t.Helper()
	return s.slipPost(t, PauseResumePath, body, func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+tok)
	})
}

// wantOneResumeLine holds a refusal to the rule every refusal of this service is
// held to (C1.13): exactly one audit line, of this purpose, naming the caller it
// was verified for, the paused run and the repository it is about, and no
// credential and no job.
func wantOneResumeLine(t *testing.T, s *pauses, before int, status, caller, run, repository string) {
	t.Helper()
	lines := parseAuditLines(t, s.audit.String()[before:])
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit line(s), want exactly one", len(lines))
	}
	wantSlipLine(t, lines[0], PurposePauseResume, status, map[string]any{
		"run": run, "repository": repository, "caller": caller,
		"job": "", "credential": "", "tier": "",
	})
}

// pausedWith is the fixture with one run's pause recorded as the service would
// have recorded it, due the given offset from the fixture's own instant: the
// launcher is the fixture's person, and the pool and chain are the ones a resume
// has to carry.
func pausedWith(t *testing.T, due time.Duration) *pauses {
	t.Helper()
	s := newPauses(t, nil)
	s.writePause(t, s.slug, pausedRunForResume, creds.Pause{
		Launcher: personLauncher, Pool: "team", Chain: pausedRunForResume,
		ResumeAt: s.now.Add(due).UnixMilli(), PausedSeconds: 1800,
	})
	return s
}

// resumeAnswerOK sends one manual resume and decodes the answer, failing the
// test on a refusal.
func (s *pauses) resumeAnswerOK(t *testing.T, tok, body string) SlipGrantResponse {
	t.Helper()
	resp, answer := s.resumeAs(t, body, tok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the resume is answered %d, want 200: %s", resp.StatusCode, answer)
	}
	return grantAnswer(t, answer)
}

// grantAnswer decodes a grant's own answer.
func grantAnswer(t *testing.T, body []byte) SlipGrantResponse {
	t.Helper()
	var ans SlipGrantResponse
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("the answer is not one this contract reads: %v", err)
	}
	if ans.Slip == "" {
		t.Fatal("the answer names no slip")
	}
	return ans
}

// The two run ids every test below uses: a run that paused and one that a resume
// would continue it as.
const (
	pausedRunForResume = "20261120-090000-abcd"
	resumedRunForTest  = "20261120-100000-ef01"
)

// TestTheLauncherResumesItsOwnPause is the acceptance: the launcher whose run
// paused may resume it by hand, and what a resume does is what a resume always
// does — the record is marked once, the chain is carried, and the slip is the
// PAUSED run's own launcher's, out of the pool the paused run's launch named
// (D3191).
func TestTheLauncherResumesItsOwnPause(t *testing.T) {
	t.Run("the launcher's own resume grants the chain's slip", func(t *testing.T) {
		s := pausedWith(t, -time.Minute)
		pools := &recordingPools{pool: "cascade"}
		designatePools(t, pools)

		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken())
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the launcher's own resume is answered %d, want 200: %s", resp.StatusCode, body)
		}
		ans := grantAnswer(t, body)

		rec, found := s.record(t, s.slug, pausedRunForResume)
		if !found {
			t.Fatal("the resume left no record")
		}
		if rec.ResumedBy != resumedRunForTest {
			t.Errorf("the record is marked resumed by %q, want %q", rec.ResumedBy, resumedRunForTest)
		}
		if rec.Launcher != personLauncher || rec.Chain != pausedRunForResume || rec.Pool != "team" {
			t.Errorf("the resume rewrote the pause: %+v", rec)
		}

		sl := s.slip(t, ans.Slip)
		if sl.Resumes != pausedRunForResume || sl.Run != resumedRunForTest || sl.Slug != s.slug {
			t.Errorf("the slip continues %q for run %q of %q, want %q/%q/%q",
				sl.Resumes, sl.Run, sl.Slug, pausedRunForResume, resumedRunForTest, s.slug)
		}
		// The owner and the pool are the PAUSED run's own and not the ask's
		// (D3191): the ask names neither.
		if sl.Owner != personLauncher.ID || sl.Launcher != personLauncher {
			t.Errorf("the slip's owner is %q/%+v, want the paused run's launcher %q/%+v",
				sl.Owner, sl.Launcher, personLauncher.ID, personLauncher)
		}
		if sl.Pool != "cascade" || sl.SlipChain.NamedPool != "team" {
			t.Errorf("the slip draws on pool %q over named pool %q, want the launcher's resolution of the paused run's own named pool",
				sl.Pool, sl.SlipChain.NamedPool)
		}
		if pools.reads != 1 || pools.principal != personLauncher || pools.named != "team" {
			t.Errorf("the pool was resolved %d time(s) for %+v/{%q}, want once for the paused run's launcher and its own named pool",
				pools.reads, pools.principal, pools.named)
		}
		// A success writes no refusal line: this purpose's line is a refusal's,
		// and the act is recorded by the slip route's own log line.
		if got := s.audit.String(); got != "" {
			t.Errorf("a granted resume wrote %q, want no audit line: this purpose's line is a refusal's", got)
		}
	})

	t.Run("another launcher is refused", func(t *testing.T) {
		s := pausedWith(t, -time.Minute)
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume),
			s.launcherToken(func(c map[string]any) { c["sub"] = otherLauncherSub }))
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a caller whose principal is another's resumed the pause: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRunForResume, s.slug)
	})

	t.Run("the orchestrator's own class is admitted", func(t *testing.T) {
		// The daemon's resume reaches the same rules by the same route, judged by
		// its class instead of by the record's launcher: the two ways a pause is
		// resumed cannot come apart.
		s := pausedWith(t, -time.Minute)
		designatePools(t, &recordingPools{pool: "cascade"})
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.orchestratorToken())
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the orchestrator's resume is answered %d, want 200: %s", resp.StatusCode, body)
		}
		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != resumedRunForTest {
			t.Errorf("the orchestrator's resume marked the record %q, want %q", rec.ResumedBy, resumedRunForTest)
		}
	})

	t.Run("a pause that is not due yet is refused", func(t *testing.T) {
		s := pausedWith(t, time.Hour)
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a pause before its instant was resumed: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRunForResume, s.slug)
	})

	t.Run("a cancelled pause is refused", func(t *testing.T) {
		s := pausedWith(t, -time.Minute)
		s.cancelOK(t, s.slug, pausedRunForResume)
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a cancelled pause was resumed: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRunForResume, s.slug)
	})

	t.Run("a second ask is refused and the first mark stands", func(t *testing.T) {
		// The once-only mark is what keeps the daemon's tick and a hand resume
		// from both starting a run of one chain: whoever asks second is refused.
		s := pausedWith(t, -time.Minute)
		designatePools(t, &recordingPools{pool: "cascade"})
		if resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken()); resp.StatusCode != http.StatusOK {
			t.Fatalf("the first resume is answered %d: %s", resp.StatusCode, body)
		}
		before := s.audit.Len()
		second := resumeBody(t, s.slug, "20261120-110000-aabb", pausedRunForResume)
		resp, body := s.resumeAs(t, second, s.launcherToken())
		// The loser of the race is the one caller that must not read the answer
		// as a failure, so it is this route's own status and not the shared 400
		// (credsvc.StatusPauseAlreadyResumed): the daemon's pass reads it as the
		// pause being resumed rather than a refusal to retry. The audit line's
		// type is the shared one — the act is the same refusal, and the closed
		// vocabulary (validErrorType) is untouched.
		wantRefusal(t, resp, body, StatusPauseAlreadyResumed, ErrorRequestRefused)
		if !strings.Contains(string(body), "already been resumed") {
			t.Errorf("the loser is refused with %s, want the record's once-only reason", body)
		}

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != resumedRunForTest {
			t.Errorf("the refused second ask moved the mark to %q, want the first ask's %q", rec.ResumedBy, resumedRunForTest)
		}
		ids := s.slipIDs(t)
		if len(ids) != 1 {
			t.Errorf("the two asks wrote %v, want exactly the slip the first one answered", ids)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRunForResume, s.slug)
	})

	t.Run("the daemon's ask after a hand resume is refused the same way", func(t *testing.T) {
		// Requirement 3: the manual resume and the daemon's tick race on the
		// record's own mark, and whoever asks second is refused — the daemon's
		// pass reads the mark before it asks (orchestrator/duePauses), and a
		// refusal that does reach this route is not an error to it.
		s := pausedWith(t, -time.Minute)
		designatePools(t, &recordingPools{pool: "cascade"})
		if resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken()); resp.StatusCode != http.StatusOK {
			t.Fatalf("the launcher's resume is answered %d: %s", resp.StatusCode, body)
		}
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, "20261120-110000-aabb", pausedRunForResume), s.orchestratorToken())
		// The daemon's own late ask gets the same once-only status a hand
		// resume's does: the class that asks is not what decides the answer, the
		// record's mark is.
		wantRefusal(t, resp, body, StatusPauseAlreadyResumed, ErrorRequestRefused)
		if !strings.Contains(string(body), "already been resumed") {
			t.Errorf("the daemon's late ask is refused with %s, want the record's once-only reason", body)
		}
		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != resumedRunForTest {
			t.Errorf("the daemon's late ask moved the mark to %q, want the launcher's %q", rec.ResumedBy, resumedRunForTest)
		}
	})
}

// TestOnlyTheLauncherResumesAPause is D3197's mirror at this route: the pause is
// the launcher's own act and nobody else's, and the service holds the caller's
// principal to the launcher its OWN record names (R8) — never the run's word
// about itself and never an ask that names a principal.
func TestOnlyTheLauncherResumesAPause(t *testing.T) {
	t.Run("a service account's token is refused", func(t *testing.T) {
		// A roster service account IS a launcher class, so its token verifies —
		// and its principal is not the pause's own launcher, which is what the
		// record refuses. The fixture's launcher class is its person list alone,
		// so the roster's service account is added here for this test's duration.
		s := newPauses(t, func(s *svc, cfg *Config) {
			ac := s.auth.cfg
			ac.LauncherServiceAccounts = []string{testRosterSA}
			a, err := NewAuthenticator(ac)
			if err != nil {
				t.Fatalf("the fixture's classes cannot be configured: %v", err)
			}
			cfg.Auth, s.auth = a, a
		})
		s.writePause(t, s.slug, pausedRunForResume, creds.Pause{
			Launcher: personLauncher, Pool: "team", Chain: pausedRunForResume,
			ResumeAt: s.now.Add(-time.Minute).UnixMilli(), PausedSeconds: 1800,
		})
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.serviceAccountToken(testRosterSA))
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a service account's caller resumed a person's pause: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testRosterSA, pausedRunForResume, s.slug)
	})

	t.Run("an ask that names another account's credential is refused", func(t *testing.T) {
		// The resumed run spends the paused run's launcher's tokens (D3191), so a
		// name of another account's is refused exactly as it is on an ordinary
		// grant (R7).
		s := pausedWith(t, -time.Minute)
		designatePools(t, &recordingPools{pool: "cascade"})
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume,
			mustUserName(t, testOtherSub, "model-token")), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a grant naming another account's credential resumed the pause: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRunForResume, s.slug)
	})
}

// TestTheManualResumeAsksAreRefusedBeforeAnythingIsRead is the route's edges: an
// ask naming no pause, a run this service recorded no pause of, a call carrying
// a run identity, and a call with no bearer at all. Each is refused before
// anything of the installation is read or written, and each verified refusal
// writes exactly one line.
func TestTheManualResumeAsksAreRefusedBeforeAnythingIsRead(t *testing.T) {
	t.Run("an ask that names no pause is refused", func(t *testing.T) {
		s := pausedWith(t, -time.Minute)
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, ""), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)
		// The line carries neither the run nor the repository: an unreadable run
		// id is not one a line may name, and a repository with no run is the read
		// mint's shape.
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, "", "")
	})

	t.Run("a run this service recorded no pause of is refused", func(t *testing.T) {
		s := newPauses(t, nil)
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken())
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if got := s.slipIDs(t); len(got) != 0 {
			t.Errorf("a resume of a run with no pause wrote %v, want no slip", got)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, pausedRunForResume, s.slug)
	})

	t.Run("a caller presenting a run identity is refused", func(t *testing.T) {
		// The route is the LAUNCHER class's: a launcher holds no run identity for
		// the run it resumes — it presents its own Google ID token — so a call
		// carrying one is a call of a shape this route does not have.
		s := pausedWith(t, -time.Minute)
		before := s.audit.Len()
		resp, body := s.slipPost(t, PauseResumePath, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume),
			func(r *http.Request) {
				r.Header.Set("Authorization", "Bearer "+s.launcherToken())
				r.Header.Set(HeaderRunIdentity, s.runToken())
			})
		wantRefusal(t, resp, body, StatusRequestRefused, ErrorRequestRefused)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a call carrying a run identity resumed a pause: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorRequestRefused, testLauncherAccount, "", "")
	})

	t.Run("a call nobody is verified for writes no line", func(t *testing.T) {
		s := pausedWith(t, -time.Minute)
		before := s.audit.Len()
		resp, body := s.slipPost(t, PauseResumePath, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume))
		wantRefusal(t, resp, body, StatusUnverified, ErrorUnverifiedJobIdentity)
		if got := s.audit.String()[before:]; got != "" {
			t.Errorf("a call refused before its caller was verified wrote %q, want no line", got)
		}
	})

	t.Run("a resume of a stopped repository is refused", func(t *testing.T) {
		// The cancel route's own rule: an operator who stopped the service stopped
		// what it decides, and starting a run is a decision.
		s := pausedWith(t, -time.Minute)
		s.kills.repos[s.slug] = true
		before := s.audit.Len()
		resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume), s.launcherToken())
		wantRefusal(t, resp, body, StatusUnavailable, ErrorStateUnavailable)

		if rec, _ := s.record(t, s.slug, pausedRunForResume); rec.ResumedBy != "" {
			t.Errorf("a stopped service resumed a pause: %+v", rec)
		}
		wantOneResumeLine(t, s, before, ErrorStateUnavailable, testLauncherAccount, pausedRunForResume, s.slug)
	})
}

// TestARegrantWithNoPoolIsRefused: a held pause no longer counts as a user of its
// pool, so the pool can be gone when its run asks again. That run would start on
// none; the grant fails with the cause instead, and writes nothing (F24).
func TestARegrantWithNoPoolIsRefused(t *testing.T) {
	s := pausedWith(t, -time.Minute)
	pools := &recordingPools{pool: "cascade"}
	designatePools(t, pools)
	ask := resumeBody(t, s.slug, resumedRunForTest, pausedRunForResume)
	s.resumeAnswerOK(t, s.launcherToken(), ask)
	pools.pool = ""
	before := s.audit.Len()
	resp, body := s.resumeAs(t, ask, s.launcherToken())
	wantRefusal(t, resp, body, StatusRequestRefused, ErrorNoPool)
	if !strings.Contains(string(body), pauseResumePoolGone) {
		t.Errorf("the refusal is %s, want the cause", body)
	}
	wantOneResumeLine(t, s, before, ErrorNoPool, testLauncherAccount, pausedRunForResume, s.slug)
	pools.pool = "cascade"
	s.resumeAnswerOK(t, s.launcherToken(), ask)
}
