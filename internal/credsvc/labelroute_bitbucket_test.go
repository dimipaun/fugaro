package credsvc

// The label route's Bitbucket half (labelroute_bitbucket.go, D2736, G5). The
// properties these tests hold are the ones that half's design turns on:
//
//   - the host: the repository the call names is resolved against the two
//     inventories, and a name BOTH hold is refused rather than resolved by
//     precedence (TestAmbiguousRepositoryRefused, labelHostOf);
//   - the App ID: a Bitbucket call names none and one that carries one is
//     refused, which is what lets an installation with Bitbucket alone ask for
//     the read at all (TestBitbucketGetRefusesAnAppID);
//   - the act: `get` answers the state alone — open, merged or closed, as the
//     host's own adapter spells it — and the four acts around it are refused as
//     unsupported rather than answered with an empty success
//     (TestLabelGetServesBitbucketState,
//     TestLabelListAddRemoveRefuseBitbucketAsUnsupported);
//   - the token: the bundle's own, chosen by the proxy's selection, and never
//     minted; none is a refusal and never a fallback
//     (TestBitbucketLabelUsesBundleToken, TestBitbucketGetRefusesWithoutToken,
//     D3903, G25), and it is nowhere a caller or an operator can read it
//     (TestBitbucketLabelGetNeverReturnsAToken, D2439);
//   - the line: every verified call writes exactly one, and a Bitbucket `get`'s
//     names the Bitbucket token and not the App key
//     (TestBitbucketGetAuditNamesToken, TestBitbucketLabelGetAuditsEveryCall);
//   - the class: the orchestrator daemon and nobody else
//     (TestBitbucketLabelGetRefusesOtherClasses);
//   - the route's own answer: routeAct(LabelPath) is unchanged, so a GitHub
//     line reads exactly as it did before the second host existed
//     (TestRouteActLabelPathUnchanged).
//
// The fake below stands in for the two hosts this act reaches — bitbucket.org
// for the (never reached) consumer exchange and api.bitbucket.org for the pull request read —
// through a transport that refuses every other destination, and it records the
// host the service BUILT, so "the read never happened" and "the mint was asked
// once" are claims a test reads rather than assumes. Everything here is
// hermetic (Convention 9), and no literal is, or looks like, a credential
// (Convention 2): the token comes from fakeCred.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

// bbtokenName is the bundle's legacy Bitbucket token, the credential a line names.
const bbtokenName = "bitbucket-token"

// labelBitbucketTokenPath is the consumer exchange's path, spelled as the
// endpoint spells it. It is a literal on purpose: the adapter's DefaultOAuthRoot
// plus this path is what the service must reach, so a root or a path moved in
// the adapter is a test failure and not a test that follows it.
const labelBitbucketTokenPath = "/site/oauth2/access_token"

// labelBitbucketPRPrefix is the API path every pull request read is under. The
// two constants together are what the transport's host rule and the fake's own
// routing are keyed by, so a read that went to the exchange's host, or a mint
// that went to the API's, cannot be read as the other.
const labelBitbucketPRPrefix = "/2.0/repositories/"

// ---------------------------------------------------------------------------
// The fake Bitbucket
// ---------------------------------------------------------------------------

// bitbucketLabelSeen is one call the service made, as it built it: the host and
// the path BEFORE the hop to loopback, the bearer it presented, and the body.
// The host is recorded because which host an act reaches is this half's whole
// point, and the bearer because a read made with a token this route did not
// intend to use is a read that must not happen.
type bitbucketLabelSeen struct {
	host string
	path string
	auth string
	body string
}

// bitbucketLabelFake stands in for the two Bitbucket hosts the label route's
// read reaches.
type bitbucketLabelFake struct {
	t   *testing.T
	srv *httptest.Server

	mu   sync.Mutex
	seen []bitbucketLabelSeen
	// token, scopes and expires are the exchange's answer; mintStatus, when it
	// is not zero, is what the exchange refuses with instead.
	token      string
	scopes     string
	expires    int
	mintStatus int
	// state is the pull request's state word as bitbucket.org spells it, and
	// prStatus, when it is not zero, is what the read refuses with instead.
	state    string
	prStatus int
}

func newBitbucketLabelFake(t *testing.T) *bitbucketLabelFake {
	t.Helper()
	f := &bitbucketLabelFake{
		t:       t,
		token:   fakeCred(t, "bitbucket-read-token"),
		scopes:  "repository:read pullrequest:read",
		expires: 7200,
		state:   "OPEN",
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == labelBitbucketTokenPath:
			f.answerToken(w)
		case strings.HasPrefix(r.URL.Path, labelBitbucketPRPrefix):
			f.answerPull(w, r.URL.Path)
		default:
			t.Errorf("the label route's Bitbucket read reached %s, which is neither the exchange nor the API", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// answerToken is the consumer exchange's answer: the access token, its life,
// and the scopes the endpoint says it carries.
func (f *bitbucketLabelFake) answerToken(w http.ResponseWriter) {
	f.mu.Lock()
	status, token, scopes, expires := f.mintStatus, f.token, f.scopes, f.expires
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
		return
	}
	answer := map[string]any{"access_token": token, "expires_in": expires}
	if scopes != "" {
		answer["scopes"] = scopes
	}
	_ = json.NewEncoder(w).Encode(answer)
}

// answerPull is the API's answer for one pull request. The number is the last
// path segment, which is the number the call asked about: an answer for another
// one is a failure here rather than something a test has to think about.
func (f *bitbucketLabelFake) answerPull(w http.ResponseWriter, path string) {
	f.mu.Lock()
	status, state := f.prStatus, f.state
	f.mu.Unlock()
	if status != 0 {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"type":"error"}`)
		return
	}
	number, err := strconv.Atoi(path[strings.LastIndex(path, "/")+1:])
	if err != nil {
		f.t.Errorf("the label route's read named no pull request number: %s", path)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": number, "state": state, "title": "a pull request",
		"links": map[string]any{"html": map[string]any{"href": "https://example.invalid/pr/" + strconv.Itoa(number)}},
	})
}

// client is the http.Client the service under test reaches Bitbucket with:
// every call is sent to the fake whatever host the service built the URL for,
// and a call to a host that is not one of Bitbucket's two is refused rather
// than answered. That refusal is what pins the two: the token comes from
// bitbucket.org and the read goes to api.bitbucket.org, and neither is a value
// an environment or a call can move (T2.5, G10).
func (f *bitbucketLabelFake) client() *http.Client {
	base, err := url.Parse(f.srv.URL)
	if err != nil {
		panic("the fake's URL is not a URL: " + err.Error())
	}
	return &http.Client{Transport: &bitbucketLabelTransport{base: base, f: f}}
}

type bitbucketLabelTransport struct {
	base *url.URL
	f    *bitbucketLabelFake
}

func (h *bitbucketLabelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Host {
	case "bitbucket.org", "api.bitbucket.org":
	default:
		return nil, fmt.Errorf("the label route's Bitbucket read addressed %s://%s, and it reaches bitbucket.org or api.bitbucket.org alone", r.URL.Scheme, r.URL.Host)
	}
	// The call is recorded HERE and not in the handler, because it is the host
	// the service built that matters: after the hop the request carries the
	// loopback address, and a recording made there could not tell a read
	// addressed to the API from one addressed to the exchange's host.
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		_ = r.Body.Close()
	}
	h.f.mu.Lock()
	h.f.seen = append(h.f.seen, bitbucketLabelSeen{
		host: r.URL.Host, path: r.URL.Path, auth: r.Header.Get("Authorization"), body: string(body),
	})
	h.f.mu.Unlock()
	c := r.Clone(r.Context())
	c.URL.Scheme = h.base.Scheme
	c.URL.Host = h.base.Host
	c.Host = h.base.Host
	if r.Body != nil {
		c.Body = io.NopCloser(bytes.NewReader(body))
		c.ContentLength = int64(len(body))
	}
	return http.DefaultTransport.RoundTrip(c)
}

// calls is every call the fake answered, in order; mints and reads are the two
// halves of them, which is what the caching and "the read never happened"
// assertions count.
func (f *bitbucketLabelFake) calls() []bitbucketLabelSeen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bitbucketLabelSeen(nil), f.seen...)
}

func (f *bitbucketLabelFake) mints() []bitbucketLabelSeen {
	var out []bitbucketLabelSeen
	for _, c := range f.calls() {
		if c.path == labelBitbucketTokenPath {
			out = append(out, c)
		}
	}
	return out
}

func (f *bitbucketLabelFake) reads() []bitbucketLabelSeen {
	var out []bitbucketLabelSeen
	for _, c := range f.calls() {
		if strings.HasPrefix(c.path, labelBitbucketPRPrefix) {
			out = append(out, c)
		}
	}
	return out
}

// count is every call the fake answered, which is what a test compares before
// and after a call that must reach Bitbucket not at all.
func (f *bitbucketLabelFake) count() int { return len(f.calls()) }

// ---------------------------------------------------------------------------
// The fixture
// ---------------------------------------------------------------------------

// bitbucketLabelSvc is the label route's fixture wired for a Bitbucket
// repository: the route's own classes (every call below is made with the
// fixture's orchestrator daemon token), the read consumer in the bundle, and
// the two Bitbucket hosts faked behind the service's client.
func bitbucketLabelSvc(t *testing.T) (*svc, *bitbucketLabelFake) {
	t.Helper()
	return bitbucketLabelSvcWith(t, nil)
}

// bitbucketLabelSvcWith is bitbucketLabelSvc with the service's own
// configuration under the test's control, for the cases that need one wired
// differently: a bundle holding no read consumer, a consumer of another
// workspace, an inventory holding one name on both hosts, an audit log that
// cannot write.
func bitbucketLabelSvcWith(t *testing.T, mutate func(*svc, *Config)) (*svc, *bitbucketLabelFake) {
	t.Helper()
	return bitbucketLabelSvcWithFake(t, func(s *svc, cfg *Config, _ *bitbucketLabelFake) {
		if mutate != nil {
			mutate(s, cfg)
		}
	})
}

// bitbucketLabelSvcWithFake is bitbucketLabelSvcWith with the fake handed to
// the mutate as well, for the cases whose configuration is about the host: a
// mint it refuses, a read it refuses, a scope the endpoint lists.
func bitbucketLabelSvcWithFake(t *testing.T, mutate func(*svc, *Config, *bitbucketLabelFake)) (*svc, *bitbucketLabelFake) {
	t.Helper()
	f := newBitbucketLabelFake(t)
	s, _ := labelRouteSvcWith(t, func(s *svc, cfg *Config) {
		doc := labelBundleDoc(t, f.token)
		// The published policy is what resolves the host (D3741): both spellings
		// of each name are admitted, so the fixture's GitHub repository resolves
		// to GitHub and its Bitbucket one to Bitbucket.
		s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(
			testRepo, testCanonical(t, testBitbucketRepo)))
		cfg.Client = f.client()
		s.src.docs = [][]byte{doc}
		if mutate != nil {
			mutate(s, cfg, f)
		}
	})
	return s, f
}

// labelBundleDoc is the fixture's bundle: the legacy Bitbucket token beside the
// GitHub App key, which is what an installation serving both hosts holds. The
// token's value is answered back by the fake as the bearer it expects, so a
// test can hold the read to it without writing it down (Convention 2).
func labelBundleDoc(t *testing.T, token string) []byte {
	t.Helper()
	return append(mintBundleDoc(t), []byte(config.BitbucketSecret+": "+token+"\n")...)
}

// bitbucketLabelBody is one label call's body as a BITBUCKET client sends it:
// the fields the daemon writes, the App ID field present and EMPTY, and nothing
// else. It is spelled here rather than marshalled from the service's own struct
// so a rename on either side is a test failure — and the empty app_id is what
// the daemon's own client really sends (creds.LabelRequest.AppID carries no
// omitempty), which is why the route has to read an empty one as "no App ID
// named" rather than as a malformed ID.
func bitbucketLabelBody(repo, action string, number int, name, runID string) string {
	body := `{"repository":` + strconv.Quote(repo) + `,"action":` + strconv.Quote(action) + `,"app_id":""`
	if number != 0 {
		body += `,"number":` + strconv.Itoa(number)
	}
	if name != "" {
		body += `,"name":` + strconv.Quote(name)
	}
	if runID != "" {
		body += `,"run_id":` + strconv.Quote(runID)
	}
	return body + "}"
}

// bitbucketCall sends one Bitbucket body as the fixture's orchestrator daemon.
func (s *svc) bitbucketCall(t *testing.T, body string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.labelCall(t, body, mutate...)
}

// bitbucketGet is one `get` of the fixture's Bitbucket repository: the
// fixture's own orchestrator token, no App ID, and the number the test names.
func (s *svc) bitbucketGet(t *testing.T, number int, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.bitbucketCall(t, bitbucketLabelBody(testBitbucketRepo, creds.LabelActionGet, number, "", ""), mutate...)
}

// ---------------------------------------------------------------------------
// The host
// ---------------------------------------------------------------------------

// TestAmbiguousRepositoryRefused: a name the project admits on BOTH hosts is
// refused rather than resolved by precedence.
//
// The host is what the name cannot say: "acme/shared" is two canonical
// repositories — github/acme/shared and bitbucket/acme/shared — and the project's
// allow_repos may admit either, both or neither (D3741). A route that preferred
// one would answer a read of the OTHER host's pull request — another
// repository's state, silently — and the refusal is the only answer that cannot
// be wrong.
//
// It is taken before the rate, the bundle and the mint: an ambiguous name is a
// call this service cannot address, so no credential is read for it and neither
// host is reached.
func TestAmbiguousRepositoryRefused(t *testing.T) {
	const shared = "acme/shared"
	s, f := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(
			"github/"+shared, "bitbucket/"+shared, testCanonical(t, testBitbucketRepo)))
	})
	resp, body := s.bitbucketCall(t, bitbucketLabelBody(shared, creds.LabelActionGet, 7, "", ""))
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("an ambiguous repository was answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != ErrorRequestRefused {
		t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorRequestRefused, e.Message)
	}
	if !strings.Contains(e.Message, ErrLabelAmbiguousRepository.Error()) {
		t.Errorf("the refusal is %q, want it to name the ambiguity (%q)", e.Message, ErrLabelAmbiguousRepository.Error())
	}
	if n := f.count(); n != 0 {
		t.Errorf("an ambiguous repository reached Bitbucket %d times, want none: %+v", n, f.calls())
	}
	if n := len(s.auditLines(t)); n != 1 {
		t.Errorf("the refused call wrote %d audit lines, want exactly one", n)
	}

	// A name ONE inventory holds is not ambiguous, and the same call reaches
	// the host that holds it: the case above would also pass on a route that
	// refused every repository.
	resp, body = s.bitbucketGet(t, 7)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the fixture's own Bitbucket repository was refused: HTTP %d %s", resp.StatusCode, body)
	}
}

// TestWildcardPolicyRefusesEveryNameAsAmbiguous: an allow_repos wildcard admits
// both spellings of every name, and nothing breaks that tie any more (T8, R1).
//
// "*" is ValidPattern's "allow every repository", so every call reaches
// labelHostOf with both spellings admitted. The installation's table is what
// named the host in phase 1 and is gone, so a wildcard policy leaves every label
// call ambiguous and the refusal is the only answer that cannot be wrong.
func TestWildcardPolicyRefusesEveryNameAsAmbiguous(t *testing.T) {
	s, _ := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) {
		// The project's own allow-list carries the wildcard; an ACCOUNT's list
		// cannot (Decode refuses one there, D3), so the accounts name the
		// fixture's repositories exactly, as every other fixture does.
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(
			`["*"]`,
			`"default": {"allow_repos": ["`+testRepo+`"]},
				"`+testAccount+`": {"allow_repos": ["`+testRepo+`"]}`))
	})

	for _, repo := range []string{testBitbucketRepo, "acme/shared"} {
		resp, body := s.bitbucketCall(t, bitbucketLabelBody(repo, creds.LabelActionGet, 7, "", ""))
		if resp.StatusCode != StatusRequestRefused {
			t.Fatalf("%s was answered %d under a wildcard policy, want %d: %s", repo, resp.StatusCode, StatusRequestRefused, body)
		}
		if e := refusal(t, resp.StatusCode, body); !strings.Contains(e.Message, ErrLabelAmbiguousRepository.Error()) {
			t.Errorf("the refusal is %q, want it to name the ambiguity (%q)", e.Message, ErrLabelAmbiguousRepository.Error())
		}
	}
}

// ---------------------------------------------------------------------------
// The App ID
// ---------------------------------------------------------------------------

// TestBitbucketGetRefusesAnAppID: a Bitbucket call names no App ID, and one
// that carries an App ID is refused rather than performed.
//
// There is no GitHub App on that host, so an App ID beside a Bitbucket
// repository is either a caller that resolved its repository wrongly or a field
// this contract must not let a Bitbucket call carry — and both are refusals: a
// field quietly dropped would have the caller believing it named an App whose
// key signed the read, and no key of any App is what performs this act.
//
// The refusal is a request refusal and not an outage: the call is one this
// route does not take, so nothing is minted and no pull request is read.
func TestBitbucketGetRefusesAnAppID(t *testing.T) {
	s, f := bitbucketLabelSvc(t)
	body := `{"repository":` + strconv.Quote(testBitbucketRepo) + `,"action":"` + creds.LabelActionGet +
		`","app_id":"` + testAppID + `","number":7}`
	resp, ans := s.bitbucketCall(t, body)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("a Bitbucket call carrying an App ID was answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, ans)
	}
	e := refusal(t, resp.StatusCode, ans)
	if e.Error != ErrorRequestRefused {
		t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorRequestRefused, e.Message)
	}
	if !strings.Contains(e.Message, "App ID") {
		t.Errorf("the refusal is %q, and it must say which field the call must not carry", e.Message)
	}
	if n := f.count(); n != 0 {
		t.Errorf("a call carrying an App ID reached Bitbucket %d times, want none: %+v", n, f.calls())
	}
	lines := s.auditLines(t)
	if len(lines) != 1 {
		t.Fatalf("the refused call wrote %d audit lines, want exactly one", len(lines))
	}
	// The line names the host's own credential and not the App key the field
	// beside it belongs to: the host IS resolved by the time this rule is asked,
	// so the act this line records is a Bitbucket one, performed with the read
	// consumer — which is also the only credential of the two an installation
	// with Bitbucket alone holds.
	if got := auditField(lines[0], "credential"); got != bbtokenName {
		t.Errorf("the line for an App ID refused on a Bitbucket call names %q as its credential, want %q", got, bbtokenName)
	}

	// The GitHub repository of the same fixture takes an App ID and is refused
	// without one (the route's own rule, unchanged, and pinned in
	// TestLabelRouteRefusesACallItCannotRead): a Bitbucket client is the one
	// that names none.
	resp, ans = s.labelCall(t, bitbucketLabelBody(testRepoPath, creds.LabelActionGet, 7, "", ""))
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("a GitHub call with no App ID was answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, ans)
	}
}

// ---------------------------------------------------------------------------
// The act
// ---------------------------------------------------------------------------

// TestLabelGetServesBitbucketState: `get` is the one act a Bitbucket repository
// answers, and it answers the state alone — open, merged or closed, in
// gitprov.PRState's own spelling, which is what the daemon's syncer compares
// against (R5, R8).
//
// The four state words are the whole of the host's mapping and the two ends of
// the danger in it: DECLINED and SUPERSEDED are closed, which is what clears a
// pull request's labels, and an adapter that read either as merged would have
// the daemon folding a declined pull request as landed. The read is asserted to
// be ONE call to api.bitbucket.org — the API's host and not the exchange's.
func TestLabelGetServesBitbucketState(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state string
		want  gitprov.PRState
	}{
		{name: "open", state: "OPEN", want: gitprov.PROpen},
		{name: "merged", state: "MERGED", want: gitprov.PRMerged},
		{name: "declined", state: "DECLINED", want: gitprov.PRClosed},
		{name: "superseded", state: "SUPERSEDED", want: gitprov.PRClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := bitbucketLabelSvc(t)
			f.state = tc.state
			resp, body := s.bitbucketGet(t, 7)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the Bitbucket read was refused: HTTP %d %s", resp.StatusCode, body)
			}
			ans := labelAnswer(t, body)
			if len(ans.PullRequests) != 1 {
				t.Fatalf("the read answered %d pull requests, want the one it was asked about: %+v", len(ans.PullRequests), ans.PullRequests)
			}
			pr := ans.PullRequests[0]
			if pr.Number != 7 {
				t.Errorf("the read answered pull request %d, want 7", pr.Number)
			}
			if pr.State != string(tc.want) {
				t.Errorf("the %s pull request was answered %q, want %q", tc.name, pr.State, tc.want)
			}
			if len(pr.Labels) != 0 {
				t.Errorf("the Bitbucket answer carries the labels %v, and that host has none", pr.Labels)
			}
			if strings.Contains(string(body), "labels\":null") {
				t.Errorf("the answer carries a null label field, want the empty list this host really answered: %s", body)
			}
			reads := f.reads()
			if len(reads) != 1 {
				t.Fatalf("the read reached the API %d times, want one: %+v", len(reads), f.calls())
			}
			if reads[0].host != "api.bitbucket.org" {
				t.Errorf("the read was addressed to %q, want api.bitbucket.org", reads[0].host)
			}
			if want := labelBitbucketPRPrefix + testWorkspace + "/repo-a/pullrequests/7"; reads[0].path != want {
				t.Errorf("the read's path = %q, want %q", reads[0].path, want)
			}
			if mints := f.mints(); len(mints) != 0 {
				t.Errorf("the exchange = %+v, want none", mints)
			}
		})
	}
}

// TestLabelListAddRemoveRefuseBitbucketAsUnsupported: the four acts around the
// read are refused on a Bitbucket repository rather than answered with an empty
// success (R7, ErrLabelUnsupported).
//
// An empty answer would read as an act that was performed — the daemon's own
// provider makes a no-op of them, which is right for ITS caller and wrong for a
// service that was asked to perform one — and a listing that answered no pull
// requests would have the syncer compute a difference against nothing. The
// refusal comes BEFORE the rate and before the bundle: a call this host has no
// answer for is not an act, so no credential is read and no rate is spent.
func TestLabelListAddRemoveRefuseBitbucketAsUnsupported(t *testing.T) {
	s, f := bitbucketLabelSvc(t)
	run := s.run
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "list", body: bitbucketLabelBody(testBitbucketRepo, creds.LabelActionList, 0, "", "")},
		{name: "ensure", body: bitbucketLabelBody(testBitbucketRepo, creds.LabelActionEnsure, 0, wantRunningName, "")},
		{name: "add", body: bitbucketLabelBody(testBitbucketRepo, creds.LabelActionAdd, 7, wantRunningName, run)},
		{name: "remove", body: bitbucketLabelBody(testBitbucketRepo, creds.LabelActionRemove, 7, wantFailedName, run)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, lines := f.count(), len(s.auditLines(t))
			resp, body := s.bitbucketCall(t, tc.body)
			if resp.StatusCode != StatusUnavailable {
				t.Fatalf("the %s act on a Bitbucket repository was answered %d, want %d: %s", tc.name, resp.StatusCode, StatusUnavailable, body)
			}
			e := refusal(t, resp.StatusCode, body)
			if e.Error != ErrorStateUnavailable {
				t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorStateUnavailable, e.Message)
			}
			if !strings.Contains(e.Message, ErrLabelUnsupported.Error()) {
				t.Errorf("the refusal is %q, want it to name the unsupported host (%q)", e.Message, ErrLabelUnsupported.Error())
			}
			if after := f.count(); after != before {
				t.Errorf("the refused %s act reached Bitbucket %d times, want none", tc.name, after-before)
			}
			if got := len(s.auditLines(t)); got != lines+1 {
				t.Errorf("the refused %s act wrote %d audit lines, want exactly one", tc.name, got-lines)
			}
		})
	}

	// The same four acts on a GitHub repository are SERVED, which is what makes
	// these refusals a fact about the host rather than about the acts. That half
	// is the route's own tests' (TestLabelRouteReadsTheAdaptersAnswer,
	// TestLabelRouteEnsureUsesFixedText): this fixture's client reaches the two
	// Bitbucket hosts alone, so the two ends of one route are held apart by the
	// fake each reaches.
}

// ---------------------------------------------------------------------------
// The token
// ---------------------------------------------------------------------------

// TestBitbucketGetRefusesWithoutToken: a bundle that holds no Bitbucket token
// is a refusal and never a fallback to another entry (D143). Nothing is read.
func TestBitbucketGetRefusesWithoutToken(t *testing.T) {
	s, f := bitbucketLabelSvcWith(t, func(s *svc, cfg *Config) {
		s.src.docs = [][]byte{mintBundleDoc(t)}
	})
	resp, body := s.bitbucketGet(t, 7)
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("a read with no Bitbucket token was answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
	}
	if e := refusal(t, resp.StatusCode, body); e.Error != ErrorStateUnavailable {
		t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorStateUnavailable, e.Message)
	}
	if n := f.count(); n != 0 {
		t.Errorf("a read with no Bitbucket token reached Bitbucket %d times, want none: %+v", n, f.calls())
	}
	// The line names the credential the act would have been performed with:
	// this is a Bitbucket act, and its credential is the read consumer whether
	// or not the bundle turned out to hold one.
	if line := s.onlyAuditLine(t); auditField(line, "credential") != bbtokenName {
		t.Errorf("the audit line = %v, want the Bitbucket token as the credential", line)
	}
}

// TestBitbucketLabelUsesBundleToken: the read is made with the bundle's own
// Bitbucket token, and nothing is minted (D3903, G25).
//
// The bundle holds no read consumer at all, so a route that still minted would
// refuse; the exchange host is asserted untouched too, which is the red step: a
// call to bitbucket.org's token endpoint fails this.
func TestBitbucketLabelUsesBundleToken(t *testing.T) {
	s, f := bitbucketLabelSvc(t)
	for i := 0; i < 2; i++ {
		resp, body := s.bitbucketGet(t, 7)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("Bitbucket read %d was refused: HTTP %d %s", i+1, resp.StatusCode, body)
		}
	}
	if got := len(f.mints()); got != 0 {
		t.Fatalf("the route exchanged a consumer %d times, want none: %+v", got, f.calls())
	}
	reads := f.reads()
	if len(reads) != 2 {
		t.Fatalf("the route read the pull request %d times, want two", len(reads))
	}
	for i, read := range reads {
		if read.host != "api.bitbucket.org" || read.auth != "Bearer "+f.token {
			t.Errorf("read %d = %+v, want api.bitbucket.org with the bundle's token as its bearer", i+1, read)
		}
	}
	if got := auditField(s.auditLines(t)[0], "credential"); got != "bitbucket-token" {
		t.Errorf("the line's credential = %q, want the bundle's token name", got)
	}
}

// ---------------------------------------------------------------------------
// The line
// ---------------------------------------------------------------------------

// TestBitbucketGetAuditNamesToken: a Bitbucket `get`'s line names the
// READ CONSUMER as its credential and not the App key.
//
// The line is what an operator greps to see which credential an act was
// performed with, and this act's is the installation's read consumer (D2736):
// an installation with Bitbucket alone holds no App key at all, so a line
// naming one would claim a credential this route never read. The purpose is the
// route's own and is unchanged — the act is this route's, and the host is not
// part of it.
func TestBitbucketGetAuditNamesToken(t *testing.T) {
	s, _ := bitbucketLabelSvc(t)
	resp, body := s.bitbucketGet(t, 7)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the Bitbucket read was refused: HTTP %d %s", resp.StatusCode, body)
	}
	line := s.onlyAuditLine(t)
	if got := auditField(line, "credential"); got != bbtokenName {
		t.Errorf("the line's credential = %q, want %q (the App key is the GitHub acts' and was never read)", got, bbtokenName)
	}
	if got := auditField(line, "purpose"); got != PurposeLabel {
		t.Errorf("the line's purpose = %q, want %q", got, PurposeLabel)
	}
	if got, want := auditField(line, "repository"), bitbucketSlug(t, testBitbucketRepo); got != want {
		t.Errorf("the line's repository = %q, want the installation's slug %q", got, want)
	}
	// Neither a run nor a job: the caller is the installation's orchestrator
	// daemon, which holds no run identity and is not a job of this installation.
	for _, field := range []string{"run", "job"} {
		if got := auditField(line, field); got != "" {
			t.Errorf("the line carries a %s (%q), and this route's caller has none", field, got)
		}
	}
}

// TestBitbucketLabelGetAuditsEveryCall: once a caller is verified, every call
// writes exactly one line, served or refused (C1.13) — no path writes zero and
// no path writes two.
//
// The five calls below are the five shapes a Bitbucket call can end in: a read
// that was performed, one this route refuses for its shape, one it has no answer
// for, one the bundle cannot serve and one the host refused. Each is a line, and
// the line's status is the answer's own.
func TestBitbucketLabelGetAuditsEveryCall(t *testing.T) {
	get := bitbucketLabelBody(testBitbucketRepo, creds.LabelActionGet, 7, "", "")
	for _, tc := range []struct {
		name string
		body string
		want int
		// credential is what the line names: the read consumer for every call
		// whose HOST was resolved, and the route's own GitHub answer for the one
		// refused before the repository was resolved at all.
		credential string
		mutate     func(*svc, *Config, *bitbucketLabelFake)
	}{
		{name: "performed", body: get, want: http.StatusOK, credential: bbtokenName},
		{
			name: "a shape this route does not read", want: StatusRequestRefused,
			body:       bitbucketLabelBody(testBitbucketRepo, creds.LabelActionGet, 0, "", ""),
			credential: config.GitHubAppKeySecret,
		},
		{
			name: "an act this host has no answer for", want: StatusUnavailable,
			body:       bitbucketLabelBody(testBitbucketRepo, creds.LabelActionList, 0, "", ""),
			credential: bbtokenName,
		},
		{
			name: "a bundle holding no Bitbucket token", body: get, want: StatusUnavailable,
			credential: bbtokenName,
			mutate:     func(s *svc, cfg *Config, f *bitbucketLabelFake) { s.src.docs = [][]byte{mintBundleDoc(t)} },
		},
		{
			name: "a read the host refused", body: get, want: StatusUnavailable,
			credential: bbtokenName,
			mutate:     func(s *svc, cfg *Config, f *bitbucketLabelFake) { f.prStatus = http.StatusInternalServerError },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := bitbucketLabelSvcWithFake(t, tc.mutate)
			resp, body := s.bitbucketCall(t, tc.body)
			if resp.StatusCode != tc.want {
				t.Fatalf("the %s call was answered %d, want %d: %s", tc.name, resp.StatusCode, tc.want, body)
			}
			line := s.onlyAuditLine(t)
			if got := auditField(line, "credential"); got != tc.credential {
				t.Errorf("the %s call's line names %q as its credential, want %q", tc.name, got, tc.credential)
			}
		})
	}
}

// TestBitbucketLabelGetNeverReturnsAToken: the token this route mints never
// leaves this process — not in an answer, not in an audit line and not in the
// service's own log — and neither key nor secret of the read consumer does.
//
// That is the whole reason this route performs the act itself rather than
// handing a credential to the daemon (D2439, F5): the daemon asks for a state
// and receives one. The positive half is asserted too, because "no token
// anywhere" would also pass on a route that read nothing: the pull request read
// really was made, and with this token as its bearer.
func TestBitbucketLabelGetNeverReturnsAToken(t *testing.T) {
	s, f := bitbucketLabelSvc(t)
	resp, body := s.bitbucketGet(t, 7)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the Bitbucket read was refused: HTTP %d %s", resp.StatusCode, body)
	}
	reads := f.reads()
	if len(reads) != 1 {
		t.Fatalf("the read reached the API %d times, want one: %+v", len(reads), f.calls())
	}
	if reads[0].auth != "Bearer "+f.token {
		t.Errorf("the read presented %q, want the bundle's token as its bearer", reads[0].auth)
	}
	for _, value := range []string{f.token} {
		if strings.Contains(string(body), value) {
			t.Error("the answer carries a credential's value")
		}
		if strings.Contains(s.audit.String(), value) {
			t.Error("an audit line carries a credential's value")
		}
		if strings.Contains(s.logs.String(), value) {
			t.Error("the service's log carries a credential's value")
		}
	}
}

// ---------------------------------------------------------------------------
// The class
// ---------------------------------------------------------------------------

// TestBitbucketLabelGetRefusesOtherClasses: the orchestrator daemon is the only
// caller of this act, whatever audience the token carries (E16, D2049, F19).
//
// The three tokens below are the credentials another class presents — a run's
// own job account, a person, the installation's coordinator — and every one is
// refused before anything is read: no line, because a line names a VERIFIED
// caller and there is none, and no call to Bitbucket. The daemon's own token on
// the same fixture is served, because a class test that only refused callers
// would pass on a route that refused everyone.
func TestBitbucketLabelGetRefusesOtherClasses(t *testing.T) {
	s, f := bitbucketLabelSvc(t)
	callers := []struct {
		name  string
		token func() string
	}{
		{name: "job", token: func() string { return s.jobToken() }},
		{name: "person", token: func() string { return s.personToken(testPersonAccount) }},
		{name: "coordinator", token: func() string { return s.personToken(testCoordinatorAccount) }},
	}
	for _, caller := range callers {
		t.Run(caller.name, func(t *testing.T) {
			before, lines := f.count(), len(s.auditLines(t))
			resp, body := s.callPerson(t, LabelPath,
				bitbucketLabelBody(testBitbucketRepo, creds.LabelActionGet, 7, "", ""), caller.token())
			if resp.StatusCode != StatusUnverified {
				t.Fatalf("a %s caller was answered %d on the label route, want %d: %s", caller.name, resp.StatusCode, StatusUnverified, body)
			}
			if e := refusal(t, resp.StatusCode, body); e.Error != ErrorUnverifiedJobIdentity {
				t.Errorf("the %s caller's refusal is %q, want %q: %s", caller.name, e.Error, ErrorUnverifiedJobIdentity, e.Message)
			}
			if got := len(s.auditLines(t)); got != lines {
				t.Errorf("a refused %s caller wrote %d audit lines, want none: nothing is verified yet", caller.name, got-lines)
			}
			if after := f.count(); after != before {
				t.Errorf("a refused %s caller reached Bitbucket %d times, want none", caller.name, after-before)
			}
		})
	}
	if resp, body := s.bitbucketGet(t, 7); resp.StatusCode != http.StatusOK {
		t.Fatalf("the orchestrator daemon was refused the Bitbucket read: HTTP %d %s", resp.StatusCode, body)
	}
}

// ---------------------------------------------------------------------------
// The route's own answer
// ---------------------------------------------------------------------------

// TestRouteActLabelPathUnchanged: the second host changed WHICH credential a
// Bitbucket act's line names and nothing about the route's own answer.
//
// routeAct(LabelPath) is what every GitHub act of this route has always been
// keyed by, and the console, the history and an operator's greps read those
// lines by it; a Bitbucket `get` names the read consumer through labelCredential
// instead, which is a decision about one host's acts and not a change to the
// rule. The read mint's own line is asserted beside it so that the two
// credentials cannot be swapped by a later edit.
func TestRouteActLabelPathUnchanged(t *testing.T) {
	purpose, credential := routeAct(LabelPath)
	if purpose != PurposeLabel || credential != config.GitHubAppKeySecret {
		t.Errorf("routeAct(%s) = (%q, %q), want (%q, %q)", LabelPath, purpose, credential, PurposeLabel, config.GitHubAppKeySecret)
	}
	if got := labelCredential(false); got != credential {
		t.Errorf("labelCredential(GitHub) = %q, want the route's own answer %q", got, credential)
	}
	if got := labelCredential(true); got != bbtokenName {
		t.Errorf("labelCredential(Bitbucket) = %q, want %q", got, bbtokenName)
	}
	if rp, rc := routeAct(BitbucketReadPath); rp != PurposeBitbucketRead || rc != BitbucketReadConsumerSecret {
		t.Errorf("routeAct(%s) = (%q, %q), want (%q, %q)", BitbucketReadPath, rp, rc, PurposeBitbucketRead, BitbucketReadConsumerSecret)
	}
	if purpose == PurposeBitbucketRead {
		t.Error("the label route and the read mint share a purpose, so a line cannot tell the two acts apart")
	}
}

// TestBitbucketLabelAdmitsByThePublishedPolicy: the label route's Bitbucket
// half resolves its repository with AdmitRepo against the project's published
// allow_repos per call (D3741, R3). The installation's table is gone (T8, R1),
// so the policy is the whole of the answer: a repository the policy admits is
// served, one it has stopped admitting is refused before bitbucket.org is
// reached, an unreadable policy is the service's own failure, and a project with
// no published policy admits nothing (fail closed).
func TestBitbucketLabelAdmitsByThePublishedPolicy(t *testing.T) {
	t.Run("a repository the policy admits is served", func(t *testing.T) {
		s, f := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testCanonical(t, testBitbucketRepo)))
		})
		resp, body := s.bitbucketGet(t, 7)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the policy admits %s and the read was refused: HTTP %d %s", testBitbucketRepo, resp.StatusCode, body)
		}
		if n := len(f.reads()); n != 1 {
			t.Errorf("the service read %d pull requests, want exactly one", n)
		}
	})

	t.Run("a repository the policy does not admit is refused", func(t *testing.T) {
		s, f := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testCanonical(t, testElsewhereRepo)))
		})
		resp, body := s.bitbucketGet(t, 7)
		if resp.StatusCode != StatusRequestRefused {
			t.Fatalf("the policy does not admit %s and the read was answered: HTTP %d %s", testBitbucketRepo, resp.StatusCode, body)
		}
		if e := refusal(t, resp.StatusCode, body); !strings.Contains(e.Message, ErrLabelUnknownRepository.Error()) {
			t.Errorf("the refusal is %q, want it to name the class it refused (%s)", e.Message, ErrLabelUnknownRepository.Error())
		}
		if n := f.count(); n != 0 {
			t.Errorf("the service reached Bitbucket %d times for a repository the policy stopped admitting, want none", n)
		}
	})

	t.Run("an unreadable policy is answered as unavailable", func(t *testing.T) {
		s, f := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) {
			s.policy.sharedErr = errors.New("the policy node could not be read")
		})
		resp, body := s.bitbucketGet(t, 7)
		if resp.StatusCode != StatusUnavailable {
			t.Fatalf("a policy that could not be read was answered %d, want %d: %s", resp.StatusCode, StatusUnavailable, body)
		}
		if e := refusal(t, resp.StatusCode, body); e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorStateUnavailable, e.Message)
		}
		if n := f.count(); n != 0 {
			t.Errorf("the service reached Bitbucket %d times with no policy, want none", n)
		}
	})

	t.Run("with no published policy nothing is admitted", func(t *testing.T) {
		s, f := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) {
			s.policy.sharedFound = false
		})
		if resp, body := s.bitbucketGet(t, 7); resp.StatusCode != StatusRequestRefused {
			t.Fatalf("with no published policy the read was answered: HTTP %d %s", resp.StatusCode, body)
		}
		if n := f.count(); n != 0 {
			t.Errorf("the service reached Bitbucket %d times with no published policy, want none", n)
		}
	})
}

// noTokenStatuses is a token status store with nothing recorded: no token is held.
type noTokenStatuses struct{ creds.TokenStatusStore }

func (noTokenStatuses) TokenStatuses(context.Context) (map[string]creds.TokenStatus, error) {
	return nil, nil
}

// TestLabelGetRefusesARepositoryNoTokenCovers wires the production selector, which
// the other tests here do not: a repository outside every token's coverage is
// refused with the not-covered refusal and no token is served for it.
func TestLabelGetRefusesARepositoryNoTokenCovers(t *testing.T) {
	s, f := bitbucketLabelSvcWithFake(t, func(s *svc, cfg *Config, f *bitbucketLabelFake) {
		cfg.Selector = NewBitbucketTokenStore(noTokenStatuses{}, f.client())
		s.policy.shared = decodeTestPolicy(t, proxyTokenNodeDoc(t, false,
			proxyTokenEntry(config.BitbucketTokenKey("repo"), "repo", []string{testCanonical(t, proxySiblingRepo)}, "", "")))
		doc, _ := proxyTokenBundle(t, false, "repo")
		s.src.docs = [][]byte{doc}
	})
	resp, body := s.bitbucketGet(t, 7)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("a repository no token covers was served: %s", body)
	}
	if !strings.Contains(string(body), "no Bitbucket token covers") {
		t.Errorf("the refusal is not the not-covered one: %s", body)
	}
	if n := len(f.reads()); n != 0 {
		t.Errorf("the API was read %d times for a repository no token covers", n)
	}
}
