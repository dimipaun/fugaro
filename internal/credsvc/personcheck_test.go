package credsvc

// The person check route (G3, D3902): the App's installations and permissions
// and Bitbucket's verdict on each bundle token, answered by the service. One
// fake serves both hosts. Credentials are built at run time (fakeCred).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type checkFake struct {
	srv *httptest.Server
	mu  sync.Mutex
	// seen is "METHOD host/path" for every call, and auths the Authorization of each.
	seen  []string
	auths []string
	// userStatus is what Bitbucket's /user answers.
	userStatus int
	// perms is what the installation grants.
	perms map[string]string
	// mintedToken is the installation token the mint answers with.
	mintedToken string
}

func (f *checkFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	host := r.Header.Get("X-Test-Host")
	f.seen = append(f.seen, r.Method+" "+host+r.URL.Path)
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	userStatus, perms, minted := f.userStatus, f.perms, f.mintedToken
	f.mu.Unlock()
	js := func(status int, v any) {
		raw, _ := json.Marshal(v)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(raw)
	}
	switch {
	case host == "api.github.com" && r.URL.Path == "/app/installations":
		js(200, []map[string]any{{"id": 11}})
	case host == "api.github.com" && r.URL.Path == "/app/installations/11/access_tokens":
		js(201, map[string]any{"token": minted, "expires_at": "2099-01-01T00:00:00Z"})
	case host == "api.github.com" && r.URL.Path == "/installation/repositories":
		js(200, map[string]any{"repositories": []map[string]any{{"full_name": "Acme/Aurora"}}})
	case host == "api.github.com" && strings.HasSuffix(r.URL.Path, "/installation"):
		if strings.Contains(r.URL.Path, "/ghost/") {
			js(404, map[string]any{})
			return
		}
		js(200, map[string]any{"id": 11, "permissions": perms})
	case host == "api.bitbucket.org" && r.URL.Path == "/2.0/user":
		js(userStatus, map[string]any{})
	case host == "api.bitbucket.org" && strings.HasSuffix(r.URL.Path, "/pullrequests"):
		js(200, map[string]any{"values": []any{}})
	case host == "api.bitbucket.org" && strings.HasPrefix(r.URL.Path, "/2.0/repositories/"):
		js(200, map[string]any{})
	default:
		js(404, map[string]any{})
	}
}

func (f *checkFake) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

type checkTransport struct{ srv *httptest.Server }

func (c checkTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	base, err := url.Parse(c.srv.URL)
	if err != nil {
		return nil, err
	}
	n := r.Clone(r.Context())
	n.Header.Set("X-Test-Host", r.URL.Host)
	n.URL.Scheme, n.URL.Host, n.Host = base.Scheme, base.Host, base.Host
	return http.DefaultTransport.RoundTrip(n)
}

const checkBBRepo = testWorkspace + "/repo-a"

// personCheckSvc is the installation with a person admitted, the App key and a
// legacy Bitbucket token in the bundle, and both repositories in the inventory.
func personCheckSvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *checkFake, string) {
	t.Helper()
	f := &checkFake{userStatus: 403, mintedToken: fakeCred(t, "installation-token"),
		perms: map[string]string{"contents": "write", "pull_requests": "write", "issues": "read", "metadata": "read", "workflows": "write"}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	bb := fakeCred(t, "bitbucket")
	gh, err := projectpolicy.Canonical(gitprov.KindGitHub, testRepoPath)
	if err != nil {
		t.Fatal(err)
	}
	bbc := testCanonical(t, checkBBRepo)
	doc := `{"version": 9, "budget": ` + testBudgetDoc + `,
		"allow_repos": ["` + gh + `", "` + bbc + `"],
		"accounts": {"default": {"allow_repos": ["` + gh + `"]}},
		"credentials": {"fallback": "auto"},
		"bitbucket_token": {"allow_repos": ["` + bbc + `"], "proxy": true}}`
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth, s.auth = a, a
		cfg.Client = &http.Client{Transport: checkTransport{srv: f.srv}}
		pol := &fakePolicy{shared: decodeTestPolicy(t, doc), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
		s.src.docs = [][]byte{append(mintBundleDoc(t), []byte(config.BitbucketSecret+": "+bb+"\n")...)}
		for _, m := range mutate {
			m(s, cfg)
		}
	})
	return s, f, bb
}

func (s *svc) personCheckCall(t *testing.T, req creds.PersonCheckRequest, tok string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return s.callPerson(t, PersonCheckPath, string(body), tok, mutate...)
}

func checkAnswer(t *testing.T, resp *http.Response, body []byte) creds.PersonCheckAnswer {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the check answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.PersonCheckAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("the answer is not a check's: %v", err)
	}
	return ans
}

func appCheckReq(repo string) creds.PersonCheckRequest {
	return creds.PersonCheckRequest{Check: creds.PersonCheckApp, AppID: testAppID, Repository: repo}
}

func TestPersonCheckListsInstallations(t *testing.T) {
	s, _, _ := personCheckSvc(t)
	resp, body := s.personCheckCall(t, appCheckReq(""), s.personToken(testPersonAccount))
	ans := checkAnswer(t, resp, body)
	if len(ans.Repositories) != 1 || ans.Repositories[0] != "acme/aurora" || ans.Installation != nil || ans.Tokens != nil {
		t.Errorf("the answer = %+v", ans)
	}
}

func TestPersonCheckReportsAppPermissions(t *testing.T) {
	s, f, _ := personCheckSvc(t)
	resp, body := s.personCheckCall(t, appCheckReq(testRepoPath), s.personToken(testPersonAccount))
	in := checkAnswer(t, resp, body).Installation
	if in == nil || !in.Installed || in.InstallationID != 11 {
		t.Fatalf("the installation = %+v", in)
	}
	if len(in.Missing) != 1 || in.Missing[0] != "Issues: Write" || !strings.Contains(in.Fix, "Issues") {
		t.Errorf("missing = %v, fix = %q", in.Missing, in.Fix)
	}
	if len(in.Forbidden) != 1 || in.Forbidden[0] != "Workflows: Write" {
		t.Errorf("forbidden = %v", in.Forbidden)
	}
	if got := f.calls(); len(got) != 1 || got[0] != "GET api.github.com/repos/acme/aurora/installation" {
		t.Errorf("the service asked GitHub %v", got)
	}
	if auth := f.auths[0]; !strings.HasPrefix(auth, "Bearer ") || strings.Count(auth, ".") != 2 {
		t.Error("the installation was not read with an App JWT signed in the service")
	}

	// A repository outside the inventory is refused and GitHub is not asked.
	s2, f2, _ := personCheckSvc(t)
	resp, body = s2.personCheckCall(t, appCheckReq("acme/other"), s2.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "inventory")
	if n := len(f2.calls()); n != 0 {
		t.Errorf("GitHub was asked %d times for a repository outside the inventory", n)
	}
	// An App that is not installed is an answer.
	s3, _, _ := personCheckSvc(t, func(_ *svc, cfg *Config) {
		cfg.Policy = &fakePolicy{shared: decodeTestPolicy(t, `{"version":9,"budget":`+testBudgetDoc+`,"allow_repos":["github/acme/ghost"],"credentials":{"fallback":"auto"}}`), sharedFound: true}
	})
	resp, body = s3.personCheckCall(t, appCheckReq("acme/ghost"), s3.personToken(testPersonAccount))
	if in := checkAnswer(t, resp, body).Installation; in == nil || in.Installed || !strings.Contains(in.Problem, "not installed") {
		t.Errorf("the installation = %+v", in)
	}
}

func TestPersonCheckProbesBitbucketTokens(t *testing.T) {
	s, f, bb := personCheckSvc(t)
	resp, body := s.personCheckCall(t, creds.PersonCheckRequest{Check: creds.PersonCheckTokens}, s.personToken(testPersonAccount))
	toks := checkAnswer(t, resp, body).Tokens
	if len(toks) != 1 || toks[0].Name != config.BitbucketSecret || !toks[0].Accepted ||
		len(toks[0].Covers) != 1 || len(toks[0].ReadScopes) == 0 {
		t.Fatalf("the tokens = %+v", toks)
	}
	for i, c := range f.calls() {
		if !strings.Contains(c, "api.bitbucket.org") || f.auths[i] != "Bearer "+bb {
			t.Errorf("call %d = %s", i, c)
		}
	}
	// Bitbucket refusing the token is a verdict, not an error.
	f.mu.Lock()
	f.userStatus = 401
	f.mu.Unlock()
	resp, body = s.personCheckCall(t, creds.PersonCheckRequest{Check: creds.PersonCheckTokens}, s.personToken(testPersonAccount))
	if toks := checkAnswer(t, resp, body).Tokens; len(toks) != 1 || toks[0].Accepted || toks[0].Message == "" {
		t.Errorf("a refused token = %+v", toks)
	}
}

func TestPersonCheckReturnsNoValue(t *testing.T) {
	s, f, bb := personCheckSvc(t)
	secrets := []string{bb, f.mintedToken, "BEGIN", "PRIVATE KEY"}
	for _, req := range []creds.PersonCheckRequest{appCheckReq(""), appCheckReq(testRepoPath), {Check: creds.PersonCheckTokens}} {
		resp, body := s.personCheckCall(t, req, s.personToken(testPersonAccount))
		checkAnswer(t, resp, body)
		for _, v := range secrets {
			if strings.Contains(string(body), v) {
				t.Errorf("the %s answer carries a value", req.Check)
			}
		}
	}
	for _, v := range secrets {
		if strings.Contains(s.audit.String(), v) {
			t.Error("a value reached an audit line")
		}
	}
}

func TestPersonCheckAudited(t *testing.T) {
	s, _, _ := personCheckSvc(t)
	resp, body := s.personCheckCall(t, appCheckReq(testRepoPath), s.personToken(testPersonAccount))
	checkAnswer(t, resp, body)
	line := s.onlyAuditLine(t)
	for k, want := range map[string]string{
		"caller": testPersonAccount, "purpose": PurposePersonCheck, "status": StatusOK,
		"credential": config.GitHubAppKeySecret, "run": "", "job": "",
	} {
		if got := auditField(line, k); got != want {
			t.Errorf("the line's %s = %q, want %q", k, got, want)
		}
	}
	if auditField(line, "repository") == "" {
		t.Error("the line names no repository")
	}

	// A refusal writes one line too.
	s2, _, _ := personCheckSvc(t)
	resp, body = s2.personCheckCall(t, creds.PersonCheckRequest{Check: "other"}, s2.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "no check")
	if got := auditField(s2.onlyAuditLine(t), "status"); got != ErrorRequestRefused {
		t.Errorf("the refusal's line status = %q", got)
	}

	// A check that cannot be audited is not answered.
	s3, _, _ := personCheckSvc(t, func(_ *svc, cfg *Config) {
		cfg.AuditLog = &recordHandler{err: errors.New("the log is not recording")}
	})
	resp, body = s3.personCheckCall(t, appCheckReq(""), s3.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "audited")
	if strings.Contains(string(body), "acme/aurora") {
		t.Error("an unaudited check was answered")
	}
}

func TestPersonCheckProbeRateLimited(t *testing.T) {
	s, f, _ := personCheckSvc(t)
	tok := s.personToken(testPersonAccount)
	req := creds.PersonCheckRequest{Check: creds.PersonCheckTokens}
	for i := 0; i < personCheckProbesPerHour; i++ {
		resp, body := s.personCheckCall(t, req, tok)
		checkAnswer(t, resp, body)
	}
	before := len(f.calls())
	resp, body := s.personCheckCall(t, req, tok)
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, fmt.Sprintf("%d times an hour", personCheckProbesPerHour))
	if n := len(f.calls()); n != before {
		t.Errorf("a limited probe still made %d calls", n-before)
	}
	lines := s.auditLines(t)
	if len(lines) != personCheckProbesPerHour+1 || auditField(lines[len(lines)-1], "status") != ErrorStateUnavailable {
		t.Errorf("the lines = %d", len(lines))
	}
	// The App check is not held to it.
	resp, body = s.personCheckCall(t, appCheckReq(""), tok)
	checkAnswer(t, resp, body)
}

func TestPersonCheckCrossClass(t *testing.T) {
	s, f, _ := personCheckSvc(t)
	for name, tok := range map[string]string{
		"a run's job":     s.jobToken(),
		"a build":         s.buildToken(),
		"an orchestrator": s.personToken(testOrchestratorAccount),
		"a coordinator":   s.personToken(testCoordinatorAccount),
		"a verifier":      s.personToken(testVerifierSA),
		"a stranger":      s.personToken("stranger@example.invalid"),
	} {
		resp, body := s.personCheckCall(t, appCheckReq(""), tok)
		if resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d, want %d: %s", name, resp.StatusCode, StatusUnverified, body)
		}
	}
	if n := len(f.calls()); n != 0 || len(s.auditLines(t)) != 0 {
		t.Errorf("a caller of another class reached upstream %d times and wrote %d lines", n, len(s.auditLines(t)))
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		resp, body := s.personCheckCall(t, appCheckReq(""), s.personToken(testPersonAccount), func(r *http.Request) { r.Header.Set(h, "x") })
		proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
	}
	person := s.personToken(testPersonAccount)
	for _, path := range []string{MintPath, BuildTokenPath, MessagesPath} {
		resp, body := s.callPerson(t, path, `{}`, person)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("a person was served on %s: %s", path, body)
		}
		_, _ = io.Discard.Write(body)
	}
}
