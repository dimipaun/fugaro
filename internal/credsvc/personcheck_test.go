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
	"reflect"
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
	// lists is what the workspace listing answers each bearer value; listStatus,
	// when set, is its refusal, echoing the bearer; endless pages forever.
	lists      map[string][]bbListed
	listStatus int
	endless    bool
}

// bbListed is one repository of the fake workspace listing.
type bbListed struct{ slug, key, uuid string }

func (f *checkFake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	host := r.Header.Get("X-Test-Host")
	f.seen = append(f.seen, r.Method+" "+host+r.URL.Path)
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	userStatus, perms, minted := f.userStatus, f.perms, f.mintedToken
	lists, listStatus, endless := f.lists, f.listStatus, f.endless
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
	case host == "api.bitbucket.org" && r.URL.Path == "/2.0/repositories/"+testWorkspace:
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if listStatus != 0 {
			js(listStatus, map[string]any{"error": map[string]any{"message": "refused " + bearer}})
			return
		}
		var values []map[string]any
		for _, l := range lists[bearer] {
			// "ws:slug" is a repository Bitbucket names under another workspace.
			slug, full := l.slug, testWorkspace+"/"+l.slug
			if ws, rest, ok := strings.Cut(l.slug, ":"); ok {
				slug, full = rest, ws+"/"+rest
			}
			values = append(values, map[string]any{"slug": slug, "full_name": full,
				"project": map[string]any{"key": l.key, "uuid": l.uuid}})
		}
		page := map[string]any{"values": values}
		if endless {
			page["next"] = "https://api.bitbucket.org/2.0/repositories/" + testWorkspace + "?page=n"
		}
		js(200, page)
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
	doc := `{"version": 16, "budget": ` + testBudgetDoc + `,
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
		cfg.Policy = &fakePolicy{shared: decodeTestPolicy(t, `{"version":16,"budget":`+testBudgetDoc+`,"allow_repos":["github/acme/ghost"],"credentials":{"fallback":"auto"}}`), sharedFound: true}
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
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "bitbucket-repositories and git-accounts")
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

// The workspace listing (repos-add-bulk T3). The workspace holds four
// repositories in three projects; allow_repos admits app-* alone.
var bbWorkspaceRepos = []bbListed{
	{"app-one", "ONE", "{u1}"},
	{"app-two", "TWO", "{u2}"},
	{"secret-x", "TWO", "{u2}"},
	{"vault", "ARC", "{u3}"},
}

// bbListSvc is personCheckSvc with typed tokens: each entry of tokens is a
// token name and the project UUID it is scoped to, "" for a workspace token;
// an empty name is the legacy token, its coverage the second field.
// It answers the service, the fake, and each token's value by its key.
func bbListSvc(t *testing.T, allow string, tokens ...[2]string) (*svc, *checkFake, map[string]string) {
	t.Helper()
	values := map[string]string{}
	var entries []projectpolicy.BitbucketTokenNode
	var bundle []byte
	s, f, _ := personCheckSvc(t, func(s *svc, cfg *Config) {
		bundle = mintBundleDoc(t)
		legacy := ""
		for _, tok := range tokens {
			if tok[0] == "" {
				values[config.BitbucketSecret] = fakeCred(t, "legacy")
				bundle = append(bundle, []byte(config.BitbucketSecret+": "+values[config.BitbucketSecret]+"\n")...)
				legacy = `, "bitbucket_token": {"allow_repos": ["` + tok[1] + `"], "proxy": true}`
				continue
			}
			key := config.BitbucketTokenKey(tok[0])
			values[key] = fakeCred(t, tok[0])
			bundle = append(bundle, []byte(key+": "+values[key]+"\n")...)
			e := projectpolicy.BitbucketTokenNode{Name: key, Type: "workspace", Coverage: []string{"bitbucket/" + testWorkspace + "/*"}}
			if tok[1] != "" {
				e.Type, e.ProjectUUID = "project", tok[1]
			}
			entries = append(entries, e)
		}
		raw, err := json.Marshal(projectpolicy.BitbucketTokens{Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		doc := `{"version": 16, "budget": ` + testBudgetDoc + `,
			"allow_repos": ["` + allow + `"],
			"credentials": {"fallback": "auto"},
			"bitbucket_tokens": ` + string(raw) + legacy + `}`
		pol := &fakePolicy{shared: decodeTestPolicy(t, doc), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
		s.src.docs = [][]byte{bundle}
	})
	return s, f, values
}

func bbListReq(ws string) creds.PersonCheckRequest {
	return creds.PersonCheckRequest{Check: creds.PersonCheckBitbucketRepos, Workspace: ws}
}

var bbAdmitApps = "bitbucket/" + testWorkspace + "/app-*"

// bbWantProjects is the answer for bbWorkspaceRepos under bbAdmitApps.
func bbWantProjects() []creds.PersonCheckBitbucketProject {
	return []creds.PersonCheckBitbucketProject{
		{Key: "ARC", UUID: "{u3}"},
		{Key: "ONE", UUID: "{u1}", Repositories: []string{"bitbucket/" + testWorkspace + "/app-one"}},
		{Key: "TWO", UUID: "{u2}", Repositories: []string{"bitbucket/" + testWorkspace + "/app-two"}},
	}
}

func TestPersonCheckListsABitbucketWorkspace(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	key := config.BitbucketTokenKey("ws")
	f.lists = map[string][]bbListed{values[key]: bbWorkspaceRepos}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	ans := checkAnswer(t, resp, body)
	if !reflect.DeepEqual(ans.BitbucketProjects, bbWantProjects()) || ans.NotAdmitted != 2 {
		t.Errorf("the answer = %+v, %d not admitted", ans.BitbucketProjects, ans.NotAdmitted)
	}
	if ans.Repositories != nil || ans.Tokens != nil || ans.Installation != nil {
		t.Errorf("the listing set another check's field: %+v", ans)
	}
	calls := f.calls()
	if len(calls) != 1 || calls[0] != "GET api.bitbucket.org/2.0/repositories/"+testWorkspace || f.auths[0] != "Bearer "+values[key] {
		t.Errorf("the service asked Bitbucket %v", calls)
	}
	line := s.onlyAuditLine(t)
	for k, want := range map[string]string{
		"caller": testPersonAccount, "purpose": PurposePersonCheck, "status": StatusOK,
		"credential": key, "repository": testWorkspace,
	} {
		if got := auditField(line, k); got != want {
			t.Errorf("the line's %s = %q, want %q", k, got, want)
		}
	}
}

// The legacy token lists a workspace its node block covers whole.
func TestPersonCheckBitbucketListUsesTheLegacyToken(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"", "bitbucket/" + testWorkspace + "/*"})
	f.lists = map[string][]bbListed{values[config.BitbucketSecret]: bbWorkspaceRepos}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	if ans := checkAnswer(t, resp, body); !reflect.DeepEqual(ans.BitbucketProjects, bbWantProjects()) {
		t.Errorf("the answer = %+v", ans.BitbucketProjects)
	}
	if got := auditField(s.onlyAuditLine(t), "credential"); got != config.BitbucketSecret {
		t.Errorf("the line's credential = %q", got)
	}
	// A legacy token that covers one repository does not list the workspace.
	s2, f2, _ := bbListSvc(t, bbAdmitApps, [2]string{"", "bitbucket/" + testWorkspace + "/app-one"})
	resp, body = s2.personCheckCall(t, bbListReq(testWorkspace), s2.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "fugaro creds set")
	if n := len(f2.calls()); n != 0 {
		t.Errorf("Bitbucket was asked %d times", n)
	}
}

func TestPersonCheckBitbucketListReturnsOnlyAdmitted(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	ans := checkAnswer(t, resp, body)
	for _, hidden := range []string{"secret-x", "vault"} {
		if strings.Contains(string(body), hidden) {
			t.Errorf("the answer names %s, which allow_repos does not admit", hidden)
		}
	}
	var arc bool
	for _, p := range ans.BitbucketProjects {
		arc = arc || (p.Key == "ARC" && p.UUID == "{u3}" && len(p.Repositories) == 0)
	}
	if !arc || ans.NotAdmitted != 2 {
		t.Errorf("a project with nothing admitted is not answered with its key and UUID: %+v", ans)
	}
}

func TestPersonCheckBitbucketListRefusesAnUnnamedWorkspace(t *testing.T) {
	s, f, values := bbListSvc(t, "bitbucket/other-ws/*", [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "allow_repos")
	if n := len(f.calls()); n != 0 {
		t.Errorf("Bitbucket was asked %d times for a workspace no entry names", n)
	}
	if got := auditField(s.onlyAuditLine(t), "status"); got != ErrorRequestRefused {
		t.Errorf("the refusal's line status = %q", got)
	}
	// "*/ws/*" names it; with no token for it the refusal names the fix.
	s2, f2, _ := bbListSvc(t, "*/"+testWorkspace+"/*")
	resp, body = s2.personCheckCall(t, bbListReq(testWorkspace), s2.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "fugaro creds set")
	if n := len(f2.calls()); n != 0 {
		t.Errorf("Bitbucket was asked %d times with no token", n)
	}
	s2.onlyAuditLine(t)
}

func TestPersonCheckBitbucketListUnionsProjectTokens(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"p-one", "{u1}"}, [2]string{"p-two", "{u2}"}, [2]string{"p-arc", "{u3}"})
	one, two, arc := values[config.BitbucketTokenKey("p-one")], values[config.BitbucketTokenKey("p-two")], values[config.BitbucketTokenKey("p-arc")]
	f.lists = map[string][]bbListed{
		one: bbWorkspaceRepos[:1],
		two: bbWorkspaceRepos[1:3],
		arc: append([]bbListed{bbWorkspaceRepos[0]}, bbWorkspaceRepos[3]),
	}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	ans := checkAnswer(t, resp, body)
	if !reflect.DeepEqual(ans.BitbucketProjects, bbWantProjects()) || ans.NotAdmitted != 2 {
		t.Errorf("the union = %+v, %d not admitted", ans.BitbucketProjects, ans.NotAdmitted)
	}
	if got := strings.Join(f.auths, " "); !strings.Contains(got, one) || !strings.Contains(got, two) || !strings.Contains(got, arc) {
		t.Error("not every project token listed the workspace")
	}
	cred := auditField(s.onlyAuditLine(t), "credential")
	for _, name := range []string{"p-one", "p-two", "p-arc"} {
		if !strings.Contains(cred, config.BitbucketTokenKey(name)) {
			t.Errorf("the line's credential %q does not name %s", cred, name)
		}
	}
	// One token Bitbucket refuses fails the whole listing: no partial answer.
	f.mu.Lock()
	f.listStatus = http.StatusForbidden
	f.mu.Unlock()
	resp, body = s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "403")
}

func TestPersonCheckBitbucketListNeverCarriesTheToken(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	value := values[config.BitbucketTokenKey("ws")]
	f.lists = map[string][]bbListed{value: bbWorkspaceRepos}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the check answered %d: %s", resp.StatusCode, body)
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var ans creds.PersonCheckAnswer
	if err := dec.Decode(&ans); err != nil {
		t.Errorf("the answer carries a field the wire does not have: %v", err)
	}
	// A refusal whose body echoes the token leaves it behind.
	f.mu.Lock()
	f.listStatus = http.StatusUnauthorized
	f.mu.Unlock()
	resp2, body2 := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	proxyRefused(t, resp2, body2, StatusUnavailable, ErrorStateUnavailable, "401")
	for where, text := range map[string]string{"answer": string(body), "refusal": string(body2), "audit": s.audit.String(), "log": s.logs.String()} {
		if strings.Contains(text, value) {
			t.Errorf("the token's value is in the %s", where)
		}
	}
}

func TestPersonCheckBitbucketListRefusesPastThePageCap(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	f.endless = true
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "not truncated")
	if strings.Contains(string(body), "app-one") {
		t.Error("a listing past the cap was answered in part")
	}
}

func TestPersonCheckBitbucketListHasItsOwnRate(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	tok := s.personToken(testPersonAccount)
	// The token probes spend their own six and leave the listing's alone.
	for i := 0; i < personCheckProbesPerHour; i++ {
		resp, body := s.personCheckCall(t, creds.PersonCheckRequest{Check: creds.PersonCheckTokens}, tok)
		checkAnswer(t, resp, body)
	}
	for i := 0; i < personCheckProbesPerHour; i++ {
		resp, body := s.personCheckCall(t, bbListReq(testWorkspace), tok)
		checkAnswer(t, resp, body)
	}
	before := len(f.calls())
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), tok)
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "6 times an hour")
	if n := len(f.calls()); n != before {
		t.Errorf("a limited listing still made %d calls", n-before)
	}
	lines := s.auditLines(t)
	if got := auditField(lines[len(lines)-1], "status"); got != ErrorStateUnavailable {
		t.Errorf("the limited listing's line status = %q", got)
	}
}

// A refusal before a token is chosen spends none of the listing's six.
func TestPersonCheckBitbucketListRefusalsSpendNoRate(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps+`", "bitbucket/other-ws/*`, [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	tok := s.personToken(testPersonAccount)
	for i := 0; i <= personCheckProbesPerHour; i++ {
		resp, body := s.personCheckCall(t, bbListReq("unnamed-ws"), tok)
		proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "allow_repos")
		resp, body = s.personCheckCall(t, bbListReq("other-ws"), tok)
		proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "fugaro creds set")
	}
	for i := 0; i < personCheckProbesPerHour; i++ {
		resp, body := s.personCheckCall(t, bbListReq(testWorkspace), tok)
		checkAnswer(t, resp, body)
	}
}

// A repository token never lists a workspace, whatever coverage its record
// states.
func TestPersonCheckBitbucketListIgnoresARepositoryToken(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	s.policy.shared.BitbucketTokens.Entries[0].Type = "repo"
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "fugaro creds set")
	if n := len(f.calls()); n != 0 {
		t.Errorf("a repository token listed the workspace (%d calls)", n)
	}
}

func TestPersonCheckBitbucketListRefusesOtherCallerClasses(t *testing.T) {
	s, f, values := bbListSvc(t, bbAdmitApps, [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	for name, tok := range map[string]string{
		"a run's job":           s.jobToken(),
		"a build":               s.buildToken(),
		"an orchestrator":       s.personToken(testOrchestratorAccount),
		"a coordinator":         s.personToken(testCoordinatorAccount),
		"a verifier":            s.personToken(testVerifierSA),
		"a review job":          s.reviewJobToken(),
		"an orchestrator's own": s.orchestratorToken(),
	} {
		resp, body := s.personCheckCall(t, bbListReq(testWorkspace), tok)
		if resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d, want %d: %s", name, resp.StatusCode, StatusUnverified, body)
		}
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount), func(r *http.Request) { r.Header.Set(h, "x") })
		proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
	}
	if n := len(f.calls()); n != 0 {
		t.Errorf("a caller of another class reached Bitbucket %d times", n)
	}
	// A workspace service does not serve the route (R10).
	ws := wsService(t, newWS2Scope(t, nil))
	raw, err := json.Marshal(bbListReq(testWorkspace))
	if err != nil {
		t.Fatal(err)
	}
	resp, body := ws.callPerson(t, PersonCheckPath, string(raw), ws.personToken(testPersonAccount))
	if resp.StatusCode != StatusUnverified {
		t.Errorf("a workspace service answered the listing %d: %s", resp.StatusCode, body)
	}
}

func TestPersonCheckBitbucketListRefusesANonSlugWorkspace(t *testing.T) {
	s, f, values := bbListSvc(t, "*", [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	tok := s.personToken(testPersonAccount)
	for _, req := range []creds.PersonCheckRequest{
		bbListReq(""), bbListReq(testWorkspace + "/app-one"), bbListReq(".."), bbListReq("a b"),
		bbListReq("ws?x=1"), bbListReq("%2e%2e"),
		{Check: creds.PersonCheckBitbucketRepos, Workspace: testWorkspace, Repository: testWorkspace + "/app-one"},
		{Check: creds.PersonCheckBitbucketRepos, Workspace: testWorkspace, AppID: testAppID},
		{Check: creds.PersonCheckTokens, Workspace: testWorkspace},
		{Check: creds.PersonCheckApp, AppID: testAppID, Workspace: testWorkspace},
	} {
		resp, body := s.personCheckCall(t, req, tok)
		proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "")
	}
	if n := len(f.calls()); n != 0 {
		t.Errorf("Bitbucket or GitHub was asked %d times for a malformed listing", n)
	}
}

// A token whose coverage names another workspace (or only part of this one)
// is never used to list this one, whatever its type or the spelling.
func TestPersonCheckBitbucketListIgnoresATokenOfAnotherWorkspace(t *testing.T) {
	for name, tc := range map[string]struct{ project, coverage string }{
		"workspace token":  {"", "bitbucket/other-ws/*"},
		"project token":    {"{u1}", "bitbucket/other-ws/*"},
		"other case":       {"", "bitbucket/" + strings.ToUpper(testWorkspace) + "/*"},
		"prefix workspace": {"", "bitbucket/workspace-/*"},
		"part of it":       {"", "bitbucket/" + testWorkspace + "/app-*"},
		"part, project":    {"{u1}", "bitbucket/" + testWorkspace + "/app-*"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f, values := bbListSvc(t, "bitbucket/*/*", [2]string{"tok", tc.project})
			f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("tok")]: bbWorkspaceRepos}
			s.policy.shared.BitbucketTokens.Entries[0].Coverage = []string{tc.coverage}
			resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
			proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "fugaro creds set")
			if n := len(f.calls()); n != 0 {
				t.Errorf("a token covering %q listed the workspace (%d calls)", tc.coverage, n)
			}
		})
	}
}

// Of two tokens, only the one that covers the workspace lists it.
func TestPersonCheckBitbucketListUsesOnlyTheTokenOfTheWorkspace(t *testing.T) {
	s, f, values := bbListSvc(t, "bitbucket/*/*", [2]string{"other", ""}, [2]string{"mine", ""})
	other, mine := values[config.BitbucketTokenKey("other")], values[config.BitbucketTokenKey("mine")]
	f.lists = map[string][]bbListed{other: nil, mine: bbWorkspaceRepos}
	s.policy.shared.BitbucketTokens.Entries[0].Coverage = []string{"bitbucket/other-ws/*"}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	checkAnswer(t, resp, body)
	if len(f.auths) != 1 || f.auths[0] != "Bearer "+mine {
		t.Errorf("the listing used %v, want only the token of the workspace", f.auths)
	}
	if got := auditField(s.onlyAuditLine(t), "credential"); got != config.BitbucketTokenKey("mine") {
		t.Errorf("the line's credential = %q", got)
	}
}

// A repository Bitbucket lists under another workspace is never answered.
func TestPersonCheckBitbucketListDropsAForeignRepository(t *testing.T) {
	s, f, values := bbListSvc(t, "bitbucket/*/app-*", [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: {
		{"app-one", "ONE", "{u1}"}, {"other-ws:app-evil", "ONE", "{u1}"},
		{testWorkspace + "b:app-evil", "ONE", "{u1}"}, {"x" + testWorkspace + ":app-evil2", "ONE", "{u1}"},
	}}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	ans := checkAnswer(t, resp, body)
	want := []creds.PersonCheckBitbucketProject{{Key: "ONE", UUID: "{u1}", Repositories: []string{"bitbucket/" + testWorkspace + "/app-one"}}}
	if !reflect.DeepEqual(ans.BitbucketProjects, want) || ans.NotAdmitted != 3 {
		t.Errorf("the answer = %+v, %d not admitted", ans.BitbucketProjects, ans.NotAdmitted)
	}
}

// A project token of another workspace after one of this workspace's is not used.
func TestPersonCheckBitbucketListSkipsAProjectTokenOfAnotherWorkspace(t *testing.T) {
	s, f, values := bbListSvc(t, "bitbucket/*/*", [2]string{"m1", "{u1}"}, [2]string{"m2", "{u2}"}, [2]string{"other", "{u3}"})
	m1, m2, other := values[config.BitbucketTokenKey("m1")], values[config.BitbucketTokenKey("m2")], values[config.BitbucketTokenKey("other")]
	f.lists = map[string][]bbListed{m1: bbWorkspaceRepos[:1], m2: bbWorkspaceRepos[1:3], other: bbWorkspaceRepos[3:]}
	s.policy.shared.BitbucketTokens.Entries[2].Coverage = []string{"bitbucket/other-ws/*"}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	checkAnswer(t, resp, body)
	if len(f.auths) != 2 || strings.Contains(strings.Join(f.auths, " "), other) {
		t.Errorf("the listing used %v, want only the two tokens of the workspace", f.auths)
	}
}
