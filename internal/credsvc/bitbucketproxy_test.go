package credsvc

// The Bitbucket proxy route's tests (B1.5): the one route of this service that
// carries a run's git traffic and its Bitbucket REST traffic to bitbucket.org
// with the bundle's token.
//
// Three properties are what every test here is a case of, and they are the
// three the route exists for:
//
//   - a request the rules refuse reaches bitbucket.org as ZERO bytes. The
//     push whose ref is not the run's is the sharp one (the plan's red step):
//     the ref is read in front of the pack (G2) and the refusal is taken
//     before any byte of the body is forwarded, which the fake upstream
//     proves by having seen nothing at all.
//   - the upstream call is addressed from what internal/gitproxy decided and
//     from nothing the caller sent (G13): the host is one of the adapter's
//     own two constants (pinned by a transport that refuses any other), and
//     the path is rebuilt — a caller's spelling cannot move a ref nobody
//     checked.
//   - the caller's credential never travels and the bundle's always does: the
//     Authorization header the run presented is its job's Google ID token,
//     and what bitbucket.org is shown is the bundle's token in the scheme the
//     call's own protocol uses (`x-token-auth` Basic for git, Bearer for the
//     REST API).
//
// Every credential in this file is built at run time (fakeCred, through the
// fixture's bundle) and no literal here is, or looks like, one (Convention 2).
// The object ids are git's own shape and carry nothing.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// The names these tests stand on. The workspace and the repository are the
// read mint's own (bitbucket_test.go), so the two Bitbucket routes of this
// service are tested against one installation's names rather than two.
const (
	// proxyOtherRef is a ref the run may not move, and the marker a refusal
	// must not echo.
	proxyOtherRef = "refs/heads/not-this-runs-branch"
	// proxyRefMarker is the part of proxyOtherRef a test searches the audit
	// line and the service's own log for: a refusal names the CLASS of what it
	// refused and never the caller's text (G7).
	proxyRefMarker = "not-this-runs-branch"
)

// proxyOIDs are two object ids of git's own shape, for the update requests
// below. They are object ids and not credentials: a push's ids are public the
// moment the pack lands.
const (
	proxyOldOID = "1111111111111111111111111111111111111111"
	proxyNewOID = "2222222222222222222222222222222222222222"
)

// proxyBranch is the branch the fixture's run pushed (the fb claim): the one
// ref its push may move, and the source a pull-request write must name. It is
// derived from the run id (task.BranchRE's form is fugaro/<run id>) rather
// than spelled, because the branch and the run the identity carries are one
// fact and the verifier holds them to each other.
func (s *svc) proxyBranch() string { return "fugaro/" + s.run }

// proxyPath is one call of the route, spelled as the runner's forwarder
// spells it (B1.6): the route's prefix and then the caller's own path.
func proxyPath(rest string) string { return BitbucketProxyPrefix + rest }

// proxyGitPath is the git path of the fixture's repository, as the runner's
// own remote names it.
func proxyGitPath(action string) string {
	return testBitbucketRepo + ".git/" + action
}

// proxyRESTPath is one REST path of the fixture's repository, under the API
// root the adapter's BaseURL carries.
func proxyRESTPath(rest string) string {
	return "2.0/repositories/" + testBitbucketRepo + rest
}

// pktLine is one git pkt-line. The tests build the update request's bytes
// themselves because that is what the wire carries: the runner forwards git's
// own bytes and never re-encodes them.
func pktLine(payload string) string { return fmt.Sprintf("%04x", len(payload)+4) + payload }

// proxyUpdateRequest is a receive-pack update request moving one ref, as git
// writes it: the update line and then the flush packet that ends the section.
func proxyUpdateRequest(ref string) string {
	return pktLine(proxyOldOID+" "+proxyNewOID+" "+ref) + "0000"
}

// ---------------------------------------------------------------------------
// The fake upstream
// ---------------------------------------------------------------------------

// proxyUpstream stands in for bitbucket.org and api.bitbucket.org: the two
// hosts a proxied call may reach (G13, O4). Every request is recorded with the
// host, the scheme and the path the SERVICE built — before the hop is
// rewritten to a loopback listener — and every request to any other host is
// refused rather than answered, which is what pins the two hosts: an
// owner-listed API root is not served (the plan's default for O4), so a call
// the route addressed anywhere else fails here.
type proxyUpstream struct {
	srv *httptest.Server

	mu     sync.Mutex
	seen   []proxySeen
	answer func(*http.Request) proxyAnswer
}

// proxySeen is one call the upstream was asked to serve, as it arrived.
type proxySeen struct {
	method string
	scheme string
	host   string
	path   string
	query  string
	header http.Header
	auth   string
	body   []byte
}

// proxyAnswer is what the fake answers one call with. The zero value is an
// empty 200, which is what every test that only cares about what was SENT
// wants.
type proxyAnswer struct {
	status int
	header http.Header
	body   []byte
}

func newProxyUpstream(t *testing.T) *proxyUpstream {
	t.Helper()
	p := &proxyUpstream{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		answer := p.answer
		p.mu.Unlock()
		a := proxyAnswer{}
		if answer != nil {
			a = answer(r)
		}
		if a.status == 0 {
			a.status = http.StatusOK
		}
		for k, vs := range a.header {
			w.Header()[k] = vs
		}
		w.WriteHeader(a.status)
		_, _ = w.Write(a.body)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// client is the HTTP client the service under test makes its upstream calls
// with: every call is sent to the fake whatever host the service built the URL
// for, and a call to a host that is not one of Bitbucket's two is refused.
func (p *proxyUpstream) client() *http.Client {
	base, err := url.Parse(p.srv.URL)
	if err != nil {
		panic("the fake's URL is not a URL: " + err.Error())
	}
	return &http.Client{Transport: &proxyTransport{base: base, up: p}}
}

type proxyTransport struct {
	base *url.URL
	up   *proxyUpstream
}

func (h *proxyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Host {
	case "bitbucket.org", "api.bitbucket.org":
	default:
		return nil, fmt.Errorf("the proxy addressed %s://%s, and a proxied call reaches bitbucket.org or api.bitbucket.org alone", r.URL.Scheme, r.URL.Host)
	}
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		_ = r.Body.Close()
	}
	h.up.record(proxySeen{
		method: r.Method,
		scheme: r.URL.Scheme,
		host:   r.URL.Host,
		path:   r.URL.Path,
		query:  r.URL.RawQuery,
		header: r.Header.Clone(),
		auth:   r.Header.Get("Authorization"),
		body:   body,
	})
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

func (p *proxyUpstream) record(s proxySeen) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, s)
}

// calls is what the upstream was asked, in order.
func (p *proxyUpstream) calls() []proxySeen {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]proxySeen(nil), p.seen...)
}

// count is how many calls reached the upstream at all. Zero is the number the
// refusals that must not forward a byte are held to.
func (p *proxyUpstream) count() int { return len(p.calls()) }

// only is the one call the upstream saw, failing the test when it saw none or
// more than one.
func (p *proxyUpstream) only(t *testing.T) proxySeen {
	t.Helper()
	got := p.calls()
	if len(got) != 1 {
		t.Fatalf("the upstream saw %d calls, want exactly 1", len(got))
	}
	return got[0]
}

// answerWith makes the fake answer every call the given way.
func (p *proxyUpstream) answerWith(status int, body string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answer = func(*http.Request) proxyAnswer { return proxyAnswer{status: status, body: []byte(body)} }
}

// ---------------------------------------------------------------------------
// The installation under test
// ---------------------------------------------------------------------------

// proxyPolicyDoc is the published policy of an installation that PROXIES this
// repository: the block admits it and the installation's switch is on, which
// is the two-legged admission Decide makes (G3, G9).
func proxyPolicyDoc(t *testing.T) string {
	t.Helper()
	return `{
		"version": 9,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ["` + testCanonical(t, testBitbucketRepo) + `"],
		"accounts": {"default": {"allow_repos": ["` + testCanonical(t, testBitbucketRepo) + `"]}},
		"credentials": {"fallback": "auto"},
		"bitbucket_token": {"allow_repos": ["` + testCanonical(t, testBitbucketRepo) + `"], "proxy": true}
	}`
}

// proxyBundleDoc is the installation's bundle with the upstream Bitbucket
// token in it (D506): the credential the proxy forwards with. The token is
// returned as well, so a test can hold what the upstream was shown to the
// bundle's own value without either being written down.
func proxyBundleDoc(t *testing.T) (doc []byte, token string) {
	t.Helper()
	token = fakeCred(t, "bitbucket")
	return append(testBundleDoc(t), []byte(config.BitbucketSecret+": "+token+"\n")...), token
}

// proxySvc is the installation under test, wired to proxy the fixture's
// Bitbucket repository: its job account is bound to that repository, its
// policy admits it with the proxy switch on, its bundle holds the token, and
// its client sends every upstream call to the fake above.
//
// The changes are made on the CONFIG and not on the fixture afterwards,
// because NewServer takes the Config by value (bitbucketSvcWith's rule).
func proxySvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *proxyUpstream, string) {
	t.Helper()
	up := newProxyUpstream(t)
	doc, token := proxyBundleDoc(t)
	slug := bitbucketSlug(t, testBitbucketRepo)
	canonical := testCanonical(t, testBitbucketRepo)
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		s.slug = slug
		s.repo = canonical
		cfg.JobAccounts = []JobAccount{{Email: testJobSA, Slug: slug, Repo: canonical}}
		cfg.Client = up.client()
		pol := &fakePolicy{shared: decodeTestPolicy(t, proxyPolicyDoc(t)), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
		s.src.docs = [][]byte{doc}
		for _, m := range mutate {
			m(s, cfg)
		}
	})
	return s, up, token
}

// proxyClaims is the run identity's claims: the branch the run pushes (fb) and
// the pull requests it may write (fpr). A caller that presents a run token is
// presenting these and nothing else of its own.
func proxyClaims(branch string, prs ...int) []func(map[string]any) {
	return []func(map[string]any){
		func(c map[string]any) { c["fb"] = branch },
		// fpr is an array and never null: a claim that is present and null is
		// not the array the rule reads, and a first run's empty list is what
		// the launcher writes for a run that writes no pull request.
		func(c map[string]any) { c["fpr"] = append([]int{}, prs...) },
	}
}

// proxyCall sends one call of the proxy route as the fixture's run: the job's
// Google ID token in Authorization, the run identity in its own header and the
// job name the run reports.
func (s *svc) proxyCall(t *testing.T, method, path string, body []byte, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.proxyCallAs(t, method, path, body, s.runToken(proxyClaims(s.proxyBranch())...), s.jobToken(), s.job, mutate...)
}

// proxyCallAs is proxyCall with the run token given, for the calls that
// present an identity the service refuses.
func (s *svc) proxyCallAs(t *testing.T, method, path string, body []byte, runTok, jobTok, job string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, s.http.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("building the call: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+jobTok)
	req.Header.Set(HeaderRunIdentity, runTok)
	req.Header.Set(HeaderRunJob, job)
	for _, m := range mutate {
		m(req)
	}
	resp, err := s.http.Client().Do(req)
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	defer resp.Body.Close()
	ans, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return resp, ans
}

// proxyRefused is the refusal a test expects of one call: its status, its wire
// error type, and the class its sentence names.
func proxyRefused(t *testing.T, resp *http.Response, body []byte, wantStatus int, wantType, wantClass string) WireError {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("the call answered %d, want %d (%s)", resp.StatusCode, wantStatus, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != wantType {
		t.Errorf("the refusal's type = %q, want %q", e.Error, wantType)
	}
	if !strings.Contains(e.Message, wantClass) {
		t.Errorf("the refusal's sentence = %q, and it does not name the class %q", e.Message, wantClass)
	}
	return e
}

// auditLines is every audit line the service wrote, as the JSON objects they
// are (the fixture's own handler for C1.13's lines).
func (s *svc) auditLines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(s.audit.String()), "\n") {
		if line == "" {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("the audit line is not JSON: %v (%s)", err, line)
		}
		out = append(out, ev)
	}
	return out
}

// auditField reads one field of an audit line as a string. A field the line
// does not carry reads as empty, which is how a line that names neither a
// purpose nor a credential is asserted (the two are written as empty strings
// rather than omitted: the event's fields are the contract's, and a reader
// that had to tell "absent" from "empty" would be reading a second contract).
func auditField(line map[string]any, key string) string {
	s, _ := line[key].(string)
	return s
}

// onlyAuditLine is the one line a single request must leave (G7), failing the
// test when a request wrote none or more than one.
func (s *svc) onlyAuditLine(t *testing.T) map[string]any {
	t.Helper()
	lines := s.auditLines(t)
	if len(lines) != 1 {
		t.Fatalf("the request wrote %d audit lines, want exactly 1: %v", len(lines), lines)
	}
	return lines[0]
}

// ---------------------------------------------------------------------------
// The tests
// ---------------------------------------------------------------------------

// TestBitbucketRoutePushRefusedBeforeAnyPackByte is this task's red step.
// Before this route existed the call was a 404; the property it pins is G2's:
// a push is decided on the refs its update request names, and a ref the run
// does not own is refused BEFORE any byte of the body reaches bitbucket.org.
// The fake upstream having seen NOTHING is the whole of the claim — not a
// pack that was refused after the first buffer, but a call that was never
// made.
func TestBitbucketRoutePushRefusedBeforeAnyPackByte(t *testing.T) {
	s, up, _ := proxySvc(t)
	body := proxyUpdateRequest(proxyOtherRef) + "PACK"

	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body))
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherRef)

	if n := up.count(); n != 0 {
		t.Fatalf("the upstream saw %d calls, and a refused push must forward no byte: %+v", n, up.calls())
	}
}

// TestBitbucketRouteForwardsFetch: an admitted fetch is forwarded, and what
// bitbucket.org is shown is the rebuilt URL and the bundle's token — never the
// caller's Google ID token.
func TestBitbucketRouteForwardsFetch(t *testing.T) {
	s, up, token := proxySvc(t)
	up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	if string(ans) != "001e# service=git-upload-pack\n0000" {
		t.Errorf("the answer = %q, and the upstream's bytes must be relayed unchanged", ans)
	}
	got := up.only(t)
	if got.host != "bitbucket.org" || got.scheme != "https" {
		t.Errorf("the fetch was addressed to %s://%s, want https://bitbucket.org", got.scheme, got.host)
	}
	if want := "/" + proxyGitPath("info/refs"); got.path != want {
		t.Errorf("the fetch's upstream path = %q, want %q", got.path, want)
	}
	if got.query != "service=git-upload-pack" {
		t.Errorf("the fetch's upstream query = %q, want service=git-upload-pack", got.query)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(bitbucket.GitUsername+":"+token))
	if got.auth != wantAuth {
		t.Errorf("the upstream was shown %q as its credential, want the bundle's token as git's own x-token-auth Basic", got.auth)
	}
	// Nothing of the caller's own identity travels with the call: the run
	// identity and the job name are this contract's headers, and the job's
	// Google ID token is the credential the caller presented — which the
	// Authorization assertion above reads as overwritten rather than merely
	// dropped, so the two together are the whole of "the caller's credentials
	// are dropped" (dropRequestHeaders is the belt to this brace).
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob} {
		if v := got.header.Get(h); v != "" {
			t.Errorf("the upstream was shown %s: %q, and this contract's own headers never leave the process", h, v)
		}
	}

	line := s.onlyAuditLine(t)
	if line["purpose"] != PurposeGit || line["credential"] != config.BitbucketSecret || line["status"] != StatusOK {
		t.Errorf("the audit line = %v, want the git purpose, the bundle's credential and ok", line)
	}
	if line["run"] != s.run || line["repository"] != s.slug {
		t.Errorf("the audit line = %v, want the run %q of the repository %q", line, s.run, s.slug)
	}
}

// TestBitbucketRouteForwardsOnlyTheCallsOwnQuery: the two list calls carry a
// query, and it is the CLASSIFIED query that reaches bitbucket.org — Classify
// keeps the parameters the call's own definition allows and refuses a query
// that carries any other, so a caller cannot append a parameter and have the
// upstream act on it. The refusal is asserted to forward no byte: a refused
// query is a refused call and not a call with its query trimmed.
func TestBitbucketRouteForwardsOnlyTheCallsOwnQuery(t *testing.T) {
	s, up, _ := proxySvc(t)
	up.answerWith(http.StatusOK, `{"values":[]}`)

	// A parameter this call does not define: the pull-request list carries q
	// alone, so pagelen is not the caller's to send.
	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("/pullrequests"))+"?q=state%3D%22OPEN%22&pagelen=10", nil)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
	if n := up.count(); n != 0 {
		t.Fatalf("the upstream saw %d calls, and a refused query must forward none: %+v", n, up.calls())
	}

	// The call's own parameter: forwarded, and unchanged.
	resp, ans = s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("/pullrequests"))+"?q=state%3D%22OPEN%22", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the list answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	// The comment list's own two parameters, on the path its call rebuilds.
	resp, ans = s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("/pullrequests/7/comments"))+"?pagelen=20&page=2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the comment list answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	calls := up.calls()
	if len(calls) != 2 {
		t.Fatalf("the upstream saw %d calls, want the two admitted list calls: %+v", len(calls), calls)
	}
	if want := "/2.0/repositories/" + testBitbucketRepo + "/pullrequests"; calls[0].path != want {
		t.Errorf("the list was addressed to %q, want %q", calls[0].path, want)
	}
	if calls[0].query != "q=state%3D%22OPEN%22" {
		t.Errorf("the list's upstream query = %q, want the classified q and nothing else", calls[0].query)
	}
	if want := "/2.0/repositories/" + testBitbucketRepo + "/pullrequests/7/comments"; calls[1].path != want {
		t.Errorf("the comment list was addressed to %q, want %q", calls[1].path, want)
	}
	if calls[1].query != "page=2&pagelen=20" {
		t.Errorf("the comment list's upstream query = %q, want the call's own paging parameters", calls[1].query)
	}
}

// TestBitbucketRouteForwardsFetchPack: a fetch's second call — the POST that
// carries what the run wants and brings the pack back — is forwarded the same
// way. Its body is git's own negotiation and NOT an update request: this route
// reads refs in front of a PUSH alone (G2), so a fetch body the update parser
// would refuse on is neither parsed nor refused, and every byte of it reaches
// bitbucket.org. A route that read every POST's refs would break every fetch.
func TestBitbucketRouteForwardsFetchPack(t *testing.T) {
	s, up, token := proxySvc(t)
	up.answerWith(http.StatusOK, "PACKDATA")

	body := pktLine("want "+proxyNewOID+" multi_ack_detailed side-band-64k ofs-delta") + "0000" + pktLine("done") + "0000"
	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-upload-pack")), []byte(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the fetch's pack call answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	if string(ans) != "PACKDATA" {
		t.Errorf("the answer = %q, and the pack the upstream sent must be relayed unchanged", ans)
	}
	got := up.only(t)
	if got.method != http.MethodPost {
		t.Errorf("the upstream saw %s, want POST", got.method)
	}
	if want := "/" + proxyGitPath("git-upload-pack"); got.path != want {
		t.Errorf("the fetch's pack call was addressed to %q, want %q", got.path, want)
	}
	if got.query != "" {
		t.Errorf("the fetch's pack call carried the query %q, want none", got.query)
	}
	if !bytes.Equal(got.body, []byte(body)) {
		t.Errorf("the upstream was sent %q, want the caller's own negotiation %q", got.body, body)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(bitbucket.GitUsername+":"+token))
	if got.auth != wantAuth {
		t.Errorf("the upstream was shown %q as its credential, want the bundle's token as git's own x-token-auth Basic", got.auth)
	}
}

// TestBitbucketRouteUpstreamTimeout: the route's own upstream bound, which is
// the one number the plan names for it (60 minutes, against the model path's
// 30) and the reason behind the route copying the host's client: Check 190's
// 33 MiB push is a call that legitimately takes far longer than a model call
// does, and a push cut at the model path's bound is a push the run cannot
// make. The bound is asserted to be this route's own — the shared client is
// not mutated, which is also what keeps a long push from racing every other
// route's calls.
func TestBitbucketRouteUpstreamTimeout(t *testing.T) {
	s, _, _ := proxySvc(t)
	c := s.server.bitbucketClient()
	if c.Timeout != gitUpstreamTimeout {
		t.Errorf("the route's upstream timeout = %v, want the route's own %v", c.Timeout, gitUpstreamTimeout)
	}
	if gitUpstreamTimeout <= 30*time.Minute {
		t.Errorf("the route's upstream timeout = %v, and it must be longer than the model path's 30 minutes: a push is not a model call", gitUpstreamTimeout)
	}
	if c == s.server.cfg.Client {
		t.Errorf("the route used the host's own client, want a copy carrying this route's bound")
	}
}

// TestBitbucketRouteStreamsLargePack: a push that IS the run's is forwarded
// whole — the update request that was read in front of it and then every byte
// of the pack that follows — because this route holds no pack in memory
// (Check 190's 33 MiB push is what the h2c listener and this streaming exist
// for).
func TestBitbucketRouteStreamsLargePack(t *testing.T) {
	s, up, _ := proxySvc(t)
	up.answerWith(http.StatusOK, "0000")

	head := proxyUpdateRequest("refs/heads/" + s.proxyBranch())
	pack := make([]byte, 1<<20)
	for i := range pack {
		pack[i] = byte(i)
	}
	push := append([]byte(head), pack...)

	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), push)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the push answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	got := up.only(t)
	if len(got.body) != len(push) {
		t.Fatalf("the upstream received %d bytes of the push, want %d: the section read in front of the pack must be replayed in front of it", len(got.body), len(push))
	}
	if sha256.Sum256(got.body) != sha256.Sum256(push) {
		t.Error("the bytes the upstream received are not the bytes the run sent")
	}
	if line := s.onlyAuditLine(t); line["purpose"] != PurposeGit {
		t.Errorf("the audit line = %v, want the git purpose", line)
	}
}

// TestBitbucketRouteFlushOnlyProbeIsForwarded: git's probe before a large
// chunked push (an update request of only a flush packet) moves no ref and is
// forwarded as the no-op it is (G13, B1.3). It is the one push that is allowed
// with an empty ref list, and the distinction that makes it safe is
// UpdatesRead: a push whose section nobody read has the same empty list and is
// refused.
func TestBitbucketRouteFlushOnlyProbeIsForwarded(t *testing.T) {
	s, up, _ := proxySvc(t)
	up.answerWith(http.StatusOK, "0000")

	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte("0000"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the probe answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	got := up.only(t)
	if string(got.body) != "0000" {
		t.Errorf("the upstream received %q, want the flush packet the run sent", got.body)
	}
}

// TestBitbucketRouteGzipPushRefused: a push whose body is not identity-encoded
// is refused before it is parsed. Nothing in this service decompresses (B1.3's
// contract says the caller decides this), so a gzip body is not a pkt-line
// stream and a rule that read one would be deciding on bytes it cannot see.
//
// The header is a LIST, and the guard reads all of it: one value, several
// values and a comma-separated value are each a push that was compressed, and
// the case that matters most is "identity" followed by "gzip" — a guard reading
// the header's first value alone would read that body as pkt-lines and forward
// it to bitbucket.org compressed. The other side is on the same body below:
// identity, in either spelling, is admitted.
func TestBitbucketRouteGzipPushRefused(t *testing.T) {
	for _, values := range [][]string{
		{"gzip"},
		{"identity", "gzip"},
		{"gzip, identity"},
		{"identity, gzip"},
	} {
		t.Run(strings.Join(values, " then "), func(t *testing.T) {
			s, up, _ := proxySvc(t)

			resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte("\x1f\x8b\x08\x00gzip-ish"),
				func(r *http.Request) {
					for _, v := range values {
						r.Header.Add("Content-Encoding", v)
					}
				})
			proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, refusalEncodedBody)

			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and an encoded push must forward no byte", n)
			}
		})
	}

	t.Run("identity is admitted", func(t *testing.T) {
		s, up, _ := proxySvc(t)
		up.answerWith(http.StatusOK, "0000")
		body := proxyUpdateRequest("refs/heads/"+s.proxyBranch()) + "PACK"

		resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body),
			func(r *http.Request) {
				r.Header.Add("Content-Encoding", "identity")
				r.Header.Add("Content-Encoding", "IDENTITY")
			})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("an identity-encoded push answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if n := up.count(); n != 1 {
			t.Fatalf("the upstream saw %d calls, want the one admitted push", n)
		}
	})
}

// TestBitbucketRouteUpstreamURLRebuilt is G13's property: the upstream URL is
// built from what Classify decided, never from the path the caller sent. The
// two spellings below are the two halves of it — a call whose spelling differs
// from the canonical repository (upper case) still reaches the canonical one,
// and a REST call under the API root reaches the API root this service owns.
func TestBitbucketRouteUpstreamURLRebuilt(t *testing.T) {
	s, up, _ := proxySvc(t)
	up.answerWith(http.StatusOK, "{}")

	// The caller spells the workspace and the repository in another case. The
	// repository the rules decided on is the canonical one, so that is what
	// bitbucket.org is addressed with.
	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath("Workspace-A/Repo-A.git/info/refs?service=git-upload-pack"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	git := up.only(t)
	if want := "/" + testBitbucketRepo + ".git/info/refs"; git.path != want {
		t.Errorf("the upstream path = %q, want %q: the path is rebuilt and never copied", git.path, want)
	}
	if git.query != "service=git-upload-pack" {
		t.Errorf("the upstream query = %q, want the one parameter git's advertisement carries", git.query)
	}

	// A commit read: the revision is part of the call the classification
	// decided on, and it is carried into the rebuilt path (Request.Rev).
	resp, ans = s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("/commit/abcdef1")), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the commit read answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	got := up.calls()[1]
	if got.host != "api.bitbucket.org" {
		t.Errorf("the REST call was addressed to %q, want api.bitbucket.org", got.host)
	}
	if want := "/2.0/repositories/" + testBitbucketRepo + "/commit/abcdef1"; got.path != want {
		t.Errorf("the REST call's upstream path = %q, want %q", got.path, want)
	}

	// A path the classification cannot name reaches bitbucket.org as nothing
	// at all: an encoded separator is the spelling whose meaning depends on
	// the decoder, and it is refused rather than decoded.
	resp, ans = s.proxyCall(t, http.MethodGet, proxyPath("workspace-a%2Frepo-a.git/info/refs?service=git-upload-pack"), nil)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonPathMalformed)
	if n := up.count(); n != 2 {
		t.Fatalf("the upstream saw %d calls, and a malformed path must reach it as none: %+v", n, up.calls())
	}
	// The refusal of a path that never classified names neither a purpose nor
	// a credential (routeAct's rule for this route): the two facts are the
	// classification's answer, and the service did not have one.
	lines := s.auditLines(t)
	if len(lines) != 3 {
		t.Fatalf("the three calls wrote %d audit lines, want one each: %v", len(lines), lines)
	}
	if auditField(lines[2], "purpose") != "" || auditField(lines[2], "credential") != "" {
		t.Errorf("the line = %v, and a call that never classified names neither purpose nor credential", lines[2])
	}
}

// TestBitbucketRouteNoRedirect: this service follows no redirect — the
// credential it carries is not presented to whatever host an answer names —
// and the destination is dropped from the answer it relays, so the caller
// cannot follow one either. The upstream seeing exactly ONE call is the whole
// of the first half.
func TestBitbucketRouteNoRedirect(t *testing.T) {
	s, up, _ := proxySvc(t)
	up.mu.Lock()
	up.answer = func(*http.Request) proxyAnswer {
		h := http.Header{}
		h.Set("Location", "https://example.invalid/elsewhere")
		return proxyAnswer{status: http.StatusFound, header: h, body: []byte("moved")}
	}
	up.mu.Unlock()

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("the answer's status = %d, want the upstream's own 302 (%s)", resp.StatusCode, ans)
	}
	if got := resp.Header.Get("Location"); got != "" {
		t.Errorf("the answer carries Location %q, and a redirect this service will not make is not one it may hand the caller", got)
	}
	if n := up.count(); n != 1 {
		t.Fatalf("the upstream saw %d calls, and this service follows no redirect: %+v", n, up.calls())
	}
}

// TestBitbucketRoutePRWriteChecksSource is G12's: a pull-request write is
// decided on the pull request THIS SERVICE read with the bundle's token, and
// never on what the caller said the pull request was. The write is refused
// when the source the API reports is not the run's own branch, and it is
// allowed when it is.
func TestBitbucketRoutePRWriteChecksSource(t *testing.T) {
	s, up, token := proxySvc(t)
	write := []byte(`{"title":"the run's work"}`)

	// The facts the API answers for pull request 7: a source branch that is
	// not this run's.
	facts := func(sourceBranch string) {
		up.mu.Lock()
		defer up.mu.Unlock()
		up.answer = func(r *http.Request) proxyAnswer {
			if r.Method != http.MethodGet {
				return proxyAnswer{status: http.StatusOK, body: []byte("{}")}
			}
			body, err := json.Marshal(map[string]any{
				"source": map[string]any{
					"branch":     map[string]any{"name": sourceBranch},
					"repository": map[string]any{"full_name": testBitbucketRepo},
				},
				"destination": map[string]any{"branch": map[string]any{"name": "main"}},
			})
			if err != nil {
				t.Fatalf("building the fake's answer: %v", err)
			}
			return proxyAnswer{status: http.StatusOK, body: body}
		}
	}

	facts("someone-elses-branch")
	resp, ans := s.proxyCall(t, http.MethodPut, proxyPath(proxyRESTPath("/pullrequests/7")), write)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherPullRequest)

	seen := up.calls()
	if len(seen) != 1 || seen[0].method != http.MethodGet {
		t.Fatalf("the upstream saw %+v, want the facts read alone: a refused write is never forwarded", seen)
	}
	if seen[0].path != "/2.0/repositories/"+testBitbucketRepo+"/pullrequests/7" {
		t.Errorf("the facts were read at %q, want the pull request the write names", seen[0].path)
	}
	if seen[0].auth != "Bearer "+token {
		t.Errorf("the facts were read with %q, want the bundle's token as a REST bearer", seen[0].auth)
	}

	// The same write, with the API reporting the run's own branch.
	up.mu.Lock()
	up.seen = nil
	up.mu.Unlock()
	facts(s.proxyBranch())
	resp, ans = s.proxyCall(t, http.MethodPut, proxyPath(proxyRESTPath("/pullrequests/7")), write)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the write answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	seen = up.calls()
	if len(seen) != 2 || seen[0].method != http.MethodGet || seen[1].method != http.MethodPut {
		t.Fatalf("the upstream saw %+v, want the facts read and then the write", seen)
	}
	lines := s.auditLines(t)
	if len(lines) != 2 {
		t.Fatalf("the two calls wrote %d audit lines, want one each: %v", len(lines), lines)
	}
	if lines[0]["status"] != ErrorRequestRefused || lines[1]["status"] != StatusOK {
		t.Errorf("the lines = %v, want the refused write's and then the allowed one's", lines)
	}
	if lines[1]["purpose"] != PurposeBitbucketAPI || lines[1]["credential"] != config.BitbucketSecret {
		t.Errorf("the audit line = %v, want the Bitbucket API purpose and the bundle's credential", lines[1])
	}

	// A comment on a pull request the RUN'S OWN IDENTITY names (fpr) is
	// allowed even when the pull request is not this run's own work (G12): the
	// run that reviews pull request 9 may comment on it, and the claim — and
	// not the caller's word for it — is what the rules read. It pins that the
	// identity's pull requests reach CheckPRWrite at all.
	up.mu.Lock()
	up.seen = nil
	up.mu.Unlock()
	facts("someone-elses-branch")
	resp, ans = s.proxyCallAs(t, http.MethodPost, proxyPath(proxyRESTPath("/pullrequests/9/comments")),
		[]byte(`{"content":{"raw":"a review note"}}`),
		s.runToken(proxyClaims(s.proxyBranch(), 9)...), s.jobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the comment answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	if seen := up.calls(); len(seen) != 2 || seen[1].path != "/2.0/repositories/"+testBitbucketRepo+"/pullrequests/9/comments" {
		t.Errorf("the upstream saw %+v, want the facts read and then the comment", seen)
	}
}

// TestBitbucketRouteUserCallNamesNoRepository: GET /user is the one admitted
// call that names no repository at all (G4) — the adapter asks it which user
// the token is, so Fugaro's own comments can be told from other people's. The
// route must address it without a repository to rebuild from, and the policy's
// own admission is what decides it.
func TestBitbucketRouteUserCallNamesNoRepository(t *testing.T) {
	s, up, token := proxySvc(t)
	up.answerWith(http.StatusOK, `{"uuid":"{user}"}`)

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath("2.0/user"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	got := up.only(t)
	if got.host != "api.bitbucket.org" || got.path != "/2.0/user" {
		t.Errorf("the call was addressed to %s%s, want api.bitbucket.org/2.0/user", got.host, got.path)
	}
	if got.auth != "Bearer "+token {
		t.Errorf("the call was shown %q, want the bundle's token as a REST bearer", got.auth)
	}
	if line := s.onlyAuditLine(t); line["purpose"] != PurposeBitbucketAPI {
		t.Errorf("the audit line = %v, want the Bitbucket API purpose", line)
	}
}

// TestBitbucketRoutePRFactsUnreadableIsRefused: a write whose pull request
// this service cannot read is REFUSED rather than checked against nothing —
// G12's fail-closed side, and the reason the facts read is required at all.
//
// The two answers the API can give are both cases here, and the first is the
// sharp one: an error status is not facts even beside a readable document, so
// a route that decoded the body without checking the status would decide a
// write on a 500's body. The write itself is never forwarded in either case —
// for a comment on the run's OWN pull request (fpr) an empty source is a
// source no rule refuses, so falling through here would be a write on nothing.
func TestBitbucketRoutePRFactsUnreadableIsRefused(t *testing.T) {
	document := `{"source":{"branch":{"name":"someone-elses-branch"},"repository":{"full_name":"` +
		testBitbucketRepo + `"}},"destination":{"branch":{"name":"main"}}}`
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"an error status beside a readable document", http.StatusInternalServerError, document},
		{"a 200 whose body is not the document", http.StatusOK, "not the API's document at all"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, up, _ := proxySvc(t)
			up.answerWith(tc.status, tc.body)

			resp, ans := s.proxyCall(t, http.MethodPut, proxyPath(proxyRESTPath("/pullrequests/7")),
				[]byte(`{"title":"the run's work"}`))
			proxyRefused(t, resp, ans, http.StatusServiceUnavailable, ErrorStateUnavailable, "could not be read")

			seen := up.calls()
			if len(seen) != 1 || seen[0].method != http.MethodGet {
				t.Fatalf("the upstream saw %+v, want the facts read alone: an unknown pull request is never written to", seen)
			}
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorStateUnavailable || line["purpose"] != PurposeBitbucketAPI {
				t.Errorf("the audit line = %v, want the refusal under the Bitbucket API purpose", line)
			}
		})
	}
}

// TestBitbucketRoutePRCreateIsCheckedOnItsBody: a create names a pull request
// that does not exist yet, so there is no fact for this service to read and the
// source it names is checked in the body it is about to send (G12). Two things
// are the whole of it: the upstream sees the create and NO read of a pull
// request, and a body naming another branch is refused.
func TestBitbucketRoutePRCreateIsCheckedOnItsBody(t *testing.T) {
	s, up, _ := proxySvc(t)
	up.answerWith(http.StatusCreated, "{}")

	create := func(branch string) []byte {
		body, err := json.Marshal(map[string]any{
			"title": "the run's work",
			"source": map[string]any{
				"branch":     map[string]any{"name": branch},
				"repository": map[string]any{"full_name": testBitbucketRepo},
			},
			"destination": map[string]any{"branch": map[string]any{"name": "main"}},
		})
		if err != nil {
			t.Fatalf("building the create's body: %v", err)
		}
		return body
	}

	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyRESTPath("/pullrequests")), create("someone-elses-branch"))
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonSourceMismatch)
	if n := up.count(); n != 0 {
		t.Fatalf("the upstream saw %d calls, and a create has no pull request to read: %+v", n, up.calls())
	}

	resp, ans = s.proxyCall(t, http.MethodPost, proxyPath(proxyRESTPath("/pullrequests")), create(s.proxyBranch()))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("the create answered %d, want 201 (%s)", resp.StatusCode, ans)
	}
	got := up.only(t)
	if want := "/2.0/repositories/" + testBitbucketRepo + "/pullrequests"; got.path != want {
		t.Errorf("the create was addressed to %q, want %q", got.path, want)
	}
}

// TestBitbucketRouteBindsJobAccountRepo: the repository a proxied call is
// judged against is the CALLING JOB ACCOUNT's and never the run identity's
// alone (review finding N1). A run token of another repository presented by
// this job is refused, and nothing reaches bitbucket.org.
func TestBitbucketRouteBindsJobAccountRepo(t *testing.T) {
	s, up, _ := proxySvc(t)

	// A run identity of another repository: the token is a valid one, verified
	// by the same key, and the job account that presents it is bound to the
	// Bitbucket repository. The binding is what refuses it.
	other := testSlug(t, testRepoPath)
	claims := append(proxyClaims(s.proxyBranch()),
		func(c map[string]any) { c["fs"] = other },
		func(c map[string]any) { c["sub"] = "r~" + other + "~" + s.run },
		func(c map[string]any) { c["user_id"] = "r~" + other + "~" + s.run },
	)
	resp, ans := s.proxyCallAs(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil,
		s.runToken(claims...), s.jobToken(), s.job)
	proxyRefused(t, resp, ans, http.StatusForbidden, ErrorUnverifiedRunIdentity, "")

	if n := up.count(); n != 0 {
		t.Fatalf("the upstream saw %d calls, and an unbound run forwards nothing", n)
	}
}

// TestBitbucketRouteAuditNeverEchoesRef: a refusal names the CLASS of what it
// refused and never the caller's text (G7). The ref a refused push named is
// searched for in the audit line and in the service's own log, which are the
// only two places a line about this route is written.
func TestBitbucketRouteAuditNeverEchoesRef(t *testing.T) {
	s, _, _ := proxySvc(t)
	body := proxyUpdateRequest(proxyOtherRef) + "PACK"

	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body))
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherRef)

	if line := s.onlyAuditLine(t); strings.Contains(fmt.Sprint(line), proxyRefMarker) {
		t.Errorf("the audit line carries the ref the caller named: %v", line)
	}
	if logged := s.logs.String(); strings.Contains(logged, proxyRefMarker) {
		t.Errorf("the service's own log carries the ref the caller named: %s", logged)
	}
	if strings.Contains(string(ans), proxyRefMarker) {
		t.Errorf("the refusal carries the ref the caller named: %s", ans)
	}
}

// TestBitbucketRouteOneAuditLinePerRequest: exactly one line per request that
// reaches this route (G7, C1.13) — a forwarded call, a refusal taken inside
// the route, and a refusal taken ABOVE it (the operator's stop switch), which
// is the case whose line names neither a purpose nor a credential, because the
// service had not yet decided what the call was.
func TestBitbucketRouteOneAuditLinePerRequest(t *testing.T) {
	t.Run("a forwarded fetch", func(t *testing.T) {
		s, up, _ := proxySvc(t)
		up.answerWith(http.StatusOK, "{}")
		if resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil); resp.StatusCode != http.StatusOK {
			t.Fatalf("the fetch answered %d (%s)", resp.StatusCode, ans)
		}
		line := s.onlyAuditLine(t)
		if line["status"] != StatusOK || line["purpose"] != PurposeGit || line["credential"] != config.BitbucketSecret {
			t.Errorf("the line = %v, want one git line naming the bundle's credential and ok", line)
		}
		if line["run"] != s.run || line["job"] != s.job {
			t.Errorf("the line = %v, want the run %q and the job %q", line, s.run, s.job)
		}
	})

	t.Run("a refused push", func(t *testing.T) {
		s, _, _ := proxySvc(t)
		body := proxyUpdateRequest(proxyOtherRef) + "PACK"
		resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body))
		proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherRef)
		line := s.onlyAuditLine(t)
		if line["status"] != ErrorRequestRefused || line["purpose"] != PurposeGit {
			t.Errorf("the line = %v, want one git line whose status is the refusal's own type", line)
		}
		// The class is on the service's own line and nowhere else an operator
		// can read it: the audit line carries the refusal's wire type for every
		// refusal of this route, and a refused git push never shows the caller
		// the class (git reports the answer's status, not its body). A refusal
		// the rules decided carries no cause, so a line written only when there
		// is one is a line the operator does not get.
		if logged := s.logs.String(); !strings.Contains(logged, "class="+gitproxy.ReasonOtherRef) {
			t.Errorf("the service's own log does not carry the refusal's class %q: %s", gitproxy.ReasonOtherRef, logged)
		}
	})

	t.Run("a call the route does not name", func(t *testing.T) {
		// merge and /2.0/workspaces are refused by the CLASSIFICATION itself,
		// before the decision and before the bundle is read: no later step of
		// this route ever sees them, so the operator's own line written here is
		// the only place their class is written down. The audit line carries
		// the refusal's wire type, which is one word for every refusal of the
		// route, so a reader of the audit alone cannot tell these two from a
		// refused ref.
		for _, c := range []struct{ method, path string }{
			{http.MethodPost, proxyRESTPath("/pullrequests/7/merge")},
			{http.MethodGet, "2.0/workspaces"},
		} {
			s, up, _ := proxySvc(t)
			resp, ans := s.proxyCall(t, c.method, proxyPath(c.path), nil)
			proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
			if n := up.count(); n != 0 {
				t.Errorf("%s %s reached the upstream %d times, and a call that never classified must forward none", c.method, c.path, n)
			}
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorRequestRefused {
				t.Errorf("%s %s: the audit line = %v, want the refusal's own wire type", c.method, c.path, line)
			}
			if auditField(line, "purpose") != "" || auditField(line, "credential") != "" {
				t.Errorf("%s %s: the audit line = %v, and a call that never classified names neither a purpose nor a credential", c.method, c.path, line)
			}
			if logged := s.logs.String(); !strings.Contains(logged, "class="+gitproxy.ReasonCallNotAllowed) {
				t.Errorf("%s %s: the service's own log does not carry the class %q: %s", c.method, c.path, gitproxy.ReasonCallNotAllowed, logged)
			}
		}
	})

	t.Run("a REST read", func(t *testing.T) {
		s, up, _ := proxySvc(t)
		up.answerWith(http.StatusOK, "{}")
		if resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("")), nil); resp.StatusCode != http.StatusOK {
			t.Fatalf("the repository read answered %d (%s)", resp.StatusCode, ans)
		}
		line := s.onlyAuditLine(t)
		if line["purpose"] != PurposeBitbucketAPI {
			t.Errorf("the line = %v, want the Bitbucket API purpose", line)
		}
	})

	t.Run("the kill switch", func(t *testing.T) {
		s, up, _ := proxySvc(t, func(s *svc, _ *Config) { s.kills.repos[s.slug] = true })
		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
		proxyRefused(t, resp, ans, http.StatusServiceUnavailable, ErrorStateUnavailable, "")
		if n := up.count(); n != 0 {
			t.Fatalf("a stopped service made %d upstream calls", n)
		}
		line := s.onlyAuditLine(t)
		if auditField(line, "purpose") != "" || auditField(line, "credential") != "" {
			t.Errorf("the line = %v, and a refusal taken above the classification names neither a purpose nor a credential", line)
		}
	})
}

// TestBitbucketRouteKillSwitch: the operator's stop flag stops this route
// exactly as it stops a model call (G8) — no credential is read, nothing is
// forwarded, and the run is answered a refusal it halts on.
func TestBitbucketRouteKillSwitch(t *testing.T) {
	s, up, _ := proxySvc(t, func(s *svc, _ *Config) { s.kills.global = true })

	resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(proxyUpdateRequest("refs/heads/"+s.proxyBranch())+"PACK"))
	proxyRefused(t, resp, ans, http.StatusServiceUnavailable, ErrorStateUnavailable, "kill switch")

	if n := up.count(); n != 0 {
		t.Fatalf("a stopped service made %d upstream calls: %+v", n, up.calls())
	}
	if reads := s.kills.readCount(); reads != 1 {
		t.Errorf("the stop switches were read %d times, want once", reads)
	}
}

// TestBitbucketRouteEndedRun: a run identity whose fx has passed is a run that
// ended (W2), and Verify refuses it — before the caller's identity is
// verified, so this route writes no audit line at all and forwards nothing.
func TestBitbucketRouteEndedRun(t *testing.T) {
	s, up, _ := proxySvc(t)
	ended := s.runToken(append(proxyClaims(s.proxyBranch()),
		func(c map[string]any) { c["fx"] = s.now.Add(-time.Minute).UnixMilli() })...)

	resp, ans := s.proxyCallAs(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil,
		ended, s.jobToken(), s.job)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("the call answered %d, want 403 (%s)", resp.StatusCode, ans)
	}
	if e := refusal(t, resp.StatusCode, ans); e.Error != ErrorUnverifiedRunIdentity {
		t.Errorf("the refusal's type = %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
	}
	if n := up.count(); n != 0 {
		t.Fatalf("an ended run made %d upstream calls", n)
	}
	if lines := s.auditLines(t); len(lines) != 0 {
		t.Errorf("an unverified caller wrote %d audit lines, want none (the line is written once the caller's identity is verified)", len(lines))
	}
}

// TestBitbucketRouteNoTokenInErrors: the credential this route forwards with
// appears in no answer, in no log line and in no audit line — not when the
// upstream is unreachable, which is the failure whose message a test can
// search. The error is a typed refusal the run halts on, and the cause is the
// service's own (D143).
func TestBitbucketRouteNoTokenInErrors(t *testing.T) {
	s, _, token := proxySvc(t, func(_ *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: refusingTransport{}}
	})

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	proxyRefused(t, resp, ans, http.StatusServiceUnavailable, ErrorStateUnavailable, "")

	for what, text := range map[string]string{
		"the refusal":    string(ans),
		"the log":        s.logs.String(),
		"the audit line": s.audit.String(),
	} {
		if strings.Contains(text, token) {
			t.Errorf("%s carries the bundle's Bitbucket token", what)
		}
		if strings.Contains(text, "x-token-auth") {
			t.Errorf("%s carries the git credential's own spelling", what)
		}
	}
}

// refusingTransport is an upstream that cannot be reached at all: the failure
// a call meets when bitbucket.org is down, or when the network between the two
// is. It never answers, so nothing about the credential can reach an answer.
type refusingTransport struct{}

func (refusingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("the upstream is unreachable")
}

// TestBitbucketRouteIsTheOnlyPlaceThePolicyIsRead: a proxied call reads the
// published block — that is what admits the repository and what says whether
// this installation proxies it at all (G3, G9) — and an installation that does
// not proxy it refuses the call without ever reading the bundle. It is the
// fail-closed half of the route: the token is not offered to a repository the
// block does not name.
// TestBitbucketRouteUnauditedIssuesNothing: a proxied call whose own line
// cannot be written is answered with a refusal and the upstream's answer is
// DROPPED rather than relayed (D143, the rule refuseCall keeps for every
// refusal on this route). The call itself has already reached bitbucket.org —
// the service cannot unmake it — so what the run must not get is the answer of
// an act no operator can see.
//
// The handler fails the FIRST line and records the next: the call's own line is
// the one that fails, and the refusal that follows is audited through the same
// auditor, so the line the operator does need — the call that got no answer —
// is the one line this test reads. A route that relayed the upstream's body, or
// that returned before refuseCall, would leave that line unwritten.
func TestBitbucketRouteUnauditedIssuesNothing(t *testing.T) {
	failed := false
	auditLog := &logBuf{}
	s, up, token := proxySvc(t, func(_ *svc, cfg *Config) {
		cfg.AuditLog = &failFirstHandler{inner: slog.NewJSONHandler(auditLog, nil), failed: &failed}
	})
	up.answerWith(http.StatusOK, "the trunk's own advertisement")

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	proxyRefused(t, resp, ans, StatusUnavailable, ErrorStateUnavailable, "could not record it")

	if !failed {
		t.Fatalf("the call's own line was written, and this test is about a line that could not be")
	}
	if n := up.count(); n != 1 {
		t.Fatalf("the upstream was reached %d times, want the one call whose answer was withheld", n)
	}
	if strings.Contains(string(ans), "the trunk's own advertisement") {
		t.Errorf("the refusal relays the upstream's answer: %s", ans)
	}

	lines := auditLines(t, auditLog)
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit lines, want exactly the one it owes the operator: %v", len(lines), lines)
	}
	if lines[0]["status"] != ErrorStateUnavailable || lines[0]["purpose"] != PurposeGit {
		t.Errorf("the line = %v, want the refusal under the git purpose", lines[0])
	}
	for _, where := range []struct{ what, text string }{
		{"the refusal", string(ans)},
		{"the service's log", s.logs.String()},
	} {
		if strings.Contains(where.text, token) {
			t.Errorf("%s carries the bundle's token", where.what)
		}
	}
	if !strings.Contains(s.logs.String(), "could not be audited") {
		t.Errorf("the service's log does not report the line it could not write: %s", s.logs.String())
	}
}

func TestBitbucketRouteProxyOffReadsNoBundle(t *testing.T) {
	s, up, _ := proxySvc(t, func(_ *svc, cfg *Config) {
		cfg.Policy = &fakePolicy{
			shared:      decodeTestPolicy(t, strings.Replace(proxyPolicyDoc(t), `, "proxy": true`, "", 1)),
			sharedFound: true,
		}
	})

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonProxyOff)

	if n := up.count(); n != 0 {
		t.Fatalf("an installation that proxies nothing made %d upstream calls", n)
	}
	if reads := s.src.readCount(); reads != 0 {
		t.Errorf("the bundle was read %d times, and a repository this installation does not proxy has no token to offer it", reads)
	}
}

// TestBitbucketRouteEmptyAllowListIsNotAnAdmission: a block that admits no
// repository refuses every call (G3), which is the state a hand-written node
// reaches by taking the repository off the allow-list.
func TestBitbucketRouteNotAdmitted(t *testing.T) {
	s, up, _ := proxySvc(t, func(_ *svc, cfg *Config) {
		pol := cfg.Policy.(*fakePolicy)
		pol.shared.BitbucketToken.AllowRepos = []string{"bitbucket/" + testOtherWorkspace + "/*"}
	})

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonNotAdmitted)

	if n := up.count(); n != 0 {
		t.Fatalf("a repository the block does not admit made %d upstream calls", n)
	}
}

// ---------------------------------------------------------------------------
// The selection step (T8, D2355)
// ---------------------------------------------------------------------------

// proxyNamedToken is the document key of the second token these tests store:
// the family's spelling of the name "ci" (R13), built through the repository's
// own key function rather than written out, so the key family has one spelling.
var proxyNamedToken = bbtokens.Name(config.BitbucketTokenKey("ci"))

// proxyFamilyBundleDoc is the installation's bundle with the legacy Bitbucket
// token and one NAMED token beside it (D2350), so a test can tell which of the
// two a call was served with. Both values are built at run time (fakeCred), as
// every credential in this file is.
func proxyFamilyBundleDoc(t *testing.T) (doc []byte, legacy, named string) {
	t.Helper()
	legacy = fakeCred(t, "bitbucket")
	named = fakeCred(t, "ci")
	doc = append(testBundleDoc(t), []byte(config.BitbucketSecret+": "+legacy+"\n"+
		string(proxyNamedToken)+": "+named+"\n")...)
	return doc, legacy, named
}

// proxyTokensSvc is proxySvc with a named token stored beside the legacy one
// and the token store the test sets: the fixture every test of the selection
// step is written against. It answers the two values the bundle holds, so a
// test holds what bitbucket.org was shown to the entry it should have been
// served with without either value being written down.
func proxyTokensSvc(t *testing.T, sel bbtokens.Selector, mutate ...func(*svc, *Config)) (s *svc, up *proxyUpstream, legacy, named string) {
	t.Helper()
	s, up, legacy = proxySvc(t, append([]func(*svc, *Config){
		func(s *svc, cfg *Config) {
			doc, _, n := proxyFamilyBundleDoc(t)
			s.src.docs = [][]byte{doc}
			cfg.Selector = sel
			named = n
		},
	}, mutate...)...)
	return s, up, legacy, named
}

// policyReads is how many times the service read the project's shared node. One
// request is decided and served from one snapshot (T8), so it is one read —
// which is what a second read added by the selection would fail.
func (s *svc) policyReads() int {
	s.policy.mu.Lock()
	defer s.policy.mu.Unlock()
	return s.policy.sharedReads
}

// proxyAsks is a Selector that records what it was asked before answering what
// a test set. The contract's stub answers without looking, which cannot hold
// "the pairing's repository is what is asked" or "a write is asked as a write"
// to anything, and those are two facts the route owes the contract.
type proxyAsks struct {
	name bbtokens.Name
	err  error

	mu    sync.Mutex
	asked []proxyAsked
	snap  bbtokens.Snapshot
}

// proxyAsked is one question the route put to the store: the canonical
// repository the pairing produced, and whether the call changes something.
type proxyAsked struct {
	canonical string
	write     bool
}

func (p *proxyAsks) Select(_ context.Context, snap bbtokens.Snapshot, canonical string, write bool) (bbtokens.Choice, error) {
	p.mu.Lock()
	p.asked = append(p.asked, proxyAsked{canonical: canonical, write: write})
	p.snap = snap
	p.mu.Unlock()
	if p.err != nil {
		return bbtokens.Choice{}, p.err
	}
	return bbtokens.Choice{Name: p.name}, nil
}

// questions is what the store was asked, in order.
func (p *proxyAsks) questions() []proxyAsked {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]proxyAsked(nil), p.asked...)
}

// snapshot is the last snapshot the route handed the store: the two documents
// the request was decided and served from, as a Selector implementation
// receives them.
func (p *proxyAsks) snapshot() bbtokens.Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snap
}

// proxyAuth is the credential the upstream was shown for a git call: the
// scheme and the token, so a test compares one string with what it expects
// rather than reading a header apart.
func proxyGitAuth(token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(bitbucket.GitUsername+":"+token))
}

// TestProxyChoosesTokenAfterDecide is this task's red step. The route forwards
// every call with the token its store chose for that one request, and it puts
// the question to the store only once the rules admitted the call: a token
// chosen before that would be a credential picked for a request nobody had
// decided on.
//
// The red half is the first sub-test: with a store answering the named token,
// a route that still forwards with the bundle's legacy entry shows
// bitbucket.org the wrong credential — the token of the whole installation
// rather than the narrowest one that covers this repository, which is exactly
// the widening D2355 exists to prevent.
func TestProxyChoosesTokenAfterDecide(t *testing.T) {
	canonical := testCanonical(t, testBitbucketRepo)
	fetch := proxyPath(proxyGitPath("info/refs") + "?service=git-upload-pack")

	t.Run("the token the store chose is the one forwarded", func(t *testing.T) {
		sel := &proxyAsks{name: proxyNamedToken}
		s, up, legacy, named := proxyTokensSvc(t, sel)
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

		resp, ans := s.proxyCall(t, http.MethodGet, fetch, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		got := up.only(t)
		if want := proxyGitAuth(named); got.auth != want {
			t.Errorf("the upstream was shown %q, want the token the store chose (%s): a route that forwards with the legacy entry sends %s the credential of the whole installation", got.auth, proxyNamedToken, config.BitbucketSecret)
		}
		if strings.Contains(got.auth, legacy) {
			t.Errorf("the upstream was shown the legacy entry's value, and the store chose %s", proxyNamedToken)
		}

		// One read of each document: the policy the decision was made from and
		// the bundle. A selection that read either again would be deciding on a
		// second document (T8's one snapshot).
		if reads := s.policyReads(); reads != 1 {
			t.Errorf("the project's policy was read %d times for one request, want once: the decision and the selection share one snapshot", reads)
		}
		if reads := s.src.readCount(); reads != 1 {
			t.Errorf("the bundle was read %d times for one request, want once", reads)
		}

		// And the store was asked the pairing's repository and that this call
		// reads: the repository is the one the JOB ACCOUNT is bound to, never
		// the one a caller's path spells (G3, N1).
		qs := sel.questions()
		if len(qs) != 1 {
			t.Fatalf("the store was asked %d times for one request, want once: %+v", len(qs), qs)
		}
		if qs[0].canonical != canonical {
			t.Errorf("the store was asked about %q, want the pairing's repository %q", qs[0].canonical, canonical)
		}
		if qs[0].write {
			t.Error("a fetch was asked for as a write")
		}
	})

	t.Run("GET /user is asked the pairing's repository", func(t *testing.T) {
		// /user is the one admitted call whose own request names no
		// repository, and the pairing is what fixes one for it (U3): a
		// selection asked about the empty repository would have no token to
		// choose from.
		sel := &proxyAsks{name: proxyNamedToken}
		s, up, _, named := proxyTokensSvc(t, sel)
		up.answerWith(http.StatusOK, `{"uuid":"{user}"}`)

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath("2.0/user"), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the call answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if got := up.only(t); got.auth != "Bearer "+named {
			t.Errorf("the call was shown %q, want the token the store chose (%s) as a REST bearer", got.auth, proxyNamedToken)
		}
		qs := sel.questions()
		if len(qs) != 1 || qs[0].canonical != canonical {
			t.Errorf("the store was asked %+v, want the pairing's repository %q for a call that names none", qs, canonical)
		}
	})

	t.Run("a write is asked for as a write", func(t *testing.T) {
		sel := &proxyAsks{name: proxyNamedToken}
		s, up, _, _ := proxyTokensSvc(t, sel)
		up.answerWith(http.StatusOK, "{}")

		// A push, of the ref the run owns, and the comment on the pull request
		// its identity names: the two ways a request changes something
		// upstream.
		body := proxyUpdateRequest("refs/heads/" + s.proxyBranch())
		if resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body)); resp.StatusCode != http.StatusOK {
			t.Fatalf("the push answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if resp, ans := s.proxyCallAs(t, http.MethodPost, proxyPath(proxyRESTPath("/pullrequests/7/comments")),
			[]byte(`{"content":{"raw":"a review note"}}`),
			s.runToken(proxyClaims(s.proxyBranch(), 7)...), s.jobToken(), s.job); resp.StatusCode != http.StatusOK {
			t.Fatalf("the comment answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		qs := sel.questions()
		if len(qs) != 2 {
			t.Fatalf("the store was asked %+v, want the two writes", qs)
		}
		for i, q := range qs {
			if !q.write {
				t.Errorf("question %d was asked as a read, and %s", i, map[int]string{0: "a push", 1: "a pull-request comment"}[i])
			}
			if q.canonical != canonical {
				t.Errorf("question %d named %q, want the pairing's repository %q", i, q.canonical, canonical)
			}
		}
	})

	t.Run("a call the rules refuse is never put to the store", func(t *testing.T) {
		// The selection happens after Decide and never before it: a push of a
		// ref the run does not own is refused by the rules, and the store is
		// not asked to choose a credential for a call nobody allowed.
		sel := &proxyAsks{name: proxyNamedToken}
		s, up, _, _ := proxyTokensSvc(t, sel)

		body := proxyUpdateRequest(proxyOtherRef) + "PACK"
		resp, ans := s.proxyCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body))
		proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherRef)

		if qs := sel.questions(); len(qs) != 0 {
			t.Errorf("the store was asked %+v for a call the rules refused, want nothing", qs)
		}
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a refused push forwards no byte", n)
		}
		// The line names the route's own credential and not the token the store
		// would have chosen: no token served this call.
		line := s.onlyAuditLine(t)
		if got := auditField(line, "credential"); got != config.BitbucketSecret {
			t.Errorf("the audit line names the credential %q, want %q: no token was chosen for a refused call", got, config.BitbucketSecret)
		}
		if strings.Contains(fmt.Sprint(line), string(proxyNamedToken)) {
			t.Errorf("the audit line names the token the store would have chosen: %v", line)
		}
	})

	t.Run("a name the bundle does not hold is refused", func(t *testing.T) {
		// A store that answers a name the bundle holds no value for is refused
		// rather than served: a call with no credential to attach is never
		// made (D143).
		sel := &tokenStub{Selected: bbtokens.Name(config.BitbucketTokenKey("other"))}
		s, up, _, _ := proxyTokensSvc(t, sel)

		resp, ans := s.proxyCall(t, http.MethodGet, fetch, nil)
		proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, string(bbtokens.ClassNoToken))
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a request with no token to attach forwards none", n)
		}
	})

	t.Run("a store that cannot answer is refused", func(t *testing.T) {
		// A failure of the store is not the caller's refusal: it is answered as
		// state_unavailable, and nothing is forwarded.
		sel := &tokenStub{Err: errors.New("credsvc: the token store could not be read")}
		s, up, _, _ := proxyTokensSvc(t, sel)

		resp, ans := s.proxyCall(t, http.MethodGet, fetch, nil)
		proxyRefused(t, resp, ans, http.StatusServiceUnavailable, ErrorStateUnavailable, "")
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a request whose token could not be chosen forwards none", n)
		}
	})
}

// TestProxyAuditNamesTheToken: the line a served request writes names the
// DOCUMENT KEY of the token it was served with (R9, F12) — the operator's only
// way to tell which of several tokens a call used — and never the token's
// value, in the line, in the service's log or in the answer.
func TestProxyAuditNamesTheToken(t *testing.T) {
	s, up, legacy, named := proxyTokensSvc(t, &tokenStub{Selected: proxyNamedToken})
	up.answerWith(http.StatusOK, "{}")

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("")), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the read answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	line := s.onlyAuditLine(t)
	if got := auditField(line, "credential"); got != string(proxyNamedToken) {
		t.Errorf("the audit line names the credential %q, want the document key of the token the request was served with (%q)", got, proxyNamedToken)
	}
	if line["purpose"] != PurposeBitbucketAPI || line["status"] != StatusOK {
		t.Errorf("the audit line = %v, want the Bitbucket API purpose and ok", line)
	}
	for what, text := range map[string]string{
		"the answer":     string(ans),
		"the log":        s.logs.String(),
		"the audit line": s.audit.String(),
	} {
		if strings.Contains(text, named) {
			t.Errorf("%s carries the value of the token that served the call", what)
		}
		if strings.Contains(text, legacy) {
			t.Errorf("%s carries the value of the legacy entry, which did not serve this call", what)
		}
	}

	// A refusal taken AFTER the token was chosen names that token too, on both
	// of this route's refusal helpers — and the facts read that refusal is
	// about really was made with it. A line naming the installation's own key
	// instead would describe a request that never happened: the chosen token
	// was already presented to bitbucket.org by the time either refusal is
	// taken, so the installation's key never touched this request at all.
	foreignFacts := `{"source":{"branch":{"name":"someone-elses-branch"},"repository":{"full_name":"` +
		testBitbucketRepo + `"}},"destination":{"branch":{"name":"main"}}}`
	write := []byte(`{"title":"the run's work"}`)

	t.Run("a refusal of the facts read names the chosen token", func(t *testing.T) {
		// The facts read answers an error status: refuseUnavailable, taken past
		// the choice.
		s, up, _, _ := proxyTokensSvc(t, &tokenStub{Selected: proxyNamedToken})
		up.answerWith(http.StatusInternalServerError, foreignFacts)

		resp, ans := s.proxyCall(t, http.MethodPut, proxyPath(proxyRESTPath("/pullrequests/7")), write)
		proxyRefused(t, resp, ans, http.StatusServiceUnavailable, ErrorStateUnavailable, "could not be read")
		if got := auditField(s.onlyAuditLine(t), "credential"); got != string(proxyNamedToken) {
			t.Errorf("the refusal's line names the credential %q, want the chosen token (%q): it was the one presented to bitbucket.org for the facts read that failed", got, proxyNamedToken)
		}
	})

	t.Run("a refusal of the write names the chosen token", func(t *testing.T) {
		// The facts read succeeds and reports a source that is not this run's:
		// the CheckPRWrite refusal, also taken past the choice.
		s, up, _, named := proxyTokensSvc(t, &tokenStub{Selected: proxyNamedToken})
		up.mu.Lock()
		up.answer = func(r *http.Request) proxyAnswer {
			if r.Method != http.MethodGet {
				return proxyAnswer{status: http.StatusOK, body: []byte("{}")}
			}
			return proxyAnswer{status: http.StatusOK, body: []byte(foreignFacts)}
		}
		up.mu.Unlock()

		resp, ans := s.proxyCall(t, http.MethodPut, proxyPath(proxyRESTPath("/pullrequests/7")), write)
		proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherPullRequest)

		seen := up.calls()
		if len(seen) != 1 || seen[0].auth != "Bearer "+named {
			t.Errorf("the upstream saw %+v, want the facts read alone and made with the chosen token (%s)", seen, proxyNamedToken)
		}
		if got := auditField(s.onlyAuditLine(t), "credential"); got != string(proxyNamedToken) {
			t.Errorf("the refusal's line names the credential %q, want the chosen token (%q): it is the credential the facts the write was refused on were read with", got, proxyNamedToken)
		}
	})

	t.Run("the snapshot the store is handed renders no value", func(t *testing.T) {
		// The snapshot is a public struct handed to every Selector
		// implementation, and the values it carries are the installation's
		// Bitbucket tokens: a rendering of it must name the document keys and
		// nothing else (C1's BundleTokens, and Entry's rule on this side).
		sel := &proxyAsks{name: proxyNamedToken}
		s, up, legacy, named := proxyTokensSvc(t, sel)
		up.answerWith(http.StatusOK, "{}")

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("")), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the read answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		snap := sel.snapshot()
		var buf bytes.Buffer
		slog.New(slog.NewTextHandler(&buf, nil)).Info("the snapshot", "snapshot", snap, "tokens", snap.Bundle)

		rendered := []string{
			fmt.Sprintf("%v", snap.Bundle),
			fmt.Sprintf("%+v", snap.Bundle),
			fmt.Sprintf("%#v", snap.Bundle),
			fmt.Sprintf("%s", snap.Bundle),
			fmt.Sprintf("%v", snap),
			fmt.Sprintf("%#v", snap),
			buf.String(),
		}
		for _, text := range rendered {
			if strings.Contains(text, named) || strings.Contains(text, legacy) {
				t.Errorf("a rendering of the snapshot carries a token value: %s", text)
			}
		}
		if !strings.Contains(rendered[0], string(proxyNamedToken)) {
			t.Errorf("%%v = %q, want the document keys (it is what an operator reads)", rendered[0])
		}
	})
}

// TestProxyRefusesUncoveredRepository: a repository no token covers is refused
// with the contract's own class, before anything reaches bitbucket.org, and the
// refusal names the repository — the operator reads it off the line the service
// writes — and never a token.
func TestProxyRefusesUncoveredRepository(t *testing.T) {
	canonical := testCanonical(t, testBitbucketRepo)
	sel := &tokenStub{Err: &bbtokens.Refusal{Class: bbtokens.ClassNotCovered, Repo: canonical}}
	s, up, legacy, named := proxyTokensSvc(t, sel)

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, string(bbtokens.ClassNotCovered))

	if n := up.count(); n != 0 {
		t.Fatalf("the upstream saw %d calls, and a repository no token covers forwards nothing", n)
	}
	line := s.onlyAuditLine(t)
	if line["status"] != ErrorRequestRefused || line["purpose"] != PurposeGit {
		t.Errorf("the audit line = %v, want the refusal's own type under the git purpose", line)
	}
	if strings.Contains(fmt.Sprint(line), string(proxyNamedToken)) {
		t.Errorf("the audit line names a token, and no token served this call: %v", line)
	}
	// The class and the repository are on the service's own line, which is the
	// only place an operator reads either (the caller is told the class alone).
	logged := s.logs.String()
	if !strings.Contains(logged, "class="+string(bbtokens.ClassNotCovered)) {
		t.Errorf("the service's own log does not carry the class %q: %s", bbtokens.ClassNotCovered, logged)
	}
	if !strings.Contains(logged, canonical) {
		t.Errorf("the service's own log does not name the repository the refusal is about (%s): %s", canonical, logged)
	}
	for what, text := range map[string]string{"the log": logged, "the refusal": string(ans)} {
		if strings.Contains(text, named) || strings.Contains(text, legacy) {
			t.Errorf("%s carries a token's value", what)
		}
	}
}

// TestProxyLegacySingleTokenUnchanged: an installation that holds only the
// legacy bitbucket-token and no node bitbucket_tokens key behaves exactly as
// the release behind did (R3, F14) — both with the store unwired, which is the
// state a deployment is in until I1 wires it, and with a store that answers the
// legacy record, which is the state after it.
func TestProxyLegacySingleTokenUnchanged(t *testing.T) {
	t.Run("the store is not wired", func(t *testing.T) {
		s, up, token := proxySvc(t)
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if got := up.only(t); got.auth != proxyGitAuth(token) {
			t.Errorf("the upstream was shown %q, want the bundle's legacy token as git's own x-token-auth Basic", got.auth)
		}
		line := s.onlyAuditLine(t)
		if line["credential"] != config.BitbucketSecret {
			t.Errorf("the audit line names the credential %v, want %q", line["credential"], config.BitbucketSecret)
		}
		if reads := s.policyReads(); reads != 1 {
			t.Errorf("the project's policy was read %d times, want once", reads)
		}
		if reads := s.src.readCount(); reads != 1 {
			t.Errorf("the bundle was read %d times, want once", reads)
		}
	})

	t.Run("the store answers the legacy record", func(t *testing.T) {
		s, up, token := proxySvc(t, func(_ *svc, cfg *Config) {
			cfg.Selector = &tokenStub{Selected: bbtokens.LegacyName}
		})
		up.answerWith(http.StatusOK, "{}")

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("")), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the read answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if got := up.only(t); got.auth != "Bearer "+token {
			t.Errorf("the read was shown %q, want the bundle's legacy token as a REST bearer", got.auth)
		}
		line := s.onlyAuditLine(t)
		if line["credential"] != config.BitbucketSecret || line["purpose"] != PurposeBitbucketAPI {
			t.Errorf("the audit line = %v, want the Bitbucket API purpose and the legacy credential", line)
		}
	})

	// The unwired store is the one every production run has until I1 wires it
	// (nothing outside these tests sets Config.Selector), so both of its
	// branches are held here rather than left to the tests that set a store: an
	// unwired service that picked a NAMED token would forward every proxied call
	// with a credential the release behind never chose, and one that refused a
	// bundle holding no token as anything but the contract's class would answer
	// a shape no caller and no operator has been told to expect.

	t.Run("a named token beside the legacy one is not picked", func(t *testing.T) {
		// The bundle holds the family's token as well, and the unwired store
		// still serves the legacy entry: it ranks nothing and reads nothing, so
		// a named token is not a candidate for it (R3, D2355).
		s, up, legacy, named := proxyTokensSvc(t, nil)
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		got := up.only(t)
		if want := proxyGitAuth(legacy); got.auth != want {
			t.Errorf("the upstream was shown %q, want the bundle's legacy token: an unwired store serves %s and never the named token it also holds", got.auth, config.BitbucketSecret)
		}
		if strings.Contains(got.auth, named) {
			t.Errorf("the upstream was shown the named token %s, and the unwired store chooses the legacy entry alone", proxyNamedToken)
		}
		line := s.onlyAuditLine(t)
		if line["credential"] != config.BitbucketSecret || line["purpose"] != PurposeGit {
			t.Errorf("the audit line = %v, want the git purpose and %q", line, config.BitbucketSecret)
		}
	})

	t.Run("a bundle holding no Bitbucket token is refused", func(t *testing.T) {
		// The installation stored no Bitbucket token at all: the unwired store
		// has nothing to answer, so the request is refused with the contract's
		// class (C1's no_bitbucket_token) and not one byte reaches
		// bitbucket.org (D143).
		s, up, _ := proxySvc(t, func(s *svc, _ *Config) {
			s.src.docs = [][]byte{testBundleDoc(t)}
		})

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
		proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, string(bbtokens.ClassNoToken))

		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a request with no token to attach forwards none", n)
		}
		line := s.onlyAuditLine(t)
		if line["status"] != ErrorRequestRefused || line["purpose"] != PurposeGit {
			t.Errorf("the audit line = %v, want the refusal's own type under the git purpose", line)
		}
	})
}

// proxyHostLikeWorkspace is a workspace slug spelled like the API host this
// route talks to. It is a legal segment of a coverage pattern — dots are — so
// the node can spell a record's coverage as the host's own name, which is the
// most host-like string the record shapes admit.
const proxyHostLikeWorkspace = "api.bitbucket.org"

// proxyRecordedHostPolicyDoc is the fixture's published policy with that
// spelling in both places a token's coverage is written: the legacy block's
// allow_repos — which IS the legacy record's coverage (R3) and which this
// route's decision already reads — and the node's bitbucket_tokens key, whose
// reader is T3's. The block also keeps the pairing's repository on its list, so
// the call is admitted and the host-shaped entry is a token's reach rather than
// a policy that refuses everything.
func proxyRecordedHostPolicyDoc(t *testing.T) string {
	t.Helper()
	canonical := testCanonical(t, testBitbucketRepo)
	host := "bitbucket/" + proxyHostLikeWorkspace + "/*"
	return `{
		"version": 9,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ["` + canonical + `"],
		"accounts": {"default": {"allow_repos": ["` + canonical + `"]}},
		"credentials": {"fallback": "auto"},
		"bitbucket_tokens": {"entries": [{"name": "` + string(proxyNamedToken) + `", "type": "workspace", "coverage": ["` + host + `"]}]},
		"bitbucket_token": {"allow_repos": ["` + canonical + `", "` + host + `"], "proxy": true}
	}`
}

// TestProxyNeverForwardsToARecordedHost: the host a proxied call reaches is the
// adapter's own constant and nothing a record says (G13, F22, O4). The policy
// spells a token's coverage as the API host's own name, in both places a
// coverage is written, and the calls still go to bitbucket.org and
// api.bitbucket.org — at the paths this service rebuilt, never the ones the
// caller sent.
func TestProxyNeverForwardsToARecordedHost(t *testing.T) {
	s, up, _, _ := proxyTokensSvc(t, &tokenStub{Selected: proxyNamedToken}, func(_ *svc, cfg *Config) {
		pol := cfg.Policy.(*fakePolicy)
		pol.shared = decodeTestPolicy(t, proxyRecordedHostPolicyDoc(t))
	})
	up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

	resp, ans := s.proxyCall(t, http.MethodGet, proxyPath("Workspace-A/Repo-A.git/info/refs?service=git-upload-pack"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	got := up.only(t)
	if got.host != "bitbucket.org" || got.scheme != "https" {
		t.Errorf("the fetch was addressed to %s://%s, and a record cannot name a host: the two are the adapter's own constants", got.scheme, got.host)
	}
	if want := "/" + proxyGitPath("info/refs"); got.path != want {
		t.Errorf("the fetch's upstream path = %q, want %q: the path is rebuilt from the classification and never copied from the caller", got.path, want)
	}

	up.mu.Lock()
	up.seen = nil
	up.mu.Unlock()
	resp, ans = s.proxyCall(t, http.MethodGet, proxyPath(proxyRESTPath("/pullrequests/7")), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the read answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	if got := up.only(t); got.host != "api.bitbucket.org" {
		t.Errorf("the read was addressed to %q, want api.bitbucket.org", got.host)
	}
}

// ---------------------------------------------------------------------------
// The review class on this route (B-adm)
// ---------------------------------------------------------------------------

// proxySiblingRepo is a second repository of the fixture's workspace. It is
// what makes "the PAIRING decides the repository" readable: the published block
// admits it and its own child node admits the review account to it, exactly as
// they do the fixture's repository, so a call for it is refused by the pairing
// and by nothing about the policy — a route that judged a call against the
// repository the caller's path named would serve it.
const proxySiblingRepo = testWorkspace + "/repo-b"

// proxyReviewPolicyDoc is the published policy of an installation that proxies
// the fixture's workspace and admits the review account to both of its
// repositories.
func proxyReviewPolicyDoc(t *testing.T) string {
	t.Helper()
	both := `["` + testCanonical(t, testBitbucketRepo) + `", "` + testCanonical(t, proxySiblingRepo) + `"]`
	return `{
		"version": 9,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ` + both + `,
		"accounts": {
			"default": {"allow_repos": ` + both + `},
			"` + testReviewAccount + `": {"allow_repos": ` + both + `}
		},
		"credentials": {"fallback": "auto"},
		"bitbucket_token": {"allow_repos": ` + both + `, "proxy": true}
	}`
}

// proxySharedCodingPolicyDoc is the review fixture's own document with the one
// thing a SHARED caller's pairing needs and a review caller's does not: the
// profiles block, defining the profile the class's row names, serving this
// fixture's provider (bitbucket) and admitting the fixture's repository. The
// project's enrollment and the token's block are the review document's, so
// everything else about the fixture's policy is unchanged.
//
// It is written here rather than in proxyReviewPolicyDoc because a review
// caller's pairing never reads a profile: adding one to every review test's
// document would be a change to fixtures that have nothing to say about it.
func proxySharedCodingPolicyDoc(t *testing.T) string {
	t.Helper()
	repo := testCanonical(t, testBitbucketRepo)
	both := `["` + repo + `", "` + testCanonical(t, proxySiblingRepo) + `"]`
	body := `{"provider": "bitbucket", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
			"allow_repos": ["` + repo + `"]}`
	// The default profile is defined because every policy must define it, and
	// it is given the same body: the service reads the profile the class's row
	// names, and a fixture whose two profiles differed would answer a
	// deployment reading the wrong one with a repository it does not admit.
	profiles := `"` + projectpolicy.DefaultProfileName + `": ` + body
	if sharedCodingProfile != projectpolicy.DefaultProfileName {
		profiles += `, "` + sharedCodingProfile + `": ` + body
	}
	return `{
		"version": 9,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ` + both + `,
		"accounts": {
			"default": {"allow_repos": ` + both + `},
			"` + testReviewAccount + `": {"allow_repos": ` + both + `}
		},
		"profiles": {` + profiles + `},
		"credentials": {"fallback": "auto"},
		"bitbucket_token": {"allow_repos": ` + both + `, "proxy": true}
	}`
}

// proxyReviewSvc is the installation under test for the REVIEW-only job
// (C3.9a): the caller is that job's own service account, its run identity names
// the pull requests it reviews and no branch (reviewRunToken), and the
// repository its slug names is the fixture's Bitbucket repository.
//
// The identity's claim names that ONE repository, and deliberately: the
// sibling above is admitted by the block and by its own child node, so every
// test that is about the pairing below is a test about the pairing and not
// about a policy that would have refused the call anyway.
func proxyReviewSvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *proxyUpstream, string) {
	t.Helper()
	up := newProxyUpstream(t)
	doc, token := proxyBundleDoc(t)
	slug := bitbucketSlug(t, testBitbucketRepo)
	s := newReviewSvcSpelled(t, testReviewSA, testReviewSA, func(s *svc, cfg *Config) {
		s.slug = slug
		s.repo = testCanonical(t, testBitbucketRepo)
		cfg.Client = up.client()
		pol := &fakePolicy{shared: decodeTestPolicy(t, proxyReviewPolicyDoc(t)), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
		s.policy.admissions = map[string]*projectpolicy.RepoPolicy{
			slug:                               decodeTestChild(t, testChildDoc(testReviewAccount)),
			bitbucketSlug(t, proxySiblingRepo): decodeTestChild(t, testChildDoc(testReviewAccount)),
		}
		s.src.docs = [][]byte{doc}
		for _, m := range mutate {
			m(s, cfg)
		}
	})
	return s, up, token
}

// proxyReviewCall is one call of this route as the installation's review-only
// job: the review account's Google ID token beside a run identity that names
// the pull requests it reviews and no branch.
func (s *svc) proxyReviewCall(t *testing.T, method, path string, body []byte, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.proxyCallAs(t, method, path, body, s.reviewRunToken(), s.reviewJobToken(), s.job, mutate...)
}

// reviewRunTokenOf is the review-only job's run identity for ANOTHER
// repository: the slug claims of a run of that repository, the name that run
// itself signed (T8, R1) and the fpr every review identity carries. It is how a
// test presents an identity the pairing must refuse — the account is the review
// job's and the repository is not the one the installation serves it.
func (s *svc) reviewRunTokenOf(t *testing.T, repo string, prs ...int) string {
	t.Helper()
	slug := bitbucketSlug(t, repo)
	return s.runToken(
		func(c map[string]any) { c["fs"] = slug },
		func(c map[string]any) { c["frp"] = testCanonical(t, repo) },
		func(c map[string]any) { c["sub"] = "r~" + slug + "~" + s.run },
		func(c map[string]any) { c["user_id"] = "r~" + slug + "~" + s.run },
		func(c map[string]any) { c["fpr"] = append([]int{}, prs...) },
	)
}

// proxySharedSvc is the installation under test for a SHARED project job's
// caller (B5.3): the review fixture's installation — the same repository, the
// same bundle, the same fake upstream — with the class's own row in both
// tables and the profile that row serves, so the caller is a coding run of a
// shared Bitbucket job rather than a review one.
//
// The row is what the verifier answers the class by (AuthConfig.SharedJobAccounts)
// and what the pairing's table holds (Config.SharedAccounts), and a deployment
// hands both the same rows (SharedJobAccountsFor). The published profile is the
// fixture's own document plus a profiles block, because a shared caller is
// bound to its profile's repositories by the project's own answer
// (projectpolicy.Admits) and the review document defines no profile at all.
//
// A shared caller's binding is the repository its identity's own claim names
// (T8), so a test that presents an identity of another repository reaches the
// PROFILE's gate directly, with no table between them.
func proxySharedSvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *proxyUpstream, string) {
	t.Helper()
	sibling := bitbucketSlug(t, proxySiblingRepo)
	return proxyReviewSvc(t, append([]func(*svc, *Config){
		func(s *svc, cfg *Config) {
			cfg.SharedAccounts = []SharedJobAccount{{
				Email:   testSharedSA,
				Profile: sharedCodingProfile,
				Repos:   []string{testCanonical(t, testBitbucketRepo)},
			}}
			pol := &fakePolicy{shared: decodeTestPolicy(t, proxySharedCodingPolicyDoc(t)), sharedFound: true}
			cfg.Policy, s.policy = pol, pol
			s.policy.admissions = map[string]*projectpolicy.RepoPolicy{
				s.slug:  decodeTestChild(t, testChildDoc(testReviewAccount)),
				sibling: decodeTestChild(t, testChildDoc(testReviewAccount)),
			}
		},
	}, mutate...)...)
}

// sharedProfileAdmitsTheSibling widens the fixture's shared job to the
// fixture's other repository, which is the state a shared job exists for: one
// job serving every repository its profile names (D2302, F40). The project's
// enrollment and the token's block already name both, so the profile's own list
// is the only published gate that moves — and it is the gate the pairing reads
// (projectpolicy.Admits).
//
// The class's own row moves with it, and deliberately: the row is the
// deployment's statement of what the job was deployed for and mirrors the
// published profile's allow_repos (SharedJobAccountFor), so a deployment that
// serves both repositories hands both lists the same two. Widening the profile
// alone would leave the pairing's ROW gate closing first, and the test would be
// about the row rather than about the profile the acceptance names.
func sharedProfileAdmitsTheSibling(t *testing.T) func(*svc, *Config) {
	t.Helper()
	both := []string{testCanonical(t, testBitbucketRepo), testCanonical(t, proxySiblingRepo)}
	return func(_ *svc, cfg *Config) {
		pol := cfg.Policy.(*fakePolicy)
		pr := pol.shared.Profiles[sharedCodingProfile]
		pr.AllowRepos = append([]string{}, both...)
		pol.shared.Profiles[sharedCodingProfile] = pr
		for i := range cfg.SharedAccounts {
			if cfg.SharedAccounts[i].Email == testSharedSA {
				cfg.SharedAccounts[i].Repos = append([]string{}, both...)
			}
		}
	}
}

// proxySharedCall is one call of this route as the fixture's shared project
// job: the class's own account (sharedJobToken, review_test.go) beside a run
// identity of the repository given.
//
// The identity is a coding run's — the branch it pushes (fb) and the pull
// requests it may write (fpr) over the claims of the repository it names —
// because a shared job is a coding job, and the repository is a parameter
// because the class serves every repository its profile admits: which one the
// pairing resolves is exactly what the class's tests are about.
//
// The repository is named canonically, and the slug is derived from it: since
// T8 a run identity's repository is its own claim (frp), which must hash to the
// slug it carries, so a caller that passed a slug could name no repository at
// all.
//
// The job name these calls report is the fixture's per-repository job's
// (s.job) and deliberately not a shared one. The class comes off the verified
// email and never off the X-Fugaro-Run-Job header, so a caller that writes the
// wrong job name must still be answered as what its account is.
func (s *svc) proxySharedCall(t *testing.T, method, path string, body []byte, canonical string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	provider, repo, ok := strings.Cut(canonical, "/")
	if !ok {
		t.Fatalf("the repository %q the caller names is not a canonical provider/owner/name", canonical)
	}
	slug, err := task.Slug(provider, repo)
	if err != nil {
		t.Fatalf("the repository %q the caller names has no slug: %v", canonical, err)
	}
	claims := append(proxyClaims(s.proxyBranch()),
		func(c map[string]any) { c["frp"] = canonical },
		func(c map[string]any) { c["fs"] = slug },
		func(c map[string]any) { c["sub"] = "r~" + slug + "~" + s.run },
		func(c map[string]any) { c["user_id"] = "r~" + slug + "~" + s.run },
	)
	run := s.sharedRunToken(claims...)
	return s.proxyCallAs(t, method, path, body, run, s.sharedJobToken(), s.job, mutate...)
}

// noTokenAnywhere is this route's oldest promise read on the review class's own
// calls: the bundle's token travels to bitbucket.org and into nothing this
// service writes or answers (G5, C1.13).
func (s *svc) noTokenAnywhere(t *testing.T, token, answer string) {
	t.Helper()
	for what, text := range map[string]string{
		"the answer":     answer,
		"the log":        s.logs.String(),
		"the audit line": s.audit.String(),
	} {
		if strings.Contains(text, token) {
			t.Errorf("%s carries the bundle's Bitbucket token", what)
		}
	}
}

// TestReviewCallerFetchesItsRepositoryThroughTheBitbucketProxy: the fetch is
// the call the whole review is built on — the diff and the files the reviewer
// reads come from the checkout this fetch makes — and the review-only job is
// served it exactly as a writing run is: same rebuilt URL, same bundle token,
// and an audit line naming the review account that asked.
func TestReviewCallerFetchesItsRepositoryThroughTheBitbucketProxy(t *testing.T) {
	s, up, token := proxyReviewSvc(t)
	up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

	resp, ans := s.proxyReviewCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the review caller's fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	got := up.only(t)
	if got.host != "bitbucket.org" || got.scheme != "https" {
		t.Errorf("the fetch was addressed to %s://%s, want https://bitbucket.org", got.scheme, got.host)
	}
	if want := "/" + proxyGitPath("info/refs"); got.path != want {
		t.Errorf("the fetch's upstream path = %q, want %q", got.path, want)
	}
	if got.query != "service=git-upload-pack" {
		t.Errorf("the fetch's upstream query = %q, want service=git-upload-pack", got.query)
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(bitbucket.GitUsername+":"+token))
	if got.auth != wantAuth {
		t.Errorf("the upstream was shown %q as its credential, want the bundle's token as git's own x-token-auth Basic", got.auth)
	}

	line := s.onlyAuditLine(t)
	if line["purpose"] != PurposeGit || line["credential"] != config.BitbucketSecret || line["status"] != StatusOK {
		t.Errorf("the audit line = %v, want the git purpose, the bundle's credential and ok", line)
	}
	// The line names the review job's own account as the caller and the run's
	// repository, and it carries no value of the credential it names.
	if line["run"] != s.run || line["repository"] != s.slug || line["caller"] != testReviewSA {
		t.Errorf("the audit line = %v, want the run %q of %q called by %q", line, s.run, s.slug, testReviewSA)
	}
	s.noTokenAnywhere(t, token, string(ans))
}

// TestReadOnlyRunWithNoPullRequestFetchesThroughTheBitbucketProxy is the
// troubleshoot diagnosis's clone: a run of the review class that reviews no
// pull request (an empty fpr) is served the repository's fetch, and its
// identity stays read-only.
func TestReadOnlyRunWithNoPullRequestFetchesThroughTheBitbucketProxy(t *testing.T) {
	s, up, _ := proxyReviewSvc(t)
	up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")
	fetch := proxyPath(proxyGitPath("info/refs") + "?service=git-upload-pack")
	resp, ans := s.proxyCallAs(t, http.MethodGet, fetch, nil,
		s.runToken(func(c map[string]any) { c["fpr"] = []int{} }), s.reviewJobToken(), s.job)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
}

// TestReviewCallerReadsItsPullRequestThroughTheBitbucketProxy: the reads a
// review is made of — the pull request it reviews, that pull request's comments
// and the commit under review — are forwarded with the bundle's token as a REST
// bearer, and every line names the Bitbucket API purpose.
func TestReviewCallerReadsItsPullRequestThroughTheBitbucketProxy(t *testing.T) {
	for _, tc := range []struct{ name, path string }{
		{"the pull request it reviews", proxyRESTPath("/pullrequests/7")},
		{"that pull request's comments", proxyRESTPath("/pullrequests/7/comments")},
		{"the commit under review", proxyRESTPath("/commit/abcdef1")},
		{"the repository", proxyRESTPath("")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up, token := proxyReviewSvc(t)
			up.answerWith(http.StatusOK, `{"values":[]}`)

			resp, ans := s.proxyReviewCall(t, http.MethodGet, proxyPath(tc.path), nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the read answered %d, want 200 (%s)", resp.StatusCode, ans)
			}
			got := up.only(t)
			if got.host != "api.bitbucket.org" {
				t.Errorf("the read was addressed to %q, want api.bitbucket.org", got.host)
			}
			if want := "/" + tc.path; got.path != want {
				t.Errorf("the read's upstream path = %q, want %q", got.path, want)
			}
			if got.auth != "Bearer "+token {
				t.Errorf("the read was shown %q, want the bundle's token as a REST bearer", got.auth)
			}
			line := s.onlyAuditLine(t)
			if line["purpose"] != PurposeBitbucketAPI || line["credential"] != config.BitbucketSecret || line["status"] != StatusOK {
				t.Errorf("the audit line = %v, want the Bitbucket API purpose, the bundle's credential and ok", line)
			}
		})
	}
}

// TestReviewCallerWritesNothingThroughTheBitbucketProxy is this task's own red
// step. A review-only job's run identity carries fpr and no fb, exactly as a
// review-mode run of a per-repository job does — and fpr is what lets a comment
// be written on the pull requests it names. The two callers are not the same
// caller: this one is served a read-only credential set on every other route
// (D1065), so before the class reached these rules the proxy handed it the one
// write that set exists to refuse.
//
// Every write is refused for the CLASS and, the sharp part, before anything is
// forwarded: the upstream sees zero bytes for every case below — including the
// comment on pull request 7, which is the pull request this very identity names
// in fpr. A route that refused the comment for any rule above the class would
// have had to read the pull request's facts first, which is one upstream call.
func TestReviewCallerWritesNothingThroughTheBitbucketProxy(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"the comment on the pull request fpr names", http.MethodPost, proxyRESTPath("/pullrequests/7/comments"),
			`{"content":{"raw":"a review note"}}`},
		{"the update of the pull request fpr names", http.MethodPut, proxyRESTPath("/pullrequests/7"),
			`{"title":"a rename"}`},
		{"the create of a pull request", http.MethodPost, proxyRESTPath("/pullrequests"),
			`{"title":"a pull request"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, up, token := proxyReviewSvc(t)
			resp, ans := s.proxyReviewCall(t, tc.method, proxyPath(tc.path), []byte(tc.body))
			proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonReadOnly)
			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and a read-only caller's write must forward no byte: %+v", n, up.calls())
			}
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorRequestRefused || line["purpose"] != PurposeBitbucketAPI {
				t.Errorf("the audit line = %v, want the refusal under the Bitbucket API purpose", line)
			}
			s.noTokenAnywhere(t, token, string(ans))
		})
	}

	// A push, of the very ref a writing run would move, and of the two kinds of
	// ref a push must never move: the class is what refuses all three, and the
	// refusal is taken before the pack and before any upstream call.
	for _, ref := range []string{"refs/heads/fugaro/run-r", "refs/tags/v1", "refs/heads/main"} {
		t.Run("a push of "+ref, func(t *testing.T) {
			s, up, _ := proxyReviewSvc(t)
			body := proxyUpdateRequest(ref) + "PACK"
			resp, ans := s.proxyReviewCall(t, http.MethodPost, proxyPath(proxyGitPath("git-receive-pack")), []byte(body))
			proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonReadOnly)
			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and a refused push forwards no byte: %+v", n, up.calls())
			}
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorRequestRefused || line["purpose"] != PurposeGit {
				t.Errorf("the audit line = %v, want the refusal under the git purpose", line)
			}
			// The class is on the service's own line, which is the only place
			// an operator reads it (the caller is told the wire refusal).
			if logged := s.logs.String(); !strings.Contains(logged, "class="+gitproxy.ReasonReadOnly) {
				t.Errorf("the service's own log does not carry the class %q: %s", gitproxy.ReasonReadOnly, logged)
			}
		})
	}
}

// TestReviewCallerIsRefusedTheCallsThisRouteNeverNames: the routes G4 refuses
// are refused for the review class too, and by the classification rather than
// by the class — a merge, an approve and /2.0/workspaces are not calls this
// route names for ANY caller, so they reach bitbucket.org as nothing at all.
func TestReviewCallerIsRefusedTheCallsThisRouteNeverNames(t *testing.T) {
	for _, tc := range []struct{ name, method, path string }{
		{"a merge", http.MethodPost, proxyRESTPath("/pullrequests/7/merge")},
		{"an approve", http.MethodPost, proxyRESTPath("/pullrequests/7/approve")},
		{"the workspaces route", http.MethodGet, "2.0/workspaces"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up, _ := proxyReviewSvc(t)
			resp, ans := s.proxyReviewCall(t, tc.method, proxyPath(tc.path), nil)
			proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and a call that never classified must forward none", n)
			}
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorRequestRefused {
				t.Errorf("the audit line = %v, want the refusal's own wire type", line)
			}
			if auditField(line, "purpose") != "" || auditField(line, "credential") != "" {
				t.Errorf("the audit line = %v, and a call that never classified names neither a purpose nor a credential", line)
			}
		})
	}
}

// TestReviewCallerIsRefusedAnotherRepositoryThroughTheBitbucketProxy is the
// pairing's half of B-adm: the bundle's Bitbucket token may be a workspace or
// project access token that reaches many repositories, so the route must judge
// every call against the ONE repository the run identity's slug names — and a
// path naming another repository, of this workspace or of another, is refused
// rather than served with the token of the whole workspace.
//
// The other repository is one the policy ADMITS: the published block carries
// it, its own child node admits the review account to it and it is a valid row
// of the installation's form. The only thing refusing the call is that the
// pairing put this run in the fixture's repository and nowhere else.
func TestReviewCallerIsRefusedAnotherRepositoryThroughTheBitbucketProxy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		method  string
		path    string
		purpose string
	}{
		{"a fetch of another repository of the same workspace", http.MethodGet,
			proxySiblingRepo + ".git/info/refs?service=git-upload-pack", PurposeGit},
		{"the advertisement of another repository of the same workspace", http.MethodGet,
			proxySiblingRepo + ".git/info/refs?service=git-receive-pack", PurposeGit},
		{"a read of another repository of the same workspace", http.MethodGet,
			"2.0/repositories/" + proxySiblingRepo + "/pullrequests/7", PurposeBitbucketAPI},
		{"a fetch of another workspace's repository", http.MethodGet,
			testElsewhereRepo + ".git/info/refs?service=git-upload-pack", PurposeGit},
		{"a read of another workspace's repository", http.MethodGet,
			"2.0/repositories/" + testElsewhereRepo + "/pullrequests/7", PurposeBitbucketAPI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up, _ := proxyReviewSvc(t)
			resp, ans := s.proxyReviewCall(t, tc.method, proxyPath(tc.path), nil)
			proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonOtherRepository)
			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and a call for another repository forwards none: %+v", n, up.calls())
			}
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorRequestRefused || auditField(line, "purpose") != tc.purpose {
				t.Errorf("the audit line = %v, want the refusal under the purpose %q", line, tc.purpose)
			}
		})
	}
}

// TestReviewCallerWithoutAPairedIdentityIsRefused: every call of this route is
// made by a caller the pairing placed in one repository, and each way of not
// being that caller is a refusal here — a run identity naming a repository the
// project does not admit, one whose repository does not admit the review
// account and one that carries a branch (the shape of a
// coding run launched into the review job). All three are refused before the
// route is reached, so bitbucket.org sees nothing and the one line each writes
// is the audited refusal itself.
//
// The first was "a repository the installation's table does not hold" until T8:
// the table answered which repository a slug was, and it is gone, so what holds
// a run identity to a repository now is the project's own published admission
// (R1, R3).
func TestReviewCallerWithoutAPairedIdentityIsRefused(t *testing.T) {
	fetch := proxyPath(proxyGitPath("info/refs") + "?service=git-upload-pack")
	for _, tc := range []struct {
		name   string
		mutate func(*svc, *Config)
		runTok func(*svc) string
		jobTok func(*svc) string
	}{
		{
			name:   "a repository the project's policy does not admit",
			runTok: func(s *svc) string { return s.reviewRunTokenOf(t, testElsewhereRepo, 7) },
			jobTok: func(s *svc) string { return s.reviewJobToken() },
		},
		{
			name: "a repository whose admission does not name the review account",
			mutate: func(s *svc, _ *Config) {
				admitOnly(t, s, testCanonical(t, proxySiblingRepo), config.DefaultClaudeAccount)
			},
			runTok: func(s *svc) string { return s.reviewRunToken() },
			jobTok: func(s *svc) string { return s.reviewJobToken() },
		},
		{
			name:   "a run identity that carries a branch",
			runTok: func(s *svc) string { return s.runToken(proxyClaims(s.proxyBranch())...) },
			jobTok: func(s *svc) string { return s.reviewJobToken() },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var extra []func(*svc, *Config)
			if tc.mutate != nil {
				extra = append(extra, tc.mutate)
			}
			s, up, _ := proxyReviewSvc(t, extra...)

			resp, ans := s.proxyCallAs(t, http.MethodGet, fetch, nil, tc.runTok(s), tc.jobTok(s), s.job)
			proxyRefused(t, resp, ans, http.StatusForbidden, ErrorUnverifiedRunIdentity, "")

			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and an unpaired caller forwards none: %+v", n, up.calls())
			}
			// A refusal taken above the classification names no purpose and no
			// credential (routeAct's rule for this route): the service had not
			// yet decided what the call was.
			line := s.onlyAuditLine(t)
			if line["status"] != ErrorUnverifiedRunIdentity {
				t.Errorf("the audit line = %v, want the refusal's own wire type", line)
			}
			if auditField(line, "purpose") != "" || auditField(line, "credential") != "" {
				t.Errorf("the audit line = %v, and a refusal taken above the classification names neither", line)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// The shared class (B5.3, G21)
// ---------------------------------------------------------------------------

// TestBitbucketProxyPairsASharedJob is this task's red step, and it is B5.3's
// "the Bitbucket route serves a shared caller for a profile repository": the
// class this route refused whole until now is served it, for the repository its
// run identity names and for no other.
//
// The fetch is the call a coding run is built on — the clone, the submodule
// traffic and the LFS traffic all hang off it — and a shared Bitbucket job's
// container holds no token at all (D2302), so this route is the only way such a
// run reaches git. What bitbucket.org is shown is the bundle's token and never
// the caller's own Google ID token, and the audit line names the run, the
// repository the pairing resolved and the class's own account.
//
// The two cases are the class's two halves. The first is the repository the run
// identity names, which is what the pairing resolved and what the route holds
// the request to. The second is the profile's OTHER repository: a shared job is
// one job serving every repository its profile admits, so the repository a call
// is served for is the identity's own and never the one the job was deployed
// over — the account names no repository, and reading one out of it is the
// mistake F40 exists to prevent.
//
// Both calls carry the fixture's per-repository job's name in X-Fugaro-Run-Job
// and are answered as the shared class all the same: the class is read off the
// verified email and never off text the caller writes.
func TestBitbucketProxyPairsASharedJob(t *testing.T) {
	t.Run("the repository the run identity names", func(t *testing.T) {
		s, up, token := proxySharedSvc(t)
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

		resp, ans := s.proxySharedCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil, s.repo)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the shared caller's fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if string(ans) != "001e# service=git-upload-pack\n0000" {
			t.Errorf("the answer = %q, and the upstream's bytes must be relayed unchanged", ans)
		}
		got := up.only(t)
		if got.host != "bitbucket.org" || got.scheme != "https" {
			t.Errorf("the fetch was addressed to %s://%s, want https://bitbucket.org", got.scheme, got.host)
		}
		if want := "/" + proxyGitPath("info/refs"); got.path != want {
			t.Errorf("the fetch's upstream path = %q, want %q", got.path, want)
		}
		if got.query != "service=git-upload-pack" {
			t.Errorf("the fetch's upstream query = %q, want service=git-upload-pack", got.query)
		}
		wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(bitbucket.GitUsername+":"+token))
		if got.auth != wantAuth {
			t.Errorf("the upstream was shown %q as its credential, want the bundle's token as git's own x-token-auth Basic", got.auth)
		}
		// The caller's own identity does not travel: the run identity and the
		// run-job header are this contract's, and the job's Google ID token is
		// what the Authorization assertion above reads as overwritten.
		for _, h := range []string{HeaderRunIdentity, HeaderRunJob} {
			if v := got.header.Get(h); v != "" {
				t.Errorf("the upstream was shown %s: %q, and this contract's own headers never leave the process", h, v)
			}
		}

		line := s.onlyAuditLine(t)
		if line["purpose"] != PurposeGit || line["credential"] != config.BitbucketSecret || line["status"] != StatusOK {
			t.Errorf("the audit line = %v, want the git purpose, the bundle's credential and ok", line)
		}
		if line["run"] != s.run || line["repository"] != s.slug || line["caller"] != testSharedSA {
			t.Errorf("the audit line = %v, want the run %q of %q called by %q", line, s.run, s.slug, testSharedSA)
		}
		s.noTokenAnywhere(t, token, string(ans))
	})

	t.Run("the profile's other repository", func(t *testing.T) {
		s, up, token := proxySharedSvc(t, sharedProfileAdmitsTheSibling(t))
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")
		sibling := bitbucketSlug(t, proxySiblingRepo)

		resp, ans := s.proxySharedCall(t, http.MethodGet,
			proxyPath(proxySiblingRepo+".git/info/refs?service=git-upload-pack"), nil, testCanonical(t, proxySiblingRepo))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the shared caller's fetch of the profile's other repository answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if want := "/" + proxySiblingRepo + ".git/info/refs"; up.only(t).path != want {
			t.Errorf("the fetch's upstream path = %q, want %q", up.only(t).path, want)
		}
		line := s.onlyAuditLine(t)
		if line["repository"] != sibling || line["caller"] != testSharedSA {
			t.Errorf("the audit line = %v, want the repository %q called by %q", line, sibling, testSharedSA)
		}
		s.noTokenAnywhere(t, token, string(ans))
	})
}

// TestBitbucketProxyRefusesARepoOutsideTheProfile is B5.3's other two cases
// read as one table: the class is served one repository — the one its run
// identity names, resolved through the installation's table and admitted by the
// calling job's profile — and every other repository is refused, by whichever
// of the three gates says no.
//
//   - a run identity of a repository the calling job's profile does not admit
//     is refused at the PAIRING, above this route and before the bundle is
//     read. The row names the repository and the profile does not, which is the
//     state the project's own verdict exists for: the row is the deployment's
//     statement and the published profile may be the narrower of the two
//     (projectpolicy.Admits, B5.1's review finding).
//   - a request naming another repository than the identity's is refused by the
//     route's own binding (other_repository), of this workspace or of another.
//     This is the case the class makes sharp: what the route forwards reaches
//     the whole workspace, so the ONE repository the pairing fixed is the whole
//     of what a call may be served for.
//   - a repository the published block does not list is refused as
//     not_admitted, and one an installation does not proxy at all as proxy_off.
//     The two are Decide's own gates (G3, G9) and the reason the profile's list
//     is not the verdict: a profile may admit a repository the token's block
//     does not, and the block is what says whether this installation forwards a
//     token there at all.
//
// Every case is asserted to forward no byte, to leave exactly one audit line,
// and to name the class's own account as the caller: a refused call is a call
// bitbucket.org never sees, and it is recorded once like every other refusal.
func TestBitbucketProxyRefusesARepoOutsideTheProfile(t *testing.T) {
	siblingCanonical := testCanonical(t, proxySiblingRepo)
	own := proxyPath(proxyGitPath("info/refs") + "?service=git-upload-pack")
	siblings := proxyPath(proxySiblingRepo + ".git/info/refs?service=git-upload-pack")
	for _, tc := range []struct {
		name      string
		canonical string
		path      string
		asked     string
		mutate    func(*svc, *Config)
		status    int
		typ       string
		class     string
	}{
		{
			name:      "a run identity of a repository the calling job's profile does not admit",
			canonical: siblingCanonical,
			path:      siblings,
			mutate: func(_ *svc, cfg *Config) {
				// The row names the repository, so the gate that closes is the
				// profile's and not the row's.
				cfg.SharedAccounts = []SharedJobAccount{{
					Email:   testSharedSA,
					Profile: sharedCodingProfile,
					Repos:   []string{testCanonical(t, testBitbucketRepo), siblingCanonical},
				}}
			},
			status: StatusUnverified,
			typ:    ErrorUnverifiedRunIdentity,
		},
		{
			name:      "a fetch of another repository of the same workspace",
			canonical: testCanonical(t, testBitbucketRepo),
			path:      siblings,
			asked:     proxySiblingRepo,
			status:    StatusRequestRefused,
			typ:       ErrorRequestRefused,
			class:     gitproxy.ReasonOtherRepository,
		},
		{
			name:      "a fetch of another workspace's repository",
			canonical: testCanonical(t, testBitbucketRepo),
			path:      proxyPath(testElsewhereRepo + ".git/info/refs?service=git-upload-pack"),
			asked:     testElsewhereRepo,
			status:    StatusRequestRefused,
			typ:       ErrorRequestRefused,
			class:     gitproxy.ReasonOtherRepository,
		},
		{
			name:      "a repository the published block does not list",
			canonical: testCanonical(t, testBitbucketRepo),
			path:      own,
			mutate: func(_ *svc, cfg *Config) {
				pol := cfg.Policy.(*fakePolicy)
				pol.shared.BitbucketToken.AllowRepos = []string{siblingCanonical}
			},
			status: StatusRequestRefused,
			typ:    ErrorRequestRefused,
			class:  gitproxy.ReasonNotAdmitted,
		},
		{
			name:      "an installation that does not proxy",
			canonical: testCanonical(t, testBitbucketRepo),
			path:      own,
			mutate: func(_ *svc, cfg *Config) {
				pol := cfg.Policy.(*fakePolicy)
				pol.shared.BitbucketToken.Proxy = false
			},
			status: StatusRequestRefused,
			typ:    ErrorRequestRefused,
			class:  gitproxy.ReasonProxyOff,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var extra []func(*svc, *Config)
			if tc.mutate != nil {
				extra = append(extra, tc.mutate)
			}
			s, up, _ := proxySharedSvc(t, extra...)

			resp, ans := s.proxySharedCall(t, http.MethodGet, tc.path, nil, tc.canonical)
			if tc.class == "" {
				if resp.StatusCode != tc.status {
					t.Fatalf("the call answered %d, want %d (%s)", resp.StatusCode, tc.status, ans)
				}
				if got := refusal(t, resp.StatusCode, ans); got.Error != tc.typ {
					t.Errorf("the refusal is %q, want %q: %s", got.Error, tc.typ, got.Message)
				}
			} else {
				proxyRefused(t, resp, ans, tc.status, tc.typ, tc.class)
			}
			if n := up.count(); n != 0 {
				t.Fatalf("the upstream saw %d calls, and a refused repository forwards nothing: %+v", n, up.calls())
			}
			line := s.onlyAuditLine(t)
			if line["status"] != tc.typ {
				t.Errorf("the audit line = %v, want the refusal's own wire type %q", line, tc.typ)
			}
			// The line names the run and the repository the CALL was made
			// under — the identity's own — and never the one the request asked
			// for: a refused call is recorded as the act it was, and the byte
			// the caller sent is not what an audit line is for.
			provider, rest, _ := strings.Cut(tc.canonical, "/")
			wantSlug, slugErr := task.Slug(provider, rest)
			if slugErr != nil {
				t.Fatalf("the case's repository %q has no slug: %v", tc.canonical, slugErr)
			}
			if line["run"] != s.run || line["repository"] != wantSlug {
				t.Errorf("the audit line = %v, want the run %q of %q", line, s.run, wantSlug)
			}
			// A refusal taken above the classification names no purpose and no
			// credential (routeAct's rule for this route): the service had not
			// yet decided what the call was.
			if tc.class == "" && (auditField(line, "purpose") != "" || auditField(line, "credential") != "") {
				t.Errorf("the audit line = %v, and a refusal taken above the classification names neither a purpose nor a credential", line)
			}
			// The class is the only thing that tells a refusal of a repository
			// from a refusal of a ref, and the operator's own line is the only
			// place it survives: the refusal's body carries it too, and a git
			// client shows the status and not the body (refuseProxyReason).
			if tc.class != "" {
				if !strings.Contains(s.logs.String(), "class="+tc.class) {
					t.Errorf("the operator's line for the refusal does not name the class %q: %s", tc.class, s.logs.String())
				}
				if tc.asked != "" && strings.Contains(s.logs.String(), tc.asked) {
					t.Errorf("the operator's line carries %q, a repository the caller asked for and this service never echoes", tc.asked)
				}
			}
			if got := auditField(line, "caller"); got != testSharedSA {
				t.Errorf("the audit line names the caller %v, want the shared job's own account %q", got, testSharedSA)
			}
		})
	}
}

// TestBitbucketProxyPerRepoPairingUnchanged: a per-repository job's pairing is
// its own job account's repository (G3, review finding N1), and this task left
// it exactly where it was — the pairing is the shared class's binding, and only
// the shared class's.
//
// The installation here is the state that tells the two apart: the published
// policy admits BOTH of the fixture's repositories, in the token's block, while
// the calling job's account is bound to one of them. What refuses a call for
// the other is that binding and nothing about the policy — which is the whole
// difference between the class a shared job is and the one a per-repository job
// is, and the property a change to the shared class's pairing is likeliest to
// move by accident.
func TestBitbucketProxyPerRepoPairingUnchanged(t *testing.T) {
	svcWithBothAdmitted := func(t *testing.T) (*svc, *proxyUpstream) {
		t.Helper()
		s, up, _ := proxySvc(t, func(s *svc, cfg *Config) {
			pol := &fakePolicy{shared: decodeTestPolicy(t, proxyReviewPolicyDoc(t)), sharedFound: true}
			cfg.Policy, s.policy = pol, pol
		})
		return s, up
	}

	t.Run("the job account's own repository is served", func(t *testing.T) {
		s, up := svcWithBothAdmitted(t)
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the per-repository caller's fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if up.count() != 1 {
			t.Fatalf("the upstream saw %d calls, want the one the fetch makes", up.count())
		}
		line := s.onlyAuditLine(t)
		if line["run"] != s.run || line["repository"] != s.slug || line["caller"] != testJobSA {
			t.Errorf("the audit line = %v, want the run %q of %q called by %q", line, s.run, s.slug, testJobSA)
		}
	})

	t.Run("another repository the policy admits is refused", func(t *testing.T) {
		s, up := svcWithBothAdmitted(t)

		resp, ans := s.proxyCall(t, http.MethodGet, proxyPath(proxySiblingRepo+".git/info/refs?service=git-upload-pack"), nil)
		proxyRefused(t, resp, ans, StatusRequestRefused, ErrorRequestRefused, gitproxy.ReasonOtherRepository)
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a repository the job account is not bound to forwards nothing: %+v", n, up.calls())
		}
	})
}

// ---------------------------------------------------------------------------
// The run's claims (RS2b, D3601)
// ---------------------------------------------------------------------------

// withRunScope answers C-RS's run-scope source out of the claim set a test
// names, in place of the stub, for the length of that test.
//
// The source is a package variable the contract declares and I-RS fills with
// the real one, so a side written against the contract answers it for its own
// tests: the stub's answer is the zero scope, which is the claims no launcher
// has minted yet, and only a test that HAS a claim set can ask what this route
// does with one. What answered before is restored on cleanup, because the
// variable is the package's.
func withRunScope(t *testing.T, claims identitywire.RunScope) {
	t.Helper()
	before := runScopeSource
	runScopeSource = claimedRunScope{claims: claims}
	t.Cleanup(func() { runScopeSource = before })
}

// claimedRunScope is one claim set for every caller — this route must read the
// claims an identity carries and never the caller they came from — with a
// storage half that serves nothing: a test of this route's scope has no boundary
// to draw, and the storage route is another file's.
type claimedRunScope struct {
	claims identitywire.RunScope
}

func (c claimedRunScope) RunScope(Identity) identitywire.RunScope { return c.claims }

func (claimedRunScope) StorageToken(context.Context, identitywire.RunScope) (identitywire.StorageTokenAnswer, error) {
	return identitywire.StorageTokenAnswer{}, ErrStorageTokenUnavailable
}

// repoClaimSet is a whole claim set naming one repository: the claim this route
// is scoped by (repo) beside the four C-RS's Validate requires of any scope a
// reader may act on, so a fixture is a claim set a launcher could have written
// and not one this route reads for a field of it.
func repoClaimSet(repo string) identitywire.RunScope {
	return identitywire.RunScope{
		Repo:     repo,
		Forge:    identitywire.ForgeBitbucket,
		Workflow: "coding",
		Purpose:  identitywire.PurposeCode,
		Job:      "fugaro-p-default-bitbucket",
	}
}

// TestBitbucketScopeFromClaims is this task's red step, and it is RS2b's whole
// acceptance: a proxied RUN's call is scoped by the repository its claim set
// names (C-RS's `repo`, read through the run-scope source that contract
// declares) and never by the calling job account's pairing.
//
// The class the cases are read against is the SHARED one, and deliberately: a
// shared project job's account names no repository of its own (G21, F40), so
// the repository a call is served for is the run's own and the pairing is
// nothing but a resolution of it — which is the shape every profile job has
// once the switch is on.
//
// Four cases, and the first is the failure the red step names: the claims name
// the profile's OTHER repository, so the call is served for it (the fetch
// reaches bitbucket.org on that repository's path, and the audit line names it)
// where the pairing the front door made answered the repository the run
// identity's slug named and refused everything else. The second is the other
// half of what the same claims decide (C-RS: purpose decides whether the run
// may write at all): a review run reaches the same repository as a reader, on a
// job whose class says nothing about it.
func TestBitbucketScopeFromClaims(t *testing.T) {
	t.Run("the claims' repository is the scope", func(t *testing.T) {
		s, up, token := proxySharedSvc(t, sharedProfileAdmitsTheSibling(t))
		up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")
		sibling := bitbucketSlug(t, proxySiblingRepo)
		withRunScope(t, repoClaimSet(sibling))

		resp, ans := s.proxySharedCall(t, http.MethodGet,
			proxyPath(proxySiblingRepo+".git/info/refs?service=git-upload-pack"), nil, testCanonical(t, proxySiblingRepo))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
		}
		if want := "/" + proxySiblingRepo + ".git/info/refs"; up.only(t).path != want {
			t.Errorf("the fetch's upstream path = %q, want %q", up.only(t).path, want)
		}
		// The run identity these calls carry names the fixture's repository
		// (proxySharedCall's slug) and the claims name the sibling, so a line
		// naming the identity's repository would be this route reporting a
		// repository the call was not served for.
		line := s.onlyAuditLine(t)
		if line["repository"] != sibling || line["caller"] != testSharedSA {
			t.Errorf("the audit line = %v, want the claims' repository %q called by %q", line, sibling, testSharedSA)
		}
		s.noTokenAnywhere(t, token, string(ans))
	})

	t.Run("a review run's push is refused for its purpose alone", func(t *testing.T) {
		s, up, token := proxySharedSvc(t, sharedProfileAdmitsTheSibling(t))
		sibling := bitbucketSlug(t, proxySiblingRepo)
		claims := repoClaimSet(sibling)
		claims.Purpose = identitywire.PurposeReview
		withRunScope(t, claims)

		// The push is the very ref a coding run of this repository may move,
		// and the caller is a SHARED profile job: its class is the coding one
		// (sharedCodingProfile), so a read-only answer here is the claims' own
		// and nothing else — a profile job's account speaks for every run on
		// it, which is why the purpose has to.
		body := proxyUpdateRequest("refs/heads/" + s.proxyBranch())
		resp, ans := s.proxySharedCall(t, http.MethodPost,
			proxyPath(proxySiblingRepo+".git/git-receive-pack"), []byte(body+"PACK"), testCanonical(t, proxySiblingRepo))
		proxyRefused(t, resp, ans, StatusRequestRefused, ErrorRequestRefused, gitproxy.ReasonReadOnly)
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a review run's push forwards no byte: %+v", n, up.calls())
		}
		line := s.onlyAuditLine(t)
		if line["repository"] != sibling || line["purpose"] != PurposeGit {
			t.Errorf("the audit line = %v, want the claims' repository %q under the git purpose", line, sibling)
		}
		s.noTokenAnywhere(t, token, string(ans))
	})

	t.Run("an identity claiming a repository this deployment does not serve is refused", func(t *testing.T) {
		s, up, _ := proxySharedSvc(t)
		// The identity's claim names a repository of the fixture's workspace
		// that no profile of this deployment admits, and the CALL names the
		// fixture's own: the refusal is the claim's and not the request's,
		// which is what tells an identity this deployment cannot serve from a
		// repository the request asked for. T8 took the run-scope slug out of
		// this question — for an installation the claim IS the repository, and
		// the slug a launcher also mints cannot widen it.
		resp, ans := s.proxySharedCall(t, http.MethodGet,
			proxyPath(proxyGitPath("info/refs")+"?service=git-upload-pack"), nil, testCanonical(t, testWorkspace+"/repo-c"))
		if resp.StatusCode != StatusUnverified {
			t.Fatalf("an identity claiming a repository the deployment does not serve answered %d, want %d (%s)", resp.StatusCode, StatusUnverified, ans)
		}
		if e := refusal(t, resp.StatusCode, ans); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q: %s", e.Error, ErrorUnverifiedRunIdentity, e.Message)
		}
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a claim this deployment cannot serve forwards nothing: %+v", n, up.calls())
		}
		s.onlyAuditLine(t)
	})

	t.Run("the identity's claim is the whole of what the call may reach", func(t *testing.T) {
		s, up, _ := proxySharedSvc(t, sharedProfileAdmitsTheSibling(t))

		// The run-scope source answers the zero scope — the claims no launcher
		// has minted yet, which is every job of the release behind — so the
		// repository the front door's own resolution fixed is the whole of what
		// the call may reach, whatever the profile admits.
		resp, ans := s.proxySharedCall(t, http.MethodGet,
			proxyPath(proxySiblingRepo+".git/info/refs?service=git-upload-pack"), nil, s.repo)
		proxyRefused(t, resp, ans, StatusRequestRefused, ErrorRequestRefused, gitproxy.ReasonOtherRepository)
		if n := up.count(); n != 0 {
			t.Fatalf("the upstream saw %d calls, and a repository outside the claim forwards nothing: %+v", n, up.calls())
		}
	})
}

// TestBitbucketProxyRechecksThePublishedAdmission pins R3 on this route (D3740,
// D3741): the repository a call is served for — a run's own, resolved from the
// signed claim through the installation's table, and a build's, the pairing's
// answer — is held to the project's published allow_repos per call.
//
// Neither half checked that before. A run's gate was the installation's table
// and nothing else, and a build's was its pairing plus the node's own
// bitbucket_token.allow_repos (gitproxy.Decide); the member's own policy was
// read for its token and never for its admission (F9). So a repository an
// operator took out of the project's list kept being proxied until the block
// was rewritten, which is the gap R3 closes.
func TestBitbucketProxyRechecksThePublishedAdmission(t *testing.T) {
	fetch := proxyPath(proxyGitPath("info/refs") + "?service=git-upload-pack")
	canonical := testCanonical(t, testBitbucketRepo)

	t.Run("a run's call for a repository the project's own list dropped", func(t *testing.T) {
		s, up, _ := proxySvc(t, func(s *svc, _ *Config) {
			// The identity's claim still names the repository and the node's own
			// block still admits it with the proxy switch on: the project's
			// top-level list is the one thing that dropped it, so what refuses
			// the call below is this check and not another gate of the route.
			s.policy.shared = decodeTestPolicy(t, `{
				"version": 9,
				"budget": `+testBudgetDoc+`,
				"allow_repos": [],
				"accounts": {"default": {"allow_repos": ["`+canonical+`"]}},
				"credentials": {"fallback": "auto"},
				"bitbucket_token": {"allow_repos": ["`+canonical+`"], "proxy": true}
			}`)
		})

		resp, body := s.proxyCall(t, http.MethodGet, fetch, nil)
		proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonNotAdmitted)
		if n := up.count(); n != 0 {
			t.Errorf("the upstream saw %d calls, and a repository the project does not admit reaches no forge: %+v", n, up.calls())
		}
		line := s.onlyAuditLine(t)
		if got := auditField(line, "status"); got != ErrorRequestRefused {
			t.Errorf("the line's status is %q, want %q", got, ErrorRequestRefused)
		}
		if got := auditField(line, "repository"); got != s.slug {
			t.Errorf("the line's repository is %q, want the installation's own key %q for the repository the call was served for", got, s.slug)
		}
	})

	t.Run("the same call is served while the project admits the repository", func(t *testing.T) {
		s, up, _ := proxySvc(t)
		resp, body := s.proxyCall(t, http.MethodGet, fetch, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("the call answered %d, want the repository the project admits to be served: %s", resp.StatusCode, body)
		}
		if n := up.count(); n != 1 {
			t.Errorf("the upstream saw %d calls, want the one the proxy forwards: %+v", n, up.calls())
		}
	})

	t.Run("a build's call for a repository the project's own list dropped", func(t *testing.T) {
		s, up, _ := buildProxySvc(t)
		// The grant is made under the whole policy, and the operator removes the
		// repository from the project's own list afterwards — which is the state
		// the gap was about: a live pairing, the node still admitting the
		// repository with the proxy on, and the project serving it no longer.
		buildGrant(t, s)
		s.policy.shared = decodeTestPolicy(t, strings.Replace(
			buildProxyPolicyDoc(t), `"`+canonical+`", `, "", 1))

		resp, body := s.buildProxyCall(t, http.MethodGet, fetch, nil)
		proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonNotAdmitted)
		if n := up.count(); n != 0 {
			t.Errorf("the upstream saw %d calls, and a repository the project does not admit reaches no forge: %+v", n, up.calls())
		}
		if got := auditField(s.onlyAuditLine(t), "caller"); got != testBuildSA {
			t.Errorf("the line's caller is %q, want the build identity %q", got, testBuildSA)
		}
	})
}

func TestUpstreamKeepsListingSlash(t *testing.T) {
	s, up, _ := personProxySvc(t)
	up.answerWith(http.StatusOK, "{}")
	tok := s.personToken(testPersonAccount)
	for i, tc := range []string{"/src/abcdef1/", "/src/abcdef1/docs/backlog/", "/src/abcdef1/docs/a.md"} {
		resp, ans := s.personProxyCall(t, http.MethodGet, proxyRESTPath(tc), tok)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s answered %d (%s)", tc, resp.StatusCode, ans)
		}
		if got, want := up.calls()[i].path, "/2.0/repositories/"+testBitbucketRepo+tc; got != want {
			t.Errorf("upstream path = %q, want %q", got, want)
		}
	}
	resp, _ := s.personProxyCall(t, http.MethodGet, proxyRESTPath("/src/abcdef1//"), tok)
	if resp.StatusCode == http.StatusOK || len(up.calls()) != 3 {
		t.Errorf("an empty segment reached upstream (status %d)", resp.StatusCode)
	}
}
