package credsvc

// The accounts listing of the person check route (docs/followup-trust, R12, R13).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

const (
	accountsMembers = "api.bitbucket.org/2.0/workspaces/acme/members"
	accountsRepo    = "api.bitbucket.org/2.0/repositories/acme/app"
	accountsPRs     = accountsRepo + "/pullrequests"
	accountsGitHub  = "api.github.com/repos/acme/app/collaborators"
)

// accountsFake answers both hosts by "host/path"; what it does not hold is a 404.
type accountsFake struct {
	mu     sync.Mutex
	status map[string]int
	body   map[string]string
	asked  []string
}

func (f *accountsFake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	at := r.URL.Host + r.URL.Path
	f.asked = append(f.asked, at)
	body, ok := f.body[at]
	status := http.StatusOK
	if !ok {
		status = http.StatusNotFound
	}
	if s := f.status[at]; s != 0 {
		// A refusal whose body echoes the credential and names a person.
		status, body = s, `{"message":"ana@example.com `+r.Header.Get("Authorization")+`"}`
	}
	if status < 0 {
		return nil, errors.New("no route for ana@example.com")
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// accountsSvc is trustSvc with the person on the deployed list, an admin on the
// roster, and both hosts answering. Its legacy token covers the whole workspace.
func accountsSvc(t *testing.T, records *trustRecords, mutate ...func(*svc, *Config)) (*svc, *accountsFake) {
	t.Helper()
	if records == nil {
		records = trustWorld(scopeGrant(t, "user:"+testPersonAccount, accesslib.RoleAdmin, "project"))
	}
	f := &accountsFake{status: map[string]int{}, body: map[string]string{
		"api.github.com/repos/acme/app/installation":        `{"id":11}`,
		"api.github.com/app/installations/11/access_tokens": `{"token":"` + fakeCred(t, "installation") + `","expires_at":"2099-01-01T00:00:00Z"}`,
		accountsGitHub: `[{"id":1001,"login":"ana","type":"User","name":"Ana"},{"id":1002,"login":"ben","type":"User"},
			{"id":1003,"login":"ci[bot]","type":"Bot"},{"login":"ghost","type":"User"}]`,
		accountsMembers: `{"values":[{"user":{"type":"user","account_id":"b:1","nickname":"ana","display_name":"Ana"}},
			{"user":{"type":"app_user","account_id":"b:9","nickname":"ci"}},{"user":{"type":"user","nickname":"gone"}}]}`,
		accountsRepo: `{"is_private":true}`,
		accountsPRs: `{"values":[{"author":{"type":"user","account_id":"b:1","nickname":"ana","display_name":"Ana"},
			"reviewers":[{"type":"user","account_id":"b:2","nickname":"ben","display_name":"Ben"}],
			"participants":[{"user":{"type":"user","account_id":"b:1","nickname":"ana","display_name":"Ana"}}]}]}`,
	}}
	s := trustSvc(t, records, append([]func(*svc, *Config){func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Auth, s.auth = a, a
		cfg.Client = &http.Client{Transport: f}
		cfg.RepoAppIDs = map[string]string{githubSlug(t, "acme/app"): testAppID}
	}}, mutate...)...)
	return s, f
}

func accountsReq(repo string) creds.PersonCheckRequest {
	return creds.PersonCheckRequest{Check: creds.PersonCheckGitAccounts, Repository: repo}
}

func (s *svc) accountsAsk(t *testing.T, repo string) (*http.Response, []byte) {
	t.Helper()
	return s.personCheckCall(t, accountsReq(repo), s.personToken(testPersonAccount))
}

// repoTokenOnly leaves no token that covers the whole workspace.
func repoTokenOnly(t *testing.T) func(*svc, *Config) {
	return func(s *svc, _ *Config) {
		s.policy.shared = decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, "allow_repos": ["github/acme/*", "bitbucket/acme/*"],
			"bitbucket_token": {"allow_repos": ["bitbucket/acme/app"]}}`)
	}
}

func TestGitAccounts(t *testing.T) {
	ana, ben := creds.PersonCheckAccount{ID: "b:1", Handle: "ana", Name: "Ana"}, creds.PersonCheckAccount{ID: "b:2", Handle: "ben", Name: "Ben"}
	both := creds.PersonCheckAnswer{Accounts: []creds.PersonCheckAccount{ana, ben}, Partial: true}
	for name, c := range map[string]struct {
		repo       string
		change     func(*svc, *Config)
		status     map[string]int
		want       creds.PersonCheckAnswer
		credential string
	}{
		"GitHub": {repo: trustGitHubRepo, credential: config.GitHubAppKeySecret, want: creds.PersonCheckAnswer{
			Accounts: []creds.PersonCheckAccount{{ID: "1001", Handle: "ana", Name: "Ana"}, {ID: "1002", Handle: "ben"}}}},
		"Bitbucket members":     {want: creds.PersonCheckAnswer{Accounts: []creds.PersonCheckAccount{ana}}},
		"no workspace token":    {change: repoTokenOnly(t), status: map[string]int{accountsMembers: 500}, want: both},
		"members refused (403)": {status: map[string]int{accountsMembers: 403}, want: both},
		"members refused (404)": {status: map[string]int{accountsMembers: 404}, want: both},
	} {
		t.Run(name, func(t *testing.T) {
			change := c.change
			if change == nil {
				change = func(*svc, *Config) {}
			}
			s, f := accountsSvc(t, nil, change)
			f.status = c.status
			repo, slug, credential := c.repo, githubSlug(t, "acme/app"), c.credential
			if repo == "" {
				repo, slug, credential = trustBitbucketRepo, bitbucketSlug(t, "acme/app"), config.BitbucketSecret
			}
			resp, body := s.accountsAsk(t, repo)
			if ans := checkAnswer(t, resp, body); !reflect.DeepEqual(ans, c.want) {
				t.Errorf("answer = %+v, want %+v", ans, c.want)
			}
			line := s.onlyAuditLine(t)
			for field, want := range map[string]string{"caller": testPersonAccount, "purpose": PurposePersonCheck, "status": StatusOK, "repository": slug, "credential": credential} {
				if got := auditField(line, field); got != want {
					t.Errorf("the line's %s = %q, want %q", field, got, want)
				}
			}
		})
	}
}

func TestGitAccountsNeedsAnAdmin(t *testing.T) {
	me := "user:" + testPersonAccount
	grant := func(member string, role accesslib.Role, scope string) *trustRecords {
		return trustWorld(scopeGrant(t, member, role, scope))
	}
	implicit := func(_ *svc, cfg *Config) { cfg.Identity.ImplicitAdmins = []string{testPersonAccount} }
	none := func(migrated bool) *trustRecords {
		r := trustWorld()
		r.found, r.migrated = false, migrated
		return r
	}
	unreadable := trustWorld()
	unreadable.readErr = errors.New("ana@example.com")
	unmarked := none(false)
	unmarked.migratedErr = errors.New("ana@example.com")
	twice := grant(me, accesslib.RoleAdmin, "project")
	twice.grants = append(twice.grants, scopeGrant(t, "user:P"+testPersonAccount[1:], accesslib.RoleAdmin, "project"))
	for name, c := range map[string]struct {
		records *trustRecords
		change  func(*svc, *Config)
		want    int
	}{
		"admin":                         {records: grant(me, accesslib.RoleAdmin, "project"), want: 200},
		"admin in another case":         {records: grant("user:P"+testPersonAccount[1:], accesslib.RoleAdmin, "project"), want: 200},
		"operator":                      {records: grant(me, accesslib.RoleOperator, "project"), want: 403},
		"viewer":                        {records: grant(me, accesslib.RoleViewer, "project"), want: 403},
		"admin of the repository alone": {records: grant(me, accesslib.RoleAdmin, trustGitHubRepo), want: 403},
		"no grant":                      {records: grant(trustAna, accesslib.RoleAdmin, "project"), want: 403},
		"the last grant, revoked":       {records: none(true), want: 403},
		"spelled two ways":              {records: twice, want: 403},
		"no roster":                     {records: none(false), want: 403},
		"no roster, implicit admin":     {records: none(false), change: implicit, want: 200},
		"implicit admin":                {records: grant(trustAna, accesslib.RoleAdmin, "project"), change: implicit, want: 200},
		"an unreadable roster":          {records: unreadable, change: implicit, want: 503},
		"an unreadable mark":            {records: unmarked, change: implicit, want: 503},
		"no reader":                     {change: func(_ *svc, cfg *Config) { cfg.FollowUpTrust = nil }, want: 503},
	} {
		t.Run(name, func(t *testing.T) {
			change := c.change
			if change == nil {
				change = func(*svc, *Config) {}
			}
			s, f := accountsSvc(t, c.records, change)
			resp, body := s.accountsAsk(t, trustGitHubRepo)
			switch c.want {
			case 200:
				checkAnswer(t, resp, body)
			case 403:
				proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedJobIdentity, accountsAdminOnly)
			default:
				proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "roster")
			}
			if c.want != 200 && len(f.asked) != 0 {
				t.Errorf("a refused caller's question reached %v", f.asked)
			}
			s.onlyAuditLine(t)
			if strings.Contains(s.logs.String(), "ana@") {
				t.Errorf("the log names a person: %s", s.logs.String())
			}
		})
	}
}

func TestGitAccountsRefusesOtherClasses(t *testing.T) {
	s, f := accountsSvc(t, nil)
	for name, tok := range map[string]string{
		"a run's job":                       s.jobToken(),
		"a review job":                      s.reviewJobToken(),
		"a build":                           s.buildToken(),
		"a verifier":                        s.personToken(testVerifierSA),
		"an orchestrator":                   s.orchestratorToken(),
		"a coordinator":                     s.personToken(testCoordinatorAccount),
		"an admin not on the deployed list": s.personToken("ana@example.com"),
	} {
		if resp, body := s.personCheckCall(t, accountsReq(trustGitHubRepo), tok); resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d: %s", name, resp.StatusCode, body)
		}
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		resp, body := s.personCheckCall(t, accountsReq(trustGitHubRepo), s.personToken(testPersonAccount), func(r *http.Request) { r.Header.Set(h, "x") })
		proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
	}
	if len(f.asked) != 0 {
		t.Errorf("a caller of another class reached %v", f.asked)
	}
	ws := wsService(t, newWS2Scope(t, nil))
	raw, err := json.Marshal(accountsReq(trustGitHubRepo))
	if err != nil {
		t.Fatal(err)
	}
	if resp, body := ws.callPerson(t, PersonCheckPath, string(raw), ws.personToken(testPersonAccount)); resp.StatusCode != StatusUnverified {
		t.Errorf("a workspace service answered %d: %s", resp.StatusCode, body)
	}
}

func TestGitAccountsPublicIsSaid(t *testing.T) {
	for doc, want := range map[string]bool{`{"is_private":false}`: true, `{"is_private":true}`: false, `{}`: true} {
		s, f := accountsSvc(t, nil, repoTokenOnly(t))
		f.body[accountsRepo] = doc
		resp, body := s.accountsAsk(t, trustBitbucketRepo)
		if ans := checkAnswer(t, resp, body); !ans.Partial || ans.Public != want {
			t.Errorf("%s: partial %v, public %v, want public %v", doc, ans.Partial, ans.Public, want)
		}
	}
}

func TestGitAccountsNamesNoAddress(t *testing.T) {
	s, f := accountsSvc(t, nil)
	f.body[accountsGitHub] = `[{"id":1001,"login":"ana","type":"User","name":"Ana <ana@example.com>","email":"ana@example.com"}]`
	f.body[accountsMembers] = `{"values":[{"user":{"type":"user","account_id":"b:1","nickname":"ana@example.com","display_name":"Ana @ Acme"}}]}`
	for repo, want := range map[string]creds.PersonCheckAccount{
		trustGitHubRepo: {ID: "1001", Handle: "ana"}, trustBitbucketRepo: {ID: "b:1", Name: "Ana @ Acme"},
	} {
		resp, body := s.accountsAsk(t, repo)
		if ans := checkAnswer(t, resp, body); len(ans.Accounts) != 1 || ans.Accounts[0] != want {
			t.Errorf("%s answered %+v, want %+v", repo, ans.Accounts, want)
		}
	}

	for name, c := range map[string]struct {
		repo, at string
		status   int
		says     string
	}{
		"GitHub refuses":         {trustGitHubRepo, accountsGitHub, 403, "answered 403"},
		"no installation":        {trustGitHubRepo, "api.github.com/repos/acme/app/installation", 404, "answered 404"},
		"GitHub is unreachable":  {trustGitHubRepo, accountsGitHub, -1, "did not answer"},
		"Bitbucket breaks":       {trustBitbucketRepo, accountsMembers, 500, "answered 500"},
		"Bitbucket has no login": {trustBitbucketRepo, accountsMembers, 401, "answered 401"},
	} {
		t.Run(name, func(t *testing.T) {
			s, f := accountsSvc(t, nil)
			f.status[c.at] = c.status
			resp, body := s.accountsAsk(t, c.repo)
			proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, c.says)
			s.onlyAuditLine(t)
			for where, text := range map[string]string{"refusal": string(body), "audit": s.audit.String(), "log": s.logs.String()} {
				if strings.Contains(text, "ana@") || strings.Contains(text, "Bearer") {
					t.Errorf("the %s holds the host's text: %s", where, text)
				}
			}
		})
	}
}

// People type their own names, so an address comes in any shape.
func TestCheckAccountsDropsAnyAddress(t *testing.T) {
	type person struct{ ID, Handle, Name string }
	for name, want := range map[string]string{
		"Ana <ana@example.com>":         "",
		"Müller<mueller@example.com>":   "",
		"«ana@example.com»":             "",
		"ana@example.com/b@example.com": "",
		"ana@@example.com":              "",
		"Ana @ Acme":                    "Ana @ Acme",
		"@ana":                          "@ana",
	} {
		got := checkAccounts([]person{{ID: "1", Handle: name, Name: name}})[0]
		if got.ID != "1" || got.Handle != want || got.Name != want {
			t.Errorf("checkAccounts(%q) = %+v, want %q", name, got, want)
		}
	}
}

func TestGitAccountsBounds(t *testing.T) {
	selector := func(class bbtokens.RefusalClass) func(*svc, *Config) {
		return func(s *svc, cfg *Config) {
			repoTokenOnly(t)(s, cfg)
			cfg.Selector = trustSelector(class)
		}
	}
	for name, c := range map[string]struct {
		req    creds.PersonCheckRequest
		change func(*svc, *Config)
		status int
		says   string
	}{
		"no repository":       {req: accountsReq(""), status: 400, says: "provider/owner/name"},
		"no provider":         {req: accountsReq("acme/app"), status: 400, says: "provider/owner/name"},
		"another spelling":    {req: accountsReq("github/Acme/app"), status: 400, says: "provider/owner/name"},
		"an unknown provider": {req: accountsReq("gitlab/acme/app"), status: 400, says: "provider/owner/name"},
		"an App ID":           {req: creds.PersonCheckRequest{Check: creds.PersonCheckGitAccounts, Repository: trustGitHubRepo, AppID: testAppID}, status: 400, says: "nothing else"},
		"not admitted":        {req: accountsReq("github/other/app"), status: 400, says: "inventory"},
		"no App key":          {req: accountsReq(trustGitHubRepo), change: func(s *svc, _ *Config) { s.src.docs = [][]byte{testBundleDoc(t)} }, status: 503, says: "pass the account ID"},
		"no App ID":           {req: accountsReq(trustGitHubRepo), change: func(_ *svc, cfg *Config) { cfg.RepoAppIDs = nil }, status: 503, says: "pass the account ID"},
		"no bundle":           {req: accountsReq(trustGitHubRepo), change: func(s *svc, _ *Config) { s.src.errs = []error{errors.New("gone")} }, status: 503, says: "pass the account ID"},
		"no Bitbucket token":  {req: accountsReq(trustBitbucketRepo), change: func(s *svc, _ *Config) { s.src.docs = [][]byte{mintBundleDoc(t)} }, status: 503, says: "pass the account ID"},
		"no token covers it":  {req: accountsReq(trustBitbucketRepo), change: selector(bbtokens.ClassNotCovered), status: 503, says: "pass the account ID"},
		"an unreadable project": {req: accountsReq(trustBitbucketRepo), change: func(s *svc, cfg *Config) {
			s.policy.shared = trustPolicy(t, `"bitbucket/acme/core/*"`)
			cfg.Selector = trustSelector(bbtokens.ClassThrottled)
		}, status: 503, says: "pass the account ID"},
	} {
		t.Run(name, func(t *testing.T) {
			change := c.change
			if change == nil {
				change = func(*svc, *Config) {}
			}
			s, f := accountsSvc(t, nil, change)
			resp, body := s.personCheckCall(t, c.req, s.personToken(testPersonAccount))
			typ := ErrorStateUnavailable
			if c.status == 400 {
				typ = ErrorRequestRefused
			}
			proxyRefused(t, resp, body, c.status, typ, c.says)
			if len(f.asked) != 0 {
				t.Errorf("a host was asked %v", f.asked)
			}
			s.onlyAuditLine(t)
		})
	}

	t.Run("more than 2000", func(t *testing.T) {
		s, f := accountsSvc(t, nil)
		f.body[accountsMembers] = `{"values":[],"next":"https://` + accountsMembers + `?page=2"}`
		resp, body := s.accountsAsk(t, trustBitbucketRepo)
		proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "more than 2000")

		s, f = accountsSvc(t, nil, repoTokenOnly(t))
		var people []string
		for i := range maxGitAccounts + 1 {
			people = append(people, fmt.Sprintf(`{"account_id":"b:%d"}`, i))
		}
		f.body[accountsPRs] = `{"values":[{"reviewers":[` + strings.Join(people, ",") + `]}]}`
		resp, body = s.accountsAsk(t, trustBitbucketRepo)
		proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "more than 2000")
	})

	t.Run("the 61st in an hour", func(t *testing.T) {
		records := trustWorld(scopeGrant(t, "user:"+testPersonAccount, accesslib.RoleOperator, "project"))
		s, f := accountsSvc(t, records)
		// The refused spend none of the limit, so they cannot shut an admin out.
		for range accountListsPerHour + 1 {
			resp, body := s.accountsAsk(t, trustBitbucketRepo)
			proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedJobIdentity, accountsAdminOnly)
		}
		records.grants = []accesslib.Grant{scopeGrant(t, "user:"+testPersonAccount, accesslib.RoleAdmin, "project")}
		for range accountListsPerHour {
			resp, body := s.accountsAsk(t, trustBitbucketRepo)
			checkAnswer(t, resp, body)
		}
		before := len(f.asked)
		resp, body := s.accountsAsk(t, trustBitbucketRepo)
		proxyRefused(t, resp, body, StatusUnavailable, ErrorStateUnavailable, "60 times an hour")
		if len(f.asked) != before {
			t.Error("a limited listing still asked the host")
		}
		if n := len(s.auditLines(t)); n != 2*(accountListsPerHour+1) {
			t.Errorf("%d audit lines", n)
		}
	})
}
