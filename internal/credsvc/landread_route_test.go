package credsvc

// The reads a landing needs, asked by the orchestrator: the Bitbucket adapter's
// own LandRead through the real handler, and the same calls refused for every
// other caller.

import (
	"context"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitproxy"
)

var (
	landHead = strings.Repeat("a", 40)
	landBase = strings.Repeat("b", 40)
	landSpec = landHead + ".." + landBase
)

func TestLandReadRouteServesTheAdaptersRead(t *testing.T) {
	s, up := orchestratorProxySvc(t)
	repoPath := "/2.0/repositories/" + testBitbucketRepo
	diffstat := repoPath + "/diffstat/" + landSpec
	yaml := repoPath + "/src/" + landBase + "/fugaro.yaml"
	up.mu.Lock()
	up.answer = func(r *http.Request) proxyAnswer {
		branch, named := strings.CutPrefix(r.URL.Query().Get("q"), `name="`)
		body, ok := map[string]string{
			repoPath + "/pullrequests/3": `{"id":3,"state":"OPEN","author":{"uuid":"{f}"},"source":{"branch":{"name":"fugaro/x"},"commit":{"hash":"` + landHead[:12] +
				`"},"repository":{"full_name":"` + testBitbucketRepo + `"}},"destination":{"branch":{"name":"main"}}}`,
			diffstat:                                 `{"values":[{"status":"added","new":{"path":"a.go"}}],"next":"https://api.bitbucket.org` + diffstat + `?topic=true&pagelen=100&page=2"}`,
			repoPath + "/file-conflicts/" + landSpec: `{"values":[]}`,
			repoPath + "/commit/" + landHead + "/statuses": `{"values":[]}`,
			repoPath + "/commits/" + landBase:              `{"values":[{"hash":"` + landBase + `"}]}`,
			repoPath + "/commits/" + landHead:              `{"values":[{"hash":"` + landHead + `","parents":[{"hash":"` + landBase + `"}]}]}`,
			repoPath + "/commit/" + landBase + "/statuses": `{"values":[{"state":"SUCCESSFUL"}]}`,
			yaml: "version: 1\n",
		}[r.URL.Path]
		switch {
		case r.URL.Path == repoPath+"/refs/branches" && named:
			name, sha := strings.TrimSuffix(branch, `"`), landBase
			if name == "fugaro/x" {
				sha = landHead
			}
			body, ok = `{"values":[{"name":"`+name+`","target":{"hash":"`+sha+`"}}]}`, true
		case r.URL.Path == diffstat && r.URL.Query().Get("page") == "2":
			body = `{"values":[{"status":"removed","old":{"path":"b.go"}}]}`
		}
		if !ok || r.Method != http.MethodGet {
			return proxyAnswer{status: http.StatusTeapot}
		}
		ctype := "application/json"
		if r.URL.Path == yaml {
			ctype = "text/plain"
		}
		return proxyAnswer{header: http.Header{"Content-Type": {ctype}}, body: []byte(body)}
	}
	up.mu.Unlock()

	owner, name, _ := strings.Cut(testBitbucketRepo, "/")
	tok := s.personToken(testOrchestratorSA)
	p, err := bitbucket.PersonProxy(s.http.URL, owner, name, func(context.Context) (string, error) { return tok, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.LandRead(t.Context(), 3, landHead)
	if err != nil {
		t.Fatalf("LandRead: %v", err)
	}
	if strings.Join(got.Paths, " ") != "a.go b.go" || !got.PathsComplete || got.BaseSHA != landBase ||
		got.Conflict != gitprov.LandConflictNone || got.Checks != gitprov.LandChecksNone || got.BaseWithoutChecks {
		t.Errorf("read %+v", got)
	}
	if data, err := p.Contents(t.Context(), "fugaro.yaml", landBase); err != nil || string(data) != "version: 1\n" {
		t.Errorf("fugaro.yaml at the base = %q, %v", data, err)
	}
	lines := auditLines(t, s.audit)
	if len(lines) != up.count() {
		t.Errorf("%d audit lines for %d calls", len(lines), up.count())
	}
	for _, l := range lines {
		if l["caller"] != testOrchestratorSA || l["purpose"] != PurposeBitbucketRead || l["status"] != StatusOK {
			t.Errorf("the audit line = %v", l)
		}
	}
}

// landOnlyReads are the calls no other caller had before, or has now.
func landOnlyReads() map[string]string {
	return map[string]string{
		"the changed files":    proxyRESTPath("/diffstat/" + landSpec + "?topic=true&pagelen=100"),
		"the conflicts":        proxyRESTPath("/file-conflicts/" + landSpec),
		"the checks":           proxyRESTPath("/commit/" + landHead + "/statuses?pagelen=100"),
		"the commits":          proxyRESTPath("/commits/" + landBase + "?pagelen=10"),
		"the branch's commits": proxyRESTPath("/commits/" + landHead + "?pagelen=100"),
	}
}

func TestLandReadRouteRefusesEveryOtherCaller(t *testing.T) {
	for read, rest := range landOnlyReads() {
		for caller, call := range map[string]func(*svc) (*http.Response, []byte){
			"a person": func(s *svc) (*http.Response, []byte) {
				return s.personProxyCall(t, http.MethodGet, rest, s.personToken(testPersonAccount))
			},
			"the coordinator": func(s *svc) (*http.Response, []byte) {
				return s.personProxyCall(t, http.MethodGet, rest, s.personToken(testCoordinatorAccount))
			},
			"a run": func(s *svc) (*http.Response, []byte) {
				return s.proxyCall(t, http.MethodGet, proxyPath(rest), nil)
			},
		} {
			t.Run(read+" for "+caller, func(t *testing.T) {
				s, up, _ := personProxySvc(t)
				resp, body := call(s)
				proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
				if n := up.count(); n != 0 {
					t.Errorf("the upstream saw %d calls, want none", n)
				}
				s.onlyAuditLine(t)
			})
		}
		t.Run(read+" for a build", func(t *testing.T) {
			s, up, _ := buildProxySvc(t)
			buildGrant(t, s)
			before := len(s.auditLines(t))
			resp, body := s.buildProxyCall(t, http.MethodGet, proxyPath(rest), nil)
			proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls, want none", n)
			}
			if n := len(s.auditLines(t)) - before; n != 1 {
				t.Errorf("the refusal wrote %d audit lines, want one", n)
			}
		})
		t.Run(read+" for a review job", func(t *testing.T) {
			s, up, _ := proxyReviewSvc(t)
			resp, body := s.proxyCallAs(t, http.MethodGet, proxyPath(rest), nil, s.reviewRunTokenOf(t, testBitbucketRepo, 3), s.reviewJobToken(), s.job)
			proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonCallNotAllowed)
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls, want none", n)
			}
			s.onlyAuditLine(t)
		})
		for caller, account := range map[string]string{"a verifier": testVerifierSA, "a launcher outside the people list": testLauncherAccount} {
			t.Run(read+" for "+caller, func(t *testing.T) {
				s, up, _ := proxySvc(t, func(s *svc, cfg *Config) {
					ac := s.auth.cfg
					ac.PersonAccounts = []string{testPersonAccount}
					ac.VerifierAccounts = []string{testVerifierSA}
					a, err := NewAuthenticator(ac)
					if err != nil {
						t.Fatal(err)
					}
					cfg.Auth = a
				})
				resp, body := s.personProxyCall(t, http.MethodGet, rest, s.personToken(account))
				if resp.StatusCode != StatusUnverified || up.count() != 0 {
					t.Errorf("HTTP %d %s, and the upstream saw %d calls", resp.StatusCode, body, up.count())
				}
			})
		}
	}
}

func TestLandReadRouteServesNothingBesideTheRead(t *testing.T) {
	for name, tc := range map[string]struct{ method, rest string }{
		"another file":                {http.MethodGet, "/src/" + landBase + "/secrets.env"},
		"a fugaro.yaml elsewhere":     {http.MethodGet, "/src/" + landBase + "/sub/fugaro.yaml"},
		"fugaro.yaml as a listing":    {http.MethodGet, "/src/" + landBase + "/fugaro.yaml/"},
		"fugaro.yaml at a name":       {http.MethodGet, "/src/main/fugaro.yaml"},
		"fugaro.yaml at a short hash": {http.MethodGet, "/src/deadbee/fugaro.yaml"},
		"a diff by short hashes":      {http.MethodGet, "/diffstat/deadbee.." + landBase},
		"conflicts by a short base":   {http.MethodGet, "/file-conflicts/" + landHead + "..deadbee"},
		"checks at a short hash":      {http.MethodGet, "/commit/deadbee/statuses"},
		"commits from a short hash":   {http.MethodGet, "/commits/deadbee"},
		"every branch":                {http.MethodGet, "/refs/branches"},
		"another branch filter":       {http.MethodGet, "/refs/branches?q=name%7E%22a%22"},
		"a filter with more in it":    {http.MethodGet, "/refs/branches?q=name%3D%22a%22+OR+name%3D%22b%22"},
		"one commit":                  {http.MethodGet, "/commit/" + landHead},
		"a diff by branch":            {http.MethodGet, "/diffstat/main..dev"},
		"the whole diff":              {http.MethodGet, "/diff/" + landSpec},
		"a diff by other rules":       {http.MethodGet, "/diffstat/" + landSpec + "?topic=false"},
		"a status written":            {http.MethodPost, "/commit/" + landHead + "/statuses/build"},
		"a status list by POST":       {http.MethodPost, "/commit/" + landHead + "/statuses"},
		"a merge":                     {http.MethodPost, "/pullrequests/3/merge"},
		"branch restrictions":         {http.MethodGet, "/branch-restrictions"},
	} {
		t.Run(name, func(t *testing.T) {
			s, up := orchestratorProxySvc(t)
			resp, body := s.personProxyCall(t, tc.method, proxyRESTPath(tc.rest), s.personToken(testOrchestratorSA))
			if resp.StatusCode != http.StatusBadRequest || up.count() != 0 {
				t.Errorf("HTTP %d %s, and the upstream saw %d calls", resp.StatusCode, body, up.count())
			}
			s.onlyAuditLine(t)
		})
	}
	s, up := orchestratorProxySvc(t)
	resp, body := s.personProxyCall(t, http.MethodGet, "2.0/repositories/"+personOtherRepo+"/diffstat/"+landSpec, s.personToken(testOrchestratorSA))
	proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonNotAdmitted)
	if up.count() != 0 {
		t.Error("another repository's diff reached Bitbucket")
	}
}

// On GitHub the read is a token of the orchestrator's own: read only, for the
// one repository named.
func TestLandReadRouteMintsAReadOnlyTokenForOneRepository(t *testing.T) {
	s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	if resp, body := s.readGitHub(t, testRepoPath, testAppID, testOrchestratorSA); resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d %s", resp.StatusCode, body)
	}
	got := allMintedPermissions(t, gh)
	want := map[string]string{"pull_requests": "read", "metadata": "read", "checks": "read", "statuses": "read", "contents": "read"}
	if len(got) != 1 || !maps.Equal(got[0], want) {
		t.Errorf("the mints asked for %v, want one of %v", got, want)
	}
	_, mint := gh.both(t)
	if _, name, _ := strings.Cut(testRepoPath, "/"); !strings.Contains(mint.body, `"repositories":["`+name+`"]`) {
		t.Errorf("the mint is not for the one repository: %s", mint.body)
	}
}

func TestCoordinatorReadSetUnchanged(t *testing.T) {
	if got := github.CoordinatorTokenPermissions(); !maps.Equal(got, narrowRead) {
		t.Errorf("the coordinator's set is %v, want %v", got, narrowRead)
	}
	if got, want := github.PersonReadTokenPermissions(), (map[string]string{"contents": "read", "pull_requests": "read", "metadata": "read"}); !maps.Equal(got, want) {
		t.Errorf("a person's set is %v, want %v", got, want)
	}
}
