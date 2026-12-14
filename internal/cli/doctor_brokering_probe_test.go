package cli

//fugaro:labels doctor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

// tokenCheckService stands in for the credentials service's check route: it
// answers every call with the verdicts it was given, or with a refusal, and
// records what it was asked and with which bearer.
type tokenCheckService struct {
	mu   sync.Mutex
	asks []creds.PersonCheckRequest
	auth []string
}

type tokenCheckTransport struct {
	s      *tokenCheckService
	status int
	answer any
}

func (tr tokenCheckTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var req creds.PersonCheckRequest
	if r.URL.Path == creds.PersonCheckPath {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	tr.s.mu.Lock()
	tr.s.asks = append(tr.s.asks, req)
	tr.s.auth = append(tr.s.auth, r.Header.Get("Authorization"))
	tr.s.mu.Unlock()
	body, _ := json.Marshal(tr.answer)
	return &http.Response{StatusCode: tr.status, Body: io.NopCloser(strings.NewReader(string(body))),
		Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
}

func (s *tokenCheckService) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.asks)
}

// useTokenCheck points the person identity and the call at a fake check route
// that answers with these verdicts.
func useTokenCheck(t *testing.T, tokens ...creds.PersonCheckToken) *tokenCheckService {
	t.Helper()
	return useTokenCheckAnswer(t, http.StatusOK, creds.PersonCheckAnswer{Tokens: tokens})
}

// useTokenCheckRefusal is the route refusing with status and its own sentence.
func useTokenCheckRefusal(t *testing.T, status int, message string) *tokenCheckService {
	t.Helper()
	return useTokenCheckAnswer(t, status, map[string]string{"type": "state_unavailable", "message": message})
}

func useTokenCheckAnswer(t *testing.T, status int, answer any) *tokenCheckService {
	t.Helper()
	s := &tokenCheckService{}
	oldID, oldHTTP := serviceReadIdentity, personProxyHTTP
	serviceReadIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: identityTokenFixture}, nil
	}
	personProxyHTTP = &http.Client{Transport: tokenCheckTransport{s: s, status: status, answer: answer}}
	t.Cleanup(func() { serviceReadIdentity, personProxyHTTP = oldID, oldHTTP })
	return s
}

// accepted and refused are the verdicts of the legacy credential.
func tokenAccepted(name string) creds.PersonCheckToken {
	return creds.PersonCheckToken{Name: name, Accepted: true}
}

func tokenRefusedBy(name, why string) creds.PersonCheckToken {
	return creds.PersonCheckToken{Name: name, Message: why}
}

// F6: the Bitbucket token probe is one question to the service's check route,
// made with the person's own identity; the bundle is never opened.
func TestBitbucketProbeAsksTheService(t *testing.T) {
	r := newBrokeringRig(t)
	svc := useTokenCheck(t, tokenAccepted(config.BitbucketSecret))

	o, err := r.doctor(t, "--check-bitbucket-token")
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	if svc.calls() != 1 {
		t.Fatalf("the check route was asked %d time(s), want one", svc.calls())
	}
	if got := svc.asks[0]; got.Check != creds.PersonCheckTokens {
		t.Errorf("the question was %+v, want the bitbucket-tokens check", got)
	}
	if svc.auth[0] != "Bearer "+identityTokenFixture {
		t.Errorf("the call did not carry the person's identity: %q", svc.auth[0])
	}
	if cs := checksByID(o, "bundle-bitbucket-token"); len(cs) != 1 || !cs[0].OK {
		t.Errorf("bundle-bitbucket-token = %+v, want one ok check", cs)
	}
	if vs := checksByID(o, "bitbucket-token-valid"); len(vs) != 1 || !vs[0].OK {
		t.Errorf("bitbucket-token-valid = %+v, want one ok check", vs)
	}
	// Two opens, both doctor's own: the routing check's stored read and the
	// account-in-bundle check's names read (doctorAccountBundleChecks). The probe
	// adds none: it asks the service.
	opened := 0
	for _, id := range r.sm.Accessed() {
		if strings.Contains(id, "bundle") {
			opened++
		}
	}
	if opened != 2 {
		t.Errorf("the bundle was opened %d times, want 2 (the two doctor checks): the probe asks the service, which holds the tokens", opened)
	}
}

// A refusal the service words itself keeps its words: it is not "could not be
// reached", and it names no value.
func TestBitbucketProbeKeepsTheServicesRefusal(t *testing.T) {
	r := newBrokeringRig(t)
	useTokenCheckRefusal(t, http.StatusServiceUnavailable,
		"this service probes the Bitbucket tokens 6 times an hour per instance, and has probed as often as that")

	o, err := r.doctor(t, "--check-bitbucket-token")
	if err != nil {
		t.Fatalf("a warning must not fail doctor without --strict: %v", err)
	}
	cs := checksByID(o, "bundle-bitbucket-token")
	if len(cs) != 1 || cs[0].OK || cs[0].Severity != "warning" {
		t.Fatalf("bundle-bitbucket-token = %+v, want one warning", cs)
	}
	if !strings.Contains(cs[0].Problem, "6 times an hour") || strings.Contains(cs[0].Problem, "could not be reached") {
		t.Errorf("the service's own sentence is lost: %q", cs[0].Problem)
	}
	if vs := checksByID(o, "bitbucket-token-valid"); len(vs) != 0 {
		t.Errorf("a refused probe produced a verdict: %+v", vs)
	}
}

// The service's own reason reaches the line: an expired token and one that does
// not cover a repository are not both "Bitbucket refuses".
func TestBitbucketProbeShowsTheServicesReason(t *testing.T) {
	for _, why := range []string{"the token has expired", "the token does not cover repository workspace-a/repo-a"} {
		t.Run(why, func(t *testing.T) {
			r := newBrokeringRig(t)
			useTokenCheck(t, tokenRefusedBy(config.BitbucketSecret, why))

			o, err := r.doctor(t, "--check-bitbucket-token")
			if err != nil {
				t.Fatalf("doctor: %v", err)
			}
			vs := checksByID(o, "bitbucket-token-valid")
			if len(vs) != 1 || vs[0].OK || !strings.Contains(vs[0].Problem, why) {
				t.Fatalf("bitbucket-token-valid = %+v, want the service's reason %q", vs, why)
			}
		})
	}
}
