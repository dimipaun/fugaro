package credsvc

// The owner's ruling of 2026-12-04: a rate limit that is NOT a usage limit — a
// per-minute, burst or concurrency 429 on a token every run of the account
// shares — is relayed to the caller as the plain retry it is and marks
// nothing, because a mark exhausts the credential for every run on the account.
// A 429 is a usage limit only when it carries the evidence: an Anthropic
// unified reset header, or a Retry-After far enough past usageLimitRetryAfterFloor
// to be a window rather than a burst.
//
// These tests pin the rule at the four places it matters: the short 429 that
// must not mark, the two kinds of evidence that must, the operator's line at
// the mark (which is how a past pause is investigated), and the pause
// decision's own line. Both lines carry names and evidence and never a value.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// rateLimited429 is the answer the upstream gives for a rate limit: a 429 whose
// body carries the rate_limit_error type, with whatever headers the test's case
// is about.
func rateLimited429(h http.Header) anthropicfake.Reply {
	r := anthropicfake.Error(http.StatusTooManyRequests, rateLimitEventType, "rate limit reached")
	r.Header = h
	return r
}

// TestAShort429IsRelayedWithoutAMark is the ruling's core case: a 429 with a
// short Retry-After and no unified reset header is about the moment, not about
// a window. The service relays it with the upstream's own status and body (the
// caller retries it) and writes no mark at all, so no other run of the account
// is suspended by it.
func TestAShort429IsRelayedWithoutAMark(t *testing.T) {
	s := newSvc(t)
	// Six minutes: shorter than the floor, so the answer carries no evidence
	// of a usage limit. Nothing follows in the script, because a relay is the
	// answer — a second reply would only fail the count that proves it.
	s.up.Script = []anthropicfake.Reply{
		rateLimited429(http.Header{"Retry-After": []string{"360"}}),
	}

	resp, body := s.call(t, callBody("short-limit"), func(r *http.Request) {
		r.Header.Set(HeaderStage, "implement")
	})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("the answer is %d, want the upstream's own 429 relayed", resp.StatusCode)
	}
	if !strings.Contains(string(body), rateLimitEventType) {
		t.Fatalf("the relayed body is %q, want the upstream's own rate_limit_error", body)
	}
	// The credential that answered is named, because the run's caller is being
	// shown its own credential's limit and not a switch to another.
	if got := resp.Header.Get(HeaderCredential); got != "default" {
		t.Errorf("%s = %q, want default: the relayed limit is the one its own answer carried", HeaderCredential, got)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want 1: a relayed 429 is not retried by the service", n)
	}
	if m, ok := s.state.mark("default"); ok {
		t.Errorf("the credential the short 429 was on carries the mark %+v: a burst must suspend no run", m)
	}
	if m, ok := s.state.mark(testAccount); ok {
		t.Errorf("the second member carries the mark %+v: nothing was retried on it", m)
	}
	// The line that tells a burst apart from a controlled one afterwards.
	logs := s.logs.String()
	if !strings.Contains(logs, "a rate limit was relayed without marking the credential") {
		t.Errorf("the relay wrote no line: %s", logs)
	}
	for _, want := range []string{"upstream_status=429", "reset_source=none", "retry_after=360", "stage=implement"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the relay line carries no %q: %s", want, logs)
		}
	}
	if strings.Contains(logs, fakeCred(t, "default")) {
		t.Error("the relay line carries the credential's value")
	}
}

// TestAUnifiedResetHeaderMakesA429AUsageLimit: the answer names a unified reset
// header, which is a window and not a burst, so the credential is marked and the
// call is retried on the next member — the upstream's own answer is withheld,
// because it is about a credential the run does not hold.
func TestAUnifiedResetHeaderMakesA429AUsageLimit(t *testing.T) {
	s := newSvc(t)
	reset := s.now.Add(5 * time.Hour)
	s.up.Script = []anthropicfake.Reply{
		rateLimited429(http.Header{"Anthropic-Ratelimit-Unified-5h-Reset": []string{reset.UTC().Format(time.RFC3339)}}),
		anthropicfake.MessageOK(testModel, testUsage),
	}

	resp, body := s.call(t, callBody("unified-reset"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d %s, want the second member's 200", resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Errorf("%s = %q, want %q: the marked member must not serve the retry", HeaderCredential, got, testAccount)
	}
	if strings.Contains(string(body), rateLimitEventType) {
		t.Fatal("the upstream's usage limit reached the client: it is about a credential the run does not hold")
	}
	m, ok := s.state.mark("default")
	if !ok || m.State != creds.StateExhausted {
		t.Fatalf("the default account's mark is %q/%v, want an exhaustion until the reset the header named", m.State, ok)
	}
	if !m.Until.Equal(reset) {
		t.Errorf("the hold is until %v, want %v (the unified 5h reset)", m.Until, reset)
	}
}

// TestALongRetryAfterMakesA429AUsageLimit: no unified header, but a Retry-After
// of two hours is far past any burst — the documented window — so it marks all
// the same, with the reset the header named.
func TestALongRetryAfterMakesA429AUsageLimit(t *testing.T) {
	s := newSvc(t)
	s.up.Script = []anthropicfake.Reply{
		rateLimited429(http.Header{"Retry-After": []string{"7200"}}),
		anthropicfake.MessageOK(testModel, testUsage),
	}

	resp, body := s.call(t, callBody("long-retry-after"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d %s, want the second member's 200", resp.StatusCode, body)
	}
	m, ok := s.state.mark("default")
	if !ok || m.State != creds.StateExhausted {
		t.Fatalf("the default account's mark is %q/%v, want an exhaustion until the Retry-After named", m.State, ok)
	}
	if want := s.now.Add(2 * time.Hour); !m.Until.Equal(want) {
		t.Errorf("the hold is until %v, want %v (Retry-After: 7200)", m.Until, want)
	}
}

// TestTheMarkLogNamesItsEvidenceAndNoValue: the line a past pause is
// investigated from. It carries the credential's NAME, the status, the error
// type, Retry-After, every unified header, and which reset was chosen and from
// what — and never a value.
func TestTheMarkLogNamesItsEvidenceAndNoValue(t *testing.T) {
	s := newSvc(t)
	reset := s.now.Add(5 * time.Hour)
	h := http.Header{
		"Anthropic-Ratelimit-Unified-5h-Reset": []string{reset.UTC().Format(time.RFC3339)},
		"Anthropic-Ratelimit-Unified-7d-Reset": []string{s.now.Add(6 * 24 * time.Hour).UTC().Format(time.RFC3339)},
	}
	s.up.Script = []anthropicfake.Reply{
		rateLimited429(h),
		anthropicfake.MessageOK(testModel, testUsage),
	}
	if resp, body := s.call(t, callBody("mark-log"), func(r *http.Request) {
		r.Header.Set(HeaderStage, "implement")
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("the answer is %d %s, want the second member's 200", resp.StatusCode, body)
	}

	logs := s.logs.String()
	if !strings.Contains(logs, "a credential was marked exhausted by a usage limit") {
		t.Fatalf("the mark wrote no line: %s", logs)
	}
	for _, want := range []string{
		"credential=default",
		"stage=implement",
		"upstream_status=429",
		"error_type=rate_limit_error",
		"Anthropic-Ratelimit-Unified-5h-Reset=",
		"Anthropic-Ratelimit-Unified-7d-Reset=",
		"reset_source=Anthropic-Ratelimit-Unified-7d-Reset",
		"reset_at=" + s.now.Add(6*24*time.Hour).UTC().Format(time.RFC3339),
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the mark line carries no %q: %s", want, logs)
		}
	}
	if strings.Contains(logs, fakeCred(t, "default")) {
		t.Error("the mark line carries the credential's value")
	}
}

// TestThePauseDecisionLogNamesItsInputs: the pause's own line, so a run that was
// suspended (or halted) can be read back with the thresholds that chose it.
func TestThePauseDecisionLogNamesItsInputs(t *testing.T) {
	s := newPauses(t, nil)
	reset := s.now.Add(2 * time.Hour)
	if a, _ := s.answerPause(t, "", reset); a != runstore.ActionPause {
		t.Fatalf("the service decided %q where the fixture means to pause", a)
	}

	logs := s.logs.String()
	if !strings.Contains(logs, "a pause was decided") {
		t.Fatalf("the decision wrote no line: %s", logs)
	}
	for _, want := range []string{
		"action=pause",
		"reset_at=" + reset.UTC().Format(time.RFC3339),
		"resume_at=" + reset.UTC().Format(time.RFC3339),
		"wait_in_job=5m0s",
		"min_pause=30m0s",
		"max_pause=6h0m0s",
		"stage=implement",
		// resumable is whether the stage the pause was decided in is one a
		// resumed run can enter; implement is, so a pause in it is one a resume
		// picks up rather than a record nothing acts on.
		"resumable=true",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("the decision line carries no %q: %s", want, logs)
		}
	}
}
