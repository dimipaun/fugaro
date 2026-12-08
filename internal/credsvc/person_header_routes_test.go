package credsvc

import (
	"net/http"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// behindFrontEnd is the call as it reaches the service behind Cloud Run's front
// end: Authorization is the front end's own value and the person's token is in
// HeaderPersonIdentity.
func behindFrontEnd(tok string) func(*http.Request) {
	return func(r *http.Request) {
		r.Header.Set("Authorization", "front-end-rewritten")
		r.Header.Set(HeaderPersonIdentity, tok)
	}
}

// TestPersonRoutesServeATokenTheFrontEndMovedToTheIdentityHeader: every route a
// person calls reads the token from HeaderPersonIdentity when the front end
// replaced Authorization, as the GitHub read and the slip grant already did.
func TestPersonRoutesServeATokenTheFrontEndMovedToTheIdentityHeader(t *testing.T) {
	t.Run("pause cancel", func(t *testing.T) {
		const run = "20261120-090000-abcd"
		s := newPauses(t, nil)
		s.writePause(t, s.slug, run, creds.Pause{
			Launcher: personLauncher, Pool: "team", Chain: run,
			ResumeAt: s.now.Add(3600_000).UnixMilli(), PausedSeconds: 1800,
		})
		resp, body := s.slipPost(t, PauseCancelPath, cancelBody(t, s.slug, run), behindFrontEnd(s.launcherToken()))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the cancel is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})

	t.Run("pause request", func(t *testing.T) {
		s := newPauses(t, nil)
		at := s.now.Add(time.Hour).UnixMilli()
		resp, body := s.slipPost(t, PauseRequestPath,
			pauseRequestBody(t, s.slug, pauseRequestRecordedRun, at), behindFrontEnd(s.launcherToken()))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the request is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})

	t.Run("identity probe", func(t *testing.T) {
		f := newClaimFixture(t, testLauncherAccount)
		resp, body := f.probeCall(t, mustBody(t, identitywire.ProbeRequest{}), behindFrontEnd(f.launcherToken()))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the probe is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})

	t.Run("bitbucket read", func(t *testing.T) {
		s, _ := bitbucketSvc(t, testPersonAccount)
		tok := s.personToken(testPersonAccount)
		resp, body := s.callPerson(t, readTokenPath, `{"repository":"`+testBitbucketRepo+`"}`, tok, behindFrontEnd(tok))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the read mint is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})

	t.Run("workspace person grant", func(t *testing.T) {
		p := newWSPerson(t)
		svc := p.service(t)
		resp, body := p.grant(t, svc, wsLauncherBearer, p.grantBody(t, wsAccountA, creds.PersonTokenName), behindFrontEnd(wsLauncherBearer))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the grant is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})

	t.Run("pool designation", func(t *testing.T) {
		s := newLauncherPools(t, true, lpPools()...)
		resp, body := s.lpDesignate(t, mustBody(t, PoolDesignateRequest{Pool: lpOwnPool}), behindFrontEnd(s.launcherToken()))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the designation is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})

	t.Run("personal pool", func(t *testing.T) {
		s := newLauncherPools(t, true, lpPools()...)
		resp, body := personalPost(t, s, PersonalPoolPath,
			mustBody(t, PersonalPoolRequest{Pool: "mine-pool-of-my-own", Rule: "ordered", Members: []string{testPoolCredential}}),
			behindFrontEnd(s.launcherToken()))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the declare is answered %d, want 200: %s", resp.StatusCode, body)
		}
	})
}
