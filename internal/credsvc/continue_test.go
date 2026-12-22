package credsvc

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestContinueServesAnExhaustedTokenUntilItsExpiry is T6: a leading
// `continue:<token>@<expiry>` step serves the call on that token past its
// included usage instead of answering the wait, and only while unexpired and
// only for a token of the call's own candidate list (O2).
func TestContinueServesAnExhaustedTokenUntilItsExpiry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		step   func(now time.Time) string
		served bool
	}{
		{"unexpired", func(n time.Time) string { return "continue:alice@" + n.Add(time.Hour).UTC().Format(time.RFC3339) }, true},
		{"expired", func(n time.Time) string { return "continue:alice@" + n.Add(-time.Hour).UTC().Format(time.RFC3339) }, false},
		{"not a candidate of the call", func(n time.Time) string { return "continue:ghost@" + n.Add(time.Hour).UTC().Format(time.RFC3339) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSvc(t)
			s.policy.shared.Pause = &projectpolicy.Pause{OnExhausted: []string{tc.step(s.now), projectpolicy.PauseStepPause}}
			held := s.now.Add(6 * time.Hour)
			s.hold("alice", s.now.Add(-time.Minute), held)
			s.hold("default", s.now.Add(-time.Minute), held)
			s.up.Script = []anthropicfake.Reply{anthropicfake.MessageOK(testModel, testUsage)}
			resp, _ := s.call(t, callBody("continue"))
			if !tc.served {
				if resp.StatusCode != StatusExhaustedUntil || s.up.Count() != 0 {
					t.Fatalf("answer %d with %d upstream calls, want the wait and none", resp.StatusCode, s.up.Count())
				}
				return
			}
			if resp.StatusCode != http.StatusOK || resp.Header.Get(HeaderCredential) != "alice" || s.up.Count() != 1 {
				t.Fatalf("answer %d by %q with %d upstream calls, want alice's 200", resp.StatusCode, resp.Header.Get(HeaderCredential), s.up.Count())
			}
		})
	}
}

func TestContinueIsItsOwnRouteClass(t *testing.T) {
	if RouteClassContinue != runstore.RouteClassContinue || RouteClassContinue == "" {
		t.Fatalf("the route class is %q", RouteClassContinue)
	}
}

// TestAHaltBehindAContinueStillHalts: the terminal step decides once the
// continue step cannot serve, so [continue, halt] halts and never pauses.
func TestAHaltBehindAContinueStillHalts(t *testing.T) {
	if !firstStepHalts([]string{"continue:alice@2027-01-31T00:00:00Z", projectpolicy.PauseStepHalt}) {
		t.Error("the list ends in halt and did not halt")
	}
	if firstStepHalts([]string{"continue:alice@2027-01-31T00:00:00Z", projectpolicy.PauseStepPause}) {
		t.Error("the list ends in pause and halted")
	}
}

func (s *svc) continueStep(token string) {
	s.policy.shared.Pause = &projectpolicy.Pause{OnExhausted: []string{
		"continue:" + token + "@" + s.now.Add(time.Hour).UTC().Format(time.RFC3339), projectpolicy.PauseStepPause}}
}

// TestContinueServesOnlyTheTokensOwnUsageLimit: the token's own state decides,
// never the step alone (MayServe's rule): a broken or backed-off mark, a due
// probe and a full slot are each refused, and no upstream call is made.
func TestContinueServesOnlyTheTokensOwnUsageLimit(t *testing.T) {
	held := func(s *svc) time.Time { return s.now.Add(6 * time.Hour) }
	for _, tc := range []struct {
		name  string
		setup func(s *svc)
	}{
		{"broken", func(s *svc) {
			s.state.mu.Lock()
			s.state.marks["alice"] = creds.Mark{State: creds.StateBroken, Since: s.now.Add(-time.Minute)}
			s.state.mu.Unlock()
		}},
		{"backed off", func(s *svc) {
			s.state.mu.Lock()
			s.state.marks["alice"] = creds.Mark{State: creds.StateBackedOff, Since: s.now.Add(-time.Minute), Until: held(s)}
			s.state.mu.Unlock()
		}},
		{"slot taken", func(s *svc) {
			s.hold("alice", s.now.Add(-time.Minute), held(s))
			s.state.mu.Lock()
			s.state.leases["acme/other"] = creds.Lease{Slug: "acme", Run: "other", Credential: "alice", Until: s.now.Add(time.Minute)}
			s.state.mu.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSvc(t)
			s.continueStep("alice")
			s.hold("default", s.now.Add(-time.Minute), held(s))
			tc.setup(s)
			s.up.Script = []anthropicfake.Reply{anthropicfake.MessageOK(testModel, testUsage)}
			resp, _ := s.call(t, callBody("state"))
			if resp.StatusCode == http.StatusOK || s.up.Count() != 0 {
				t.Fatalf("answer %d with %d upstream calls: a token in this state must not be continued", resp.StatusCode, s.up.Count())
			}
		})
	}
}

// TestContinueNeverResendsToAToken: a token this call already sent to and that
// answered a usage limit is the account's extra-usage limit; the list's next
// step decides and the call is not sent again.
func TestContinueNeverResendsToAToken(t *testing.T) {
	s := newSvc(t)
	s.continueStep("alice")
	s.hold("default", s.now.Add(-time.Minute), s.now.Add(6*time.Hour))
	s.up.Script = []anthropicfake.Reply{
		{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"3600"}},
			Body: `{"type":"error","error":{"type":"` + rateLimitEventType + `","message":"usage limit reached"}}`},
		anthropicfake.MessageOK(testModel, testUsage),
	}
	resp, body := s.call(t, callBody("resend"))
	if _, ok, _ := ReadExhaustedUntil(resp.StatusCode, body); !ok || s.up.Count() != 1 {
		t.Fatalf("answer %d with %d upstream calls, want the list's own wait after one", resp.StatusCode, s.up.Count())
	}
}

// TestContinueDoesNotSpendForAShortWait: a reset inside wait_in_job is waited
// out in the job and spends no extra usage.
func TestContinueDoesNotSpendForAShortWait(t *testing.T) {
	s := newSvc(t)
	s.continueStep("alice")
	s.policy.shared.Pause.WaitInJob, s.policy.shared.Pause.MinPause, s.policy.shared.Pause.MaxPause = "7h", "8h", "9h"
	short := s.now.Add(2 * time.Minute)
	s.hold("alice", s.now.Add(-time.Minute), short)
	s.hold("default", s.now.Add(-time.Minute), short)
	s.up.Script = []anthropicfake.Reply{anthropicfake.MessageOK(testModel, testUsage)}
	resp, _ := s.call(t, callBody("short"))
	if resp.StatusCode != StatusExhaustedUntil || s.up.Count() != 0 {
		t.Fatalf("answer %d with %d upstream calls, want the in-job wait and none", resp.StatusCode, s.up.Count())
	}
}

// TestContinueWaitsForADueProbe: a probe owed on the earliest credential runs
// before any continue step serves.
func TestContinueWaitsForADueProbe(t *testing.T) {
	s := newSvc(t)
	s.continueStep("alice")
	alice := creds.Credential{Name: "alice", Tier: creds.TierA}
	until := &creds.ExhaustedUntil{At: s.now.Add(6 * time.Hour), Held: []creds.Credential{alice}, Probe: true}
	s.hold("alice", s.now.Add(-time.Minute), s.now.Add(6*time.Hour))
	cands := []creds.Credential{alice}
	sel := &creds.Selector{Store: s.state}
	if _, ok := s.server.continueCredential(context.Background(), sel, Identity{Slug: "acme", Run: "r"}, &call{}, cands, map[string]bool{}, until); ok {
		t.Fatal("a due probe was passed over")
	}
	until.Probe = false
	if _, ok := s.server.continueCredential(context.Background(), sel, Identity{Slug: "acme", Run: "r"}, &call{}, cands, map[string]bool{}, until); !ok {
		t.Fatal("the same state without a probe was not served")
	}
}
