package credsvc

// The person act route (G2, R8): a person's Bitbucket push made by the service
// with the bundle's token. The upstream is the fake of the proxy tests, with a
// scripted Bitbucket behind it. Credentials are built at run time (fakeCred).

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

const (
	personActRepo      = testBitbucketRepo
	personActStateRepo = testWorkspace + "/reports"
	personActHead      = "0123456789abcdef0123456789abcdef01234567"
	personActPRURL     = "https://bitbucket.org/workspace-a/repo-a/pull-requests/7"
)

// actBitbucket is the scripted Bitbucket: which branches exist and which carry
// an open pull request, and what it was asked.
type actBitbucket struct {
	mu       sync.Mutex
	branches map[string]bool
	openPR   map[string]bool
}

func (b *actBitbucket) answer(r *http.Request) proxyAnswer {
	b.mu.Lock()
	defer b.mu.Unlock()
	parts := strings.SplitN(r.URL.Path[strings.Index(r.URL.Path, "/repositories/")+len("/repositories/"):], "/", 3)
	rest := ""
	if len(parts) == 3 {
		rest = "/" + parts[2]
	}
	q := r.URL.Query().Get("q")
	js := func(status int, v string) proxyAnswer { return proxyAnswer{status: status, body: []byte(v)} }
	switch {
	case r.Method == http.MethodGet && rest == "":
		return js(200, `{"is_private":true,"mainbranch":{"name":"main"}}`)
	case r.Method == http.MethodGet && rest == "/refs/branches":
		if strings.Contains(q, `"main"`) {
			return js(200, `{"values":[{"name":"main","target":{"hash":"`+personActHead+`"}}]}`)
		}
		for name := range b.branches {
			if strings.Contains(q, `"`+name+`"`) {
				return js(200, `{"values":[{"name":"`+name+`","target":{"hash":"`+personActHead+`"}}]}`)
			}
		}
		return js(200, `{"values":[]}`)
	case r.Method == http.MethodGet && rest == "/pullrequests":
		for name := range b.openPR {
			if strings.Contains(q, `"`+name+`"`) {
				return js(200, `{"values":[{"id":7,"title":"t","links":{"html":{"href":"`+personActPRURL+`"}}}]}`)
			}
		}
		return js(200, `{"values":[]}`)
	case r.Method == http.MethodPost && rest == "/src":
		return js(201, ``)
	case r.Method == http.MethodPost && rest == "/pullrequests":
		return js(201, `{"id":7,"title":"t","links":{"html":{"href":"`+personActPRURL+`"}}}`)
	}
	return js(404, `{}`)
}

// srcPosts are the commits the service made, as the forms it sent.
func srcPosts(t *testing.T, up *proxyUpstream) []url.Values {
	t.Helper()
	var out []url.Values
	for _, c := range up.calls() {
		if c.method == http.MethodPost && strings.HasSuffix(c.path, "/src") {
			f, err := url.ParseQuery(string(c.body))
			if err != nil {
				t.Fatalf("a commit's form is not a form: %v", err)
			}
			out = append(out, f)
		}
	}
	return out
}

// personActSvc is the installation with a person admitted and a reports_commit
// published for a repository outside the inventory.
func personActSvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *proxyUpstream, *actBitbucket, string) {
	t.Helper()
	bb := &actBitbucket{branches: map[string]bool{}, openPR: map[string]bool{}}
	var up *proxyUpstream
	s, up, token := proxySvc(t, append([]func(*svc, *Config){func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
		doc := strings.Replace(proxyPolicyDoc(t), `"credentials":`,
			`"reports_commit": {"repo": "`+personActStateRepo+`", "dir": "docs/state"}, "credentials":`, 1)
		pol := &fakePolicy{shared: decodeTestPolicy(t, doc), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
	}}, mutate...)...)
	up.mu.Lock()
	up.answer = bb.answer
	up.mu.Unlock()
	return s, up, bb, token
}

func (s *svc) personActCall(t *testing.T, req creds.PersonActRequest, tok string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return s.callPerson(t, PersonActPath, string(body), tok, mutate...)
}

func starterReq() creds.PersonActRequest {
	return creds.PersonActRequest{Act: creds.PersonActStarter, Repository: personActRepo, Content: []byte("name: x\n"),
		Subject: "Add the starter fugaro.yaml", Body: "opened by a test"}
}

func stateReq(stamp string) creds.PersonActRequest {
	return creds.PersonActRequest{Act: creds.PersonActState, Repository: personActStateRepo, Stamp: stamp, File: "members/p.json",
		Content: []byte("{}"), Subject: "state: p"}
}

func personActAnswer(t *testing.T, resp *http.Response, body []byte) creds.PersonActAnswer {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the act answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.PersonActAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("the answer is not an act's: %v", err)
	}
	return ans
}

func checkActLine(t *testing.T, s *svc, repoSlug, status string) {
	t.Helper()
	line := s.onlyAuditLine(t)
	for k, want := range map[string]string{
		"caller": testPersonAccount, "purpose": PurposePersonAct, "status": status,
		"repository": repoSlug, "credential": config.BitbucketSecret, "run": "", "job": "",
	} {
		if got := auditField(line, k); got != want {
			t.Errorf("the audit line's %s = %q, want %q", k, got, want)
		}
	}
}

func TestPersonActOpensStarterPullRequest(t *testing.T) {
	s, up, _, token := personActSvc(t)
	resp, body := s.personActCall(t, starterReq(), s.personToken(testPersonAccount))
	ans := personActAnswer(t, resp, body)
	if ans.URL != personActPRURL || ans.Number != 7 || ans.Branch != "fugaro/starter-fugaro-yaml" || !ans.Pushed {
		t.Errorf("the answer = %+v", ans)
	}
	posts := srcPosts(t, up)
	if len(posts) != 1 {
		t.Fatalf("the service made %d commits, want one", len(posts))
	}
	f := posts[0]
	if f.Get("branch") != "fugaro/starter-fugaro-yaml" || f.Get("parents") != personActHead || f.Get("fugaro.yaml") != "name: x\n" {
		t.Errorf("the commit form = %v", f)
	}
	var pr map[string]any
	for _, c := range up.calls() {
		if c.method == http.MethodPost && strings.HasSuffix(c.path, "/pullrequests") {
			_ = json.Unmarshal(c.body, &pr)
		}
		if c.auth != "Bearer "+token {
			t.Errorf("%s %s was not made with the bundle's token", c.method, c.path)
		}
		for k := range c.header {
			if strings.HasPrefix(k, "X-Fugaro-") {
				t.Errorf("the upstream saw the contract's own header %s", k)
			}
		}
	}
	if pr["source"].(map[string]any)["branch"].(map[string]any)["name"] != "fugaro/starter-fugaro-yaml" ||
		pr["destination"].(map[string]any)["branch"].(map[string]any)["name"] != "main" {
		t.Errorf("the pull request = %v", pr)
	}
	checkActLine(t, s, s.slug, StatusOK)
	if strings.Contains(s.audit.String(), token) || strings.Contains(string(body), token) {
		t.Error("the token reached an answer or a line")
	}
}

func TestPersonActStateSaveUnderReportsCommit(t *testing.T) {
	s, up, _, _ := personActSvc(t)
	resp, body := s.personActCall(t, stateReq("20261210-120000-ws-p-abcd1234"), s.personToken(testPersonAccount))
	ans := personActAnswer(t, resp, body)
	if ans.Branch != "fugaro/state-20261210-120000-ws-p-abcd1234" || !ans.Pushed {
		t.Errorf("the answer = %+v", ans)
	}
	posts := srcPosts(t, up)
	if len(posts) != 1 {
		t.Fatalf("the service made %d commits, want one", len(posts))
	}
	if posts[0].Get("docs/state/members/p.json") != "{}" || posts[0].Get("branch") != ans.Branch {
		t.Errorf("the commit form = %v", posts[0])
	}
	for _, c := range up.calls() {
		if !strings.Contains(c.path, "/repositories/workspace-a/reports") {
			t.Errorf("%s %s reached a repository other than the published one", c.method, c.path)
		}
	}
	checkActLine(t, s, bitbucketSlug(t, personActStateRepo), StatusOK)
}

func TestPersonActRefusesOtherStateRepo(t *testing.T) {
	s, up, _, _ := personActSvc(t)
	req := stateReq("x1")
	req.Repository = personActRepo
	resp, body := s.personActCall(t, req, s.personToken(testPersonAccount))
	e := proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "reports_commit")
	if !strings.Contains(e.Message, "fugaro project policy publish") {
		t.Errorf("the refusal %q does not name the fix", e.Message)
	}
	if n := up.count(); n != 0 {
		t.Errorf("the upstream saw %d calls, want none", n)
	}
	checkActLine(t, s, s.slug, ErrorRequestRefused)

	s2, up2, _, _ := personActSvc(t)
	req = starterReq()
	req.Repository = personActStateRepo
	resp, body = s2.personActCall(t, req, s2.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "inventory")
	if n := up2.count(); n != 0 {
		t.Errorf("a starter outside the inventory reached the upstream %d times", n)
	}
}

func TestPersonActRefusesNonOperator(t *testing.T) {
	s, up, _, _ := personActSvc(t)
	resp, body := s.personActCall(t, starterReq(), s.personToken("stranger@example.invalid"))
	if resp.StatusCode != StatusUnverified {
		t.Fatalf("a stranger was answered %d: %s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), "GitHub") {
		t.Errorf("the refusal %q names another route's act", body)
	}
	if n := up.count(); n != 0 || len(s.auditLines(t)) != 0 {
		t.Errorf("a stranger reached the upstream %d times and wrote %d lines", n, len(s.auditLines(t)))
	}
}

func TestPersonActAdmitsGcloudAudience(t *testing.T) {
	s, _, _, _ := personActSvc(t)
	for _, aud := range []string{GcloudAudience, ADCAudience} {
		resp, body := s.personActCall(t, stateReq("a-"+strings.ToLower(aud[:3])), s.personToken(testPersonAccount, audienceClaim(aud)))
		personActAnswer(t, resp, body)
	}
}

func TestPersonActRefusesRunIdentity(t *testing.T) {
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		t.Run(h, func(t *testing.T) {
			s, up, _, _ := personActSvc(t)
			resp, body := s.personActCall(t, starterReq(), s.personToken(testPersonAccount),
				func(r *http.Request) { r.Header.Set(h, "x") })
			proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls", n)
			}
			if got := auditField(s.onlyAuditLine(t), "caller"); got != testPersonAccount {
				t.Errorf("the line's caller = %q", got)
			}
		})
	}
}

func TestPersonActRefusesRunBranch(t *testing.T) {
	for name, raw := range map[string]string{
		"a named branch":       `{"act":"starter","repository":"` + personActRepo + `","branch":"fugaro/20261210-120000-ab12","content":"eA==","subject":"s"}`,
		"a path stamp":         `{"act":"state","repository":"` + personActStateRepo + `","stamp":"x/y","file":"a.json","content":"eA==","subject":"s"}`,
		"a dot stamp":          `{"act":"state","repository":"` + personActStateRepo + `","stamp":"a..b","file":"a.json","content":"eA==","subject":"s"}`,
		"a leaving file":       `{"act":"state","repository":"` + personActStateRepo + `","stamp":"a","file":"../a.json","content":"eA==","subject":"s"}`,
		"a git file":           `{"act":"state","repository":"` + personActStateRepo + `","stamp":"a","file":".git/config","content":"eA==","subject":"s"}`,
		"a stamp on a starter": `{"act":"starter","repository":"` + personActRepo + `","stamp":"a","content":"eA==","subject":"s"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, up, _, _ := personActSvc(t)
			resp, body := s.callPerson(t, PersonActPath, raw, s.personToken(testPersonAccount))
			proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "refused")
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls", n)
			}
			s.onlyAuditLine(t)
		})
	}
}

func TestPersonActRefusesExistingBranch(t *testing.T) {
	s, up, bb, _ := personActSvc(t)
	bb.branches["fugaro/starter-fugaro-yaml"] = true
	resp, body := s.personActCall(t, starterReq(), s.personToken(testPersonAccount))
	e := proxyRefused(t, resp, body, StatusRequestRefused, ErrorRequestRefused, "exists")
	if !strings.Contains(e.Message, "delete it") {
		t.Errorf("the refusal %q does not say what to do", e.Message)
	}
	if n := len(srcPosts(t, up)); n != 0 {
		t.Errorf("the service wrote %d commits to a branch that exists", n)
	}
	checkActLine(t, s, s.slug, ErrorRequestRefused)

	// A pull request already open on it is returned and nothing is written.
	s2, up2, bb2, _ := personActSvc(t)
	bb2.branches["fugaro/starter-fugaro-yaml"], bb2.openPR["fugaro/starter-fugaro-yaml"] = true, true
	resp, body = s2.personActCall(t, starterReq(), s2.personToken(testPersonAccount))
	if ans := personActAnswer(t, resp, body); ans.URL != personActPRURL || ans.Pushed {
		t.Errorf("the answer = %+v, want the open pull request and no push", ans)
	}
	if n := len(srcPosts(t, up2)); n != 0 {
		t.Errorf("the service wrote %d commits for a pull request already open", n)
	}
	checkActLine(t, s2, s2.slug, StatusOK)
}

func TestPersonActRateLimited(t *testing.T) {
	s, up, _, _ := personActSvc(t)
	tok := s.personToken(testPersonAccount)
	for i := 0; i < mergeMintPerRepo; i++ {
		resp, body := s.personActCall(t, stateReq("s"+string(rune('a'+i))), tok)
		personActAnswer(t, resp, body)
	}
	resp, body := s.personActCall(t, stateReq("sz"), tok)
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "10 times an hour")
	if n := len(srcPosts(t, up)); n != mergeMintPerRepo {
		t.Errorf("the service wrote %d commits, want %d", n, mergeMintPerRepo)
	}
	lines := s.auditLines(t)
	if len(lines) != mergeMintPerRepo+1 || auditField(lines[len(lines)-1], "status") != ErrorStateUnavailable {
		t.Errorf("the lines = %d, last %v", len(lines), lines[len(lines)-1])
	}
}

func TestPersonActAuditFailsClosed(t *testing.T) {
	s, up, _, _ := personActSvc(t, func(_ *svc, cfg *Config) {
		cfg.AuditLog = &recordHandler{err: errors.New("the log is not recording")}
	})
	resp, body := s.personActCall(t, starterReq(), s.personToken(testPersonAccount))
	proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "audited")
	if n := len(srcPosts(t, up)); n != 0 {
		t.Errorf("an act that could not be audited wrote %d commits", n)
	}
	for _, c := range up.calls() {
		if c.method != http.MethodGet {
			t.Errorf("an act that could not be audited made %s %s", c.method, c.path)
		}
	}
}

func TestPersonActCrossClass(t *testing.T) {
	s, up, _, _ := personActSvc(t)
	for name, tok := range map[string]string{
		"a run's job":     s.jobToken(),
		"a build":         s.buildToken(),
		"an orchestrator": s.personToken(testOrchestratorAccount),
		"a coordinator":   s.personToken(testCoordinatorAccount),
		"a verifier":      s.personToken(testVerifierSA),
	} {
		resp, body := s.personActCall(t, starterReq(), tok)
		if resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d, want %d: %s", name, resp.StatusCode, StatusUnverified, body)
		}
	}
	if n := up.count(); n != 0 || len(s.auditLines(t)) != 0 {
		t.Errorf("a caller of another class reached the upstream %d times and wrote %d lines", n, len(s.auditLines(t)))
	}
	// And a person is refused on the run and build routes.
	person := s.personToken(testPersonAccount)
	for _, path := range []string{MintPath, BuildTokenPath, MessagesPath} {
		resp, body := s.callPerson(t, path, `{}`, person)
		if resp.StatusCode == http.StatusOK {
			t.Errorf("a person was served on %s: %s", path, body)
		}
		_, _ = io.Discard.Write(body)
	}
}
