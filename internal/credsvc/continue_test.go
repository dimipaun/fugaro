package credsvc

import (
	"net/http"
	"testing"
	"time"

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
