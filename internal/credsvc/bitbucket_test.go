package credsvc

// The Bitbucket read mint's tests (BB4, B1/B2): the person caller class the
// service admits on one route, the one repository a call names, the read
// consumer the token is minted from, and the line every mint leaves.
//
// Every fixture here is built at run time: the consumer's key and secret come
// from fakeCred, and the token the fake endpoint answers with is this file's
// own text (Convention 2). No literal in this file is, or looks like, a
// credential.

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// The names these tests stand on. The workspace and the repository are names
// and not credentials: the read mint refuses a repository of another
// workspace by name (G11), and no line this service writes carries a value.
const (
	testWorkspace      = "workspace-a"
	testOtherWorkspace = "workspace-b"
	testBitbucketRepo  = testWorkspace + "/repo-a"
	testElsewhereRepo  = testOtherWorkspace + "/repo-elsewhere"
	// The people an installation admits: bare addresses and never IAM member
	// spellings, exactly as AuthConfig.PersonAccounts holds them.
	testPersonAccount = "person-1@example.invalid"
	testOtherPerson   = "person-2@example.invalid"
)

// bitbucketFake stands in for bitbucket.org's token endpoint: the one host the
// read mint's exchange reaches (T2.5, G10). It answers the client_credentials
// grant the way the endpoint does, and it records what it was asked so a test
// can hold the exchange to the path and the grant it must send.
type bitbucketFake struct {
	srv *httptest.Server

	mu       sync.Mutex
	requests []fakeExchange
	// token and scopes are the answer's, and refusal, when it is not zero, is
	// the status the endpoint refuses the grant with instead.
	token    string
	scopes   string
	refresh  string
	expires  int
	refusals int
	// key and secret are the read consumer the fixture's bundle holds, so a
	// test can hold what the exchange was asked to it without either being
	// written down.
	key, secret string
}

// fakeExchange is one exchange the fake endpoint answered: where it was sent
// and what it carried. The Authorization header is recorded because the
// consumer's own key and secret travel in it and a test asserts what the
// service sent without ever writing either down.
type fakeExchange struct {
	path   string
	grant  string
	key    string
	secret string
}

func newBitbucketFake(t *testing.T) *bitbucketFake {
	t.Helper()
	f := &bitbucketFake{
		token:   fakeCred(t, "read-token"),
		scopes:  "repository:read",
		expires: 7200,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			t.Errorf("reading the exchange: %v", err)
		}
		key, secret, _ := r.BasicAuth()
		f.mu.Lock()
		f.requests = append(f.requests, fakeExchange{
			path:   r.URL.Path,
			grant:  string(body),
			key:    key,
			secret: secret,
		})
		status, token, scopes, refresh, expires := f.refusals, f.token, f.scopes, f.refresh, f.expires
		f.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		answer := map[string]any{"access_token": token, "expires_in": expires}
		if scopes != "" {
			answer["scopes"] = scopes
		}
		if refresh != "" {
			answer["refresh_token"] = refresh
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// exchange is the http.Client the service makes its exchange with: every
// request is sent to the fake whatever host the service built the URL for, and
// a request to a host that is not Bitbucket's own OAuth root is refused rather
// than answered. That refusal is what pins the root: the route mints from the
// constant in internal/gitprov/bitbucket and from no environment value and no
// request field (T2.5, G10).
func (f *bitbucketFake) exchange() *http.Client {
	base, err := url.Parse(f.srv.URL)
	if err != nil {
		panic("the fake's URL is not a URL: " + err.Error())
	}
	return &http.Client{Transport: bitbucketTransport{base: base}}
}

type bitbucketTransport struct{ base *url.URL }

func (h bitbucketTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "bitbucket.org" {
		return nil, fmt.Errorf("the read mint exchanged a consumer with %s://%s, and a consumer is presented to bitbucket.org alone", r.URL.Scheme, r.URL.Host)
	}
	c := r.Clone(r.Context())
	c.URL.Scheme = h.base.Scheme
	c.URL.Host = h.base.Host
	c.Host = h.base.Host
	// The fake answers over a plain test listener; the client the service
	// built for the real endpoint keeps its own TLS config, which is not this
	// transport's to change, so the hop is dialled with this one.
	return (&http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}).RoundTrip(c)
}

// exchanges is what the endpoint was asked, in order.
func (f *bitbucketFake) seen() []fakeExchange {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeExchange(nil), f.requests...)
}

// bitbucketSvc is the installation under test with the read mint's three
// fixtures in place: a Bitbucket repository in its inventory, the read
// consumer in its bundle, and the people this call names admitted as the
// person class.
func bitbucketSvc(t *testing.T, people ...string) (*svc, *bitbucketFake) {
	t.Helper()
	return bitbucketSvcWith(t, nil, people...)
}

// bitbucketSvcWith is bitbucketSvc with the service's own configuration under
// the test's control, for the cases that need one wired differently: an audit
// log that cannot write, an inventory holding a second workspace's repository.
// The configuration is set here and not read off the fixture afterwards,
// because NewServer takes the Config by value: what a test changes after the
// server is built is not what the server reads.
func bitbucketSvcWith(t *testing.T, mutate func(*svc, *Config), people ...string) (*svc, *bitbucketFake) {
	t.Helper()
	f := newBitbucketFake(t)
	doc := testBundleDoc(t)
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = people
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
		// The project's published policy is the fixture's admission (D3741): the
		// read mint is asked about repositories of one workspace, and since T8 the
		// policy is the only thing that admits one.
		s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testCanonical(t, testBitbucketRepo)))
		cfg.Client = f.exchange()
		s.src.docs = [][]byte{doc}
		if mutate != nil {
			mutate(s, cfg)
		}
	})
	return s, f
}

// testSlug is one repository's slug, the key the installation's inventory holds
// it under, and testCanonical is the canonical name that inventory maps it to.
// Both are derived rather than spelled, because they are the two derivations
// the service itself resolves a repository through (task.Slug,
// projectpolicy.Canonical) and a test that spelled either could pass while the
// service looked somewhere else.
func bitbucketSlug(t *testing.T, repo string) string {
	t.Helper()
	slug, err := task.Slug(gitprov.KindBitbucket, repo)
	if err != nil {
		t.Fatalf("slug of %s: %v", repo, err)
	}
	return slug
}

func testCanonical(t *testing.T, repo string) string {
	t.Helper()
	canonical, err := projectpolicy.Canonical(gitprov.KindBitbucket, repo)
	if err != nil {
		t.Fatalf("canonical name of %s: %v", repo, err)
	}
	return canonical
}

// bodyPolicyDoc is the published policy the body-route fixtures admit
// their repositories with: the top-level allow_repos the routes read per call
// (D3741), with the shared node's accounts mirroring it so the document is one
// an operator could publish. The names are canonical — "provider/owner/name" —
// because that is the spelling allow_repos is matched in.
func bodyPolicyDoc(allow ...string) string {
	quoted := make([]string, len(allow))
	for i, a := range allow {
		quoted[i] = `"` + a + `"`
	}
	list := "[" + strings.Join(quoted, ", ") + "]"
	return testPolicyDocAllowRepos(list,
		`"default": {"allow_repos": `+list+`},
			"`+testAccount+`": {"allow_repos": `+list+`}`)
}

// personToken is the Google ID token a person presents: a token of the same
// kind Cloud Run IAM admits a caller with, naming an email and no run
// (C3.9f, BB4).
func (s *svc) personToken(email string, mutate ...func(map[string]any)) string {
	claims := []func(map[string]any){func(c map[string]any) { c["email"] = email }}
	return s.jobToken(append(claims, mutate...)...)
}

// callPerson sends one call as a person: a Google ID token in Authorization
// and nothing else. It is the shape of every call the read mint answers, and
// of no call any other route has.
func (s *svc) callPerson(t *testing.T, path, body, tok string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.http.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("building the call: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	for _, m := range mutate {
		m(req)
	}
	resp, err := s.http.Client().Do(req)
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return resp, b
}

// readAnswer is the read mint's answer as a test reads it. It is deliberately
// this file's own struct and not the service's: what the contract carries is
// the test's business, and the fields are named here so a rename in the
// service is a failure and not a silent pass.
type readAnswer struct {
	Token      string `json:"token"`
	ExpiresAt  string `json:"expires_at"`
	Repository string `json:"repository"`
}

// TestNoReadConsumerRoute: the Bitbucket read mint is gone (D3903). A release
// behind that still asks for it gets the service's ordinary 404, which names
// the routes it does serve, and the call mints nothing and writes no line.
func TestNoReadConsumerRoute(t *testing.T) {
	s, f := bitbucketSvc(t, testPersonAccount)
	const path = "/v1/bitbucket/read-token"

	resp, body := s.callPerson(t, path, `{"repository":"`+testBitbucketRepo+`"}`, s.personToken(testPersonAccount))
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("the retired read route is answered %d, want 404: %s", resp.StatusCode, body)
	}
	if e := refusal(t, resp.StatusCode, body); e.Error != "not_found" || strings.Contains(e.Message, path) {
		t.Errorf("the refusal is %q %q, want not_found naming no such route", e.Error, e.Message)
	}
	if n := len(f.seen()); n != 0 {
		t.Errorf("the service exchanged a consumer %d times for a retired route, want none", n)
	}
	if got := s.audit.String(); got != "" {
		t.Errorf("the retired route wrote an audit line: %s", got)
	}
}
