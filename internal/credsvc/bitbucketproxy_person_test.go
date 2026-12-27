package credsvc

// The proxy's person half (G1, D3903, R5): a person's or the coordinator's reads
// through the Bitbucket proxy, read-only and bound to one repository of the
// inventory. Credentials are built at run time (fakeCred); no literal here is one.

import (
	"bytes"
	"context"
	"fmt"
	"github.com/dimipaun/fugaro/internal/testutil"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitproxy"
)

const personOtherRepo = "acme/not-in-the-inventory"

// personProxySvc is proxySvc with the person and the coordinator admitted.
func personProxySvc(t *testing.T) (*svc, *proxyUpstream, string) {
	t.Helper()
	return proxySvc(t, admitPersons(t))
}

func admitPersons(t *testing.T) func(*svc, *Config) {
	return func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
	}
}

// personThrottled answers one person's read whose every covering token is held
// for hold; a zero hold marks none.
func personThrottled(t *testing.T, hold time.Duration) (*svc, *proxyUpstream, *http.Response, []byte) {
	t.Helper()
	s, up, stub, _ := proxyReactSvc(t, admitPersons(t))
	if hold > 0 {
		stub.Marks = map[bbtokens.Name]bbtokens.Status{proxyNamedToken: {State: bbtokens.StateExhausted, Until: s.now.Add(hold)}}
	}
	stub.Err = &bbtokens.Refusal{Class: bbtokens.ClassThrottled, Repo: testCanonical(t, testBitbucketRepo)}
	resp, body := s.personProxyCall(t, http.MethodGet, proxyRESTPath("/src/main/fugaro.yaml"), s.personToken(testPersonAccount))
	return s, up, resp, body
}

func TestPersonProxyThrottleAnswers429WithReset(t *testing.T) {
	s, up, resp, body := personThrottled(t, 10*time.Minute)
	e := proxyRefused(t, resp, body, http.StatusTooManyRequests, ErrorExhaustedUntil, "throttled")
	if got := resp.Header.Get("Retry-After"); got != "600" {
		t.Errorf("Retry-After = %q, want 600", got)
	}
	if want := s.now.Add(10 * time.Minute).UnixMilli(); e.ResetAt != want {
		t.Errorf("reset_at = %d, want %d", e.ResetAt, want)
	}
	if e.Class != "" {
		t.Errorf("class = %q, want none: the type names what happened", e.Class)
	}
	if n := up.count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
}

func TestPersonProxyThrottleWithNoHoldHasNoRetryAfter(t *testing.T) {
	_, _, resp, body := personThrottled(t, 0)
	e := proxyRefused(t, resp, body, http.StatusTooManyRequests, ErrorExhaustedUntil, "throttled")
	if got := resp.Header.Get("Retry-After"); got != "" || e.ResetAt != 0 {
		t.Errorf("Retry-After = %q, reset_at = %d, want neither", got, e.ResetAt)
	}
}

func TestPersonProxyThrottleIsOneAuditLine(t *testing.T) {
	s, _, _, body := personThrottled(t, time.Minute)
	line := s.onlyAuditLine(t)
	for k, want := range map[string]string{"caller": testPersonAccount, "status": ErrorExhaustedUntil, "credential": config.BitbucketSecret} {
		if got := auditField(line, k); got != want {
			t.Errorf("the audit line's %s = %q, want %q", k, got, want)
		}
	}
	logs := s.logs.String()
	if !strings.Contains(logs, "class="+string(bbtokens.ClassThrottled)) && !strings.Contains(logs, `"class":"`+string(bbtokens.ClassThrottled)+`"`) {
		t.Errorf("the operator's line does not carry the class: %s", logs)
	}
	for _, out := range []string{logs, string(body)} {
		if strings.Contains(out, string(proxyNamedToken)) {
			t.Errorf("a token is named: %s", out)
		}
	}
}

func TestPersonProxyOtherRefusalsStay400(t *testing.T) {
	s, _, stub, _ := proxyReactSvc(t, admitPersons(t))
	stub.Err = &bbtokens.Refusal{Class: bbtokens.ClassNotCovered, Repo: testCanonical(t, testBitbucketRepo)}
	resp, body := s.personProxyCall(t, http.MethodGet, proxyRESTPath("/src/main/fugaro.yaml"), s.personToken(testPersonAccount))
	e := proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, string(bbtokens.ClassNotCovered))
	if resp.Header.Get("Retry-After") != "" || e.ResetAt != 0 {
		t.Errorf("a refusal that is no throttle names a wait: %s", body)
	}
}

// personProxyCall sends one marked call of the proxy as tok's caller.
func (s *svc) personProxyCall(t *testing.T, method, rest, tok string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, s.http.URL+proxyPath(rest), bytes.NewReader(nil))
	if err != nil {
		t.Fatalf("building the call: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(HeaderPersonProxy, "1")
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

func TestPersonProxyReadsContents(t *testing.T) {
	for _, tc := range []struct {
		name, caller, rest, wantPath, wantQuery string
	}{
		{"a file", testPersonAccount, proxyRESTPath("/src/main/dir/fugaro.yaml"),
			"/2.0/repositories/" + testBitbucketRepo + "/src/main/dir/fugaro.yaml", ""},
		{"the branch list", testPersonAccount, proxyRESTPath("/refs/branches?q=name%3D%22x%22&pagelen=5"),
			"/2.0/repositories/" + testBitbucketRepo + "/refs/branches", "pagelen=5&q=name%3D%22x%22"},
		{"the refs", testCoordinatorAccount, proxyRESTPath("/refs"),
			"/2.0/repositories/" + testBitbucketRepo + "/refs", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up, token := personProxySvc(t)
			up.answerWith(http.StatusOK, "contents")
			resp, body := s.personProxyCall(t, http.MethodGet, tc.rest, s.personToken(tc.caller))
			if resp.StatusCode != http.StatusOK || string(body) != "contents" {
				t.Fatalf("the call answered %d %q, want the upstream's answer", resp.StatusCode, body)
			}
			seen := up.only(t)
			if seen.path != tc.wantPath || seen.query != tc.wantQuery {
				t.Errorf("the upstream saw %s?%s, want %s?%s", seen.path, seen.query, tc.wantPath, tc.wantQuery)
			}
			if seen.auth != "Bearer "+token {
				t.Error("the upstream was not shown the bundle's token")
			}
			for k := range seen.header {
				if strings.HasPrefix(k, "X-Fugaro-") {
					t.Errorf("the upstream saw the contract's own header %s", k)
				}
			}
			line := s.onlyAuditLine(t)
			for k, want := range map[string]string{
				"caller": tc.caller, "purpose": PurposeBitbucketRead, "status": StatusOK,
				"repository": s.slug, "credential": config.BitbucketSecret, "run": "", "job": "",
			} {
				if got := auditField(line, k); got != want {
					t.Errorf("the audit line's %s = %q, want %q", k, got, want)
				}
			}
		})
	}
}

func TestPersonProxyRefusesWrite(t *testing.T) {
	for _, tc := range []struct {
		name, method, rest, class string
	}{
		{"a pull request create", http.MethodPost, proxyRESTPath("/pullrequests"), gitproxy.ReasonReadOnly},
		{"a pull request update", http.MethodPut, proxyRESTPath("/pullrequests/3"), gitproxy.ReasonReadOnly},
		{"a comment", http.MethodPost, proxyRESTPath("/pullrequests/3/comments"), gitproxy.ReasonReadOnly},
		{"a push", http.MethodPost, proxyGitPath("git-receive-pack"), gitproxy.ReasonReadOnly},
		{"who the token is", http.MethodGet, "2.0/user", gitproxy.ReasonNotAdmitted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up, _ := personProxySvc(t)
			resp, body := s.personProxyCall(t, tc.method, tc.rest, s.personToken(testPersonAccount))
			proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, tc.class)
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls, and a person's refused call reaches nobody", n)
			}
			if got := auditField(s.onlyAuditLine(t), "caller"); got != testPersonAccount {
				t.Errorf("the line's caller = %q, want the person", got)
			}
		})
	}
}

func TestPersonProxyRefusesRepoOutsideInventory(t *testing.T) {
	s, up, _ := personProxySvc(t)
	resp, body := s.personProxyCall(t, http.MethodGet, "2.0/repositories/"+personOtherRepo+"/src/main/fugaro.yaml", s.personToken(testPersonAccount))
	proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonNotAdmitted)
	if n := up.count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
	line := s.onlyAuditLine(t)
	if got := auditField(line, "caller"); got != testPersonAccount {
		t.Errorf("the line's caller = %q, want the person", got)
	}
	if got := auditField(line, "status"); got != ErrorRequestRefused {
		t.Errorf("the line's status = %q, want %q", got, ErrorRequestRefused)
	}
}

func TestPersonProxyRefusesRunHeaders(t *testing.T) {
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild} {
		t.Run(h, func(t *testing.T) {
			s, up, _ := personProxySvc(t)
			resp, body := s.personProxyCall(t, http.MethodGet, proxyRESTPath("/src/main/fugaro.yaml"), s.personToken(testPersonAccount),
				func(r *http.Request) { r.Header.Set(h, "x") })
			proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls, want none", n)
			}
			if got := auditField(s.onlyAuditLine(t), "caller"); got != testPersonAccount {
				t.Errorf("the line's caller = %q, want the person", got)
			}
		})
	}
}

func TestPersonProxyCrossClass(t *testing.T) {
	s, up, _ := personProxySvc(t)
	src := proxyRESTPath("/src/main/fugaro.yaml")
	for name, tok := range map[string]string{
		"a run's job":     s.jobToken(),
		"a stranger":      s.personToken("stranger@example.invalid"),
		"an orchestrator": s.personToken(testOrchestratorAccount),
	} {
		resp, body := s.personProxyCall(t, http.MethodGet, src, tok)
		if resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d, want %d: %s", name, resp.StatusCode, StatusUnverified, body)
		}
	}
	// A person's token without the marker is the run half's call, which needs a
	// run identity the person does not hold.
	req, _ := http.NewRequest(http.MethodGet, s.http.URL+proxyPath(src), nil)
	req.Header.Set("Authorization", "Bearer "+s.personToken(testPersonAccount))
	resp, err := s.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("a person without the marker was served by the run half")
	}
	if n := up.count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
	if n := len(s.auditLines(t)); n != 0 {
		t.Errorf("refusals before a caller was verified wrote %d audit lines, want none", n)
	}
}

func TestWorkspaceServiceRefusesPerson(t *testing.T) {
	s := newWS2Scope(t, nil)
	path := proxyPath(proxyRESTPath("/src/main/fugaro.yaml"))
	sc, err := s.res.Resolve(context.Background(), func() *http.Request {
		r := s.request(t, path, wsAccountA)
		r.Header.Set(HeaderPersonProxy, "1")
		return r
	}())
	if err != nil {
		t.Fatalf("Resolve = %v, want the unserved scope", err)
	}
	if sc.Serves(path) {
		t.Fatal("a workspace's scope serves the person half of the proxy (R10)")
	}
	svc := wsService(t, s)
	resp, body := svc.postRaw(t, http.MethodGet, path, func(r *http.Request) {
		r.Header.Set(HeaderPersonProxy, "1")
		r.Header.Set("Authorization", "Bearer "+svc.personToken(testPersonAccount))
	})
	if resp.StatusCode != StatusUnverified {
		t.Errorf("a person's call to a workspace service answered %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
	}
}

func TestRunProxyAdmitsNoNewCall(t *testing.T) {
	s, up, _ := personProxySvc(t)
	for _, rest := range []string{
		proxyRESTPath("/src/main/fugaro.yaml"),
		proxyRESTPath("/refs/branches"),
		proxyRESTPath("/refs"),
	} {
		resp, body := s.proxyCall(t, http.MethodGet, proxyPath(rest), nil)
		proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
	}
	if n := up.count(); n != 0 {
		t.Errorf("the upstream saw %d calls, and a run reaches none of the person-only reads", n)
	}
}

// TestPersonProxyClientReadsThroughTheRealHandler holds the client's hand-copied
// prefix and headers to the handler's: a drift on either side fails here and not
// in a live read.
func TestPersonProxyClientReadsThroughTheRealHandler(t *testing.T) {
	s, up, _ := personProxySvc(t)
	up.answerWith(http.StatusOK, "contents")
	owner, name, _ := strings.Cut(testBitbucketRepo, "/")
	tok := s.personToken(testPersonAccount)
	// A front end replaces Authorization; only the identity header then carries the token.
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("Authorization", "Bearer replaced")
		return http.DefaultTransport.RoundTrip(r)
	})}
	p, err := bitbucket.PersonProxy(s.http.URL, owner, name, func(context.Context) (string, error) { return tok, nil }, hc)
	if err != nil {
		t.Fatalf("PersonProxy: %v", err)
	}
	got, err := p.Contents(context.Background(), "fugaro.yaml", strings.Repeat("a", 40))
	if err != nil || string(got) != "contents" {
		t.Fatalf("the read answered %q, %v, want the upstream's contents", got, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A git fetch is an operator's alone (#7129): the coordinator reads REST only,
// and the push advertisement stays refused.
func TestPersonProxyGitFetch(t *testing.T) {
	const upload, receive = "?service=git-upload-pack", "?service=git-receive-pack"
	for _, tc := range []struct {
		name, caller, rest string
		served             bool
	}{
		{"an operator", testPersonAccount, proxyGitPath("info/refs") + upload, true},
		{"the coordinator", testCoordinatorAccount, proxyGitPath("info/refs") + upload, false},
		{"the pack", testPersonAccount, proxyGitPath("git-upload-pack"), true},
		{"a push advertisement", testPersonAccount, proxyGitPath("info/refs") + receive, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up, _ := personProxySvc(t)
			up.answerWith(http.StatusOK, "refs")
			method := http.MethodGet
			if !strings.Contains(tc.rest, "?") {
				method = http.MethodPost
			}
			resp, body := s.personProxyCall(t, method, tc.rest, s.personToken(tc.caller))
			if !tc.served {
				proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
				if n := up.count(); n != 0 {
					t.Errorf("the upstream saw %d calls", n)
				}
				return
			}
			if resp.StatusCode != http.StatusOK || string(body) != "refs" || up.count() != 1 {
				t.Fatalf("answered %d %q", resp.StatusCode, body)
			}
			line := s.onlyAuditLine(t)
			if got := auditField(line, "status"); got != StatusOK {
				t.Errorf("status %q", got)
			}
			if got := auditField(line, "purpose"); got != PurposeBitbucketFetch {
				t.Errorf("purpose %q", got)
			}
		})
	}
}

// An operator's git-lfs batch is served for a download and refused for an
// upload; the coordinator gets neither (#7159).
func TestPersonProxyLFSBatch(t *testing.T) {
	for _, tc := range []struct {
		caller, operation string
		served            bool
	}{
		{testPersonAccount, "download", true},
		{testPersonAccount, "upload", false},
		{testCoordinatorAccount, "download", false},
	} {
		t.Run(tc.operation+" by "+tc.caller, func(t *testing.T) {
			s, up, _ := personProxySvc(t)
			up.answerWith(http.StatusOK, "objects")
			sent := `{"operation":"` + tc.operation + `","objects":[]}`
			tok := s.personToken(tc.caller)
			resp, body := s.postRaw(t, http.MethodPost, proxyPath(proxyGitPath("info/lfs/objects/batch")), func(r *http.Request) {
				r.Header.Set(HeaderPersonProxy, "1")
				r.Header.Set("Authorization", "Bearer "+tok)
				r.Body, r.ContentLength = io.NopCloser(strings.NewReader(sent)), int64(len(sent))
			})
			if served := resp.StatusCode == http.StatusOK; served != tc.served {
				t.Fatalf("answered %d %q", resp.StatusCode, body)
			}
			if !tc.served {
				s.onlyAuditLine(t)
				if n := up.count(); n != 0 {
					t.Errorf("the upstream saw %d calls", n)
				}
				return
			}
			if got := string(up.only(t).body); got != sent {
				t.Errorf("forwarded %q", got)
			}
		})
	}
}

// A real clone with the git config update writes, against a real git remote.
func TestPersonProxyRealClone(t *testing.T) {
	testutil.IsolateGit(t)
	var bundleToken string
	remote := testutil.NewHTTPRemote(t, map[string]string{"lib.go": "package lib\n"},
		func(_, pass string) bool { return bundleToken != "" && pass == bundleToken })
	base, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	s, _, token := proxySvc(t, admitPersons(t), func(_ *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: &remoteTransport{base: base}}
	})
	bundleToken = token
	id := s.personToken(testPersonAccount)
	proxy := s.http.URL + BitbucketProxyPrefix
	cfg := filepath.Join(t.TempDir(), "cfg")
	if err := os.WriteFile(cfg, fmt.Appendf(nil, "[http %q]\n\textraHeader = Authorization: Bearer %s\n\textraHeader = %s: %s\n\textraHeader = %s: 1\n",
		proxy, id, HeaderPersonIdentity, id, HeaderPersonProxy), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "clone")
	cmd := exec.Command("git", "clone", "--quiet", proxy+testBitbucketRepo+".git", dir)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+cfg)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("clone through the proxy: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "lib.go")); err != nil {
		t.Fatal(err)
	}
}

// personUnread is an Authenticator whose person check cannot be made.
type personUnread struct{ Verifier }

func (personUnread) VerifyPersonCaller(context.Context, string) (string, error) {
	return "", ErrUnavailable
}

func TestPersonProxyFetchWithoutPersonCheckIsUnavailable(t *testing.T) {
	s, up, _ := proxySvc(t, admitPersons(t), func(_ *svc, cfg *Config) { cfg.Auth = personUnread{cfg.Auth} })
	resp, body := s.personProxyCall(t, http.MethodPost, proxyGitPath("git-upload-pack"), s.personToken(testPersonAccount))
	if resp.StatusCode < 500 || up.count() != 0 {
		t.Fatalf("answered %d %q, upstream calls %d", resp.StatusCode, body, up.count())
	}
	if got := auditField(s.onlyAuditLine(t), "purpose"); got != PurposeBitbucketFetch {
		t.Errorf("purpose %q", got)
	}
}
