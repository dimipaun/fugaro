package credsvc

// The orchestrator's git reads (G6a): the daemon's triage reads one pull
// request and its checks, through the GitHub read mint and the Bitbucket
// proxy's person half, and nothing else.

import (
	"encoding/json"
	"maps"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitproxy"
)

func orchestratorAdmitted(t *testing.T) func(*svc, *Config) {
	return func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.OrchestratorAccounts = []string{testOrchestratorSA}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
	}
}

func TestOrchestratorGitHubReadIsNarrowAndAudited(t *testing.T) {
	s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, body := s.readGitHub(t, testRepoPath, testAppID, testOrchestratorSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the orchestrator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	_, mint := gh.both(t)
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatal(err)
	}
	if want := github.CoordinatorTokenPermissions(); !maps.Equal(sent.Permissions, want) {
		t.Errorf("the orchestrator's mint asked for %v, want %v", sent.Permissions, want)
	}
	lines := auditLines(t, s.audit)
	if len(lines) != 1 || lines[0]["caller"] != testOrchestratorSA || lines[0]["purpose"] != PurposeGitHubRead || lines[0]["status"] != StatusOK {
		t.Fatalf("the audit lines = %v, want one ok github_read line for the orchestrator", lines)
	}
}

func TestOrchestratorGitHubReadRefusals(t *testing.T) {
	s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, body := s.readGitHub(t, "acme/elsewhere", testAppID, testOrchestratorSA)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("a repository outside allow_repos: HTTP %d %s", resp.StatusCode, body)
	}
	if lines := auditLines(t, s.audit); len(lines) != 1 || lines[0]["caller"] != testOrchestratorSA {
		t.Errorf("the refusal wrote %v, want exactly one line naming the orchestrator", lines)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub was reached %d times, want none", n)
	}
	// Its own class's audience only: a person's gcloud audience is refused, with no line.
	s2, _ := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, _ = s2.callPerson(t, githubReadPath, githubReadBody(testRepoPath, testAppID),
		s2.personToken(testOrchestratorSA, func(c map[string]any) { c["aud"] = GcloudAudience }))
	if resp.StatusCode != StatusUnverified {
		t.Errorf("the orchestrator on gcloud's audience: HTTP %d, want %d", resp.StatusCode, StatusUnverified)
	}
	if raw := s2.audit.String(); raw != "" {
		t.Errorf("an unverified caller wrote %q, want no line", raw)
	}
}

func orchestratorProxySvc(t *testing.T) (*svc, *proxyUpstream) {
	t.Helper()
	s, up, _ := proxySvc(t, orchestratorAdmitted(t))
	return s, up
}

func TestOrchestratorProxyReadsOnePullRequest(t *testing.T) {
	s, up := orchestratorProxySvc(t)
	up.answerWith(http.StatusOK, "{}")
	resp, body := s.personProxyCall(t, http.MethodGet, proxyRESTPath("/pullrequests/3"), s.personToken(testOrchestratorSA))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the orchestrator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	if got := up.only(t).path; got != "/2.0/repositories/"+testBitbucketRepo+"/pullrequests/3" {
		t.Errorf("the upstream saw %s", got)
	}
	line := s.onlyAuditLine(t)
	if auditField(line, "caller") != testOrchestratorSA || auditField(line, "status") != StatusOK {
		t.Errorf("the audit line = %v", line)
	}
}

func TestOrchestratorProxyRefusesEverythingElse(t *testing.T) {
	for _, tc := range []struct {
		name, method, rest, class string
	}{
		{"a file", http.MethodGet, proxyRESTPath("/src/main/fugaro.yaml"), gitproxy.ReasonCallNotAllowed},
		{"the branch list", http.MethodGet, proxyRESTPath("/refs/branches"), gitproxy.ReasonCallNotAllowed},
		{"a comment list", http.MethodGet, proxyRESTPath("/pullrequests/3/comments"), gitproxy.ReasonCallNotAllowed},
		{"a write", http.MethodPut, proxyRESTPath("/pullrequests/3"), gitproxy.ReasonCallNotAllowed},
		{"a fetch", http.MethodGet, proxyGitPath("info/refs") + "?service=git-upload-pack", gitproxy.ReasonCallNotAllowed},
		{"another repository", http.MethodGet, "2.0/repositories/" + personOtherRepo + "/pullrequests/3", gitproxy.ReasonNotAdmitted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up := orchestratorProxySvc(t)
			resp, body := s.personProxyCall(t, tc.method, tc.rest, s.personToken(testOrchestratorSA))
			proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, tc.class)
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls, want none", n)
			}
			if got := auditField(s.onlyAuditLine(t), "caller"); got != testOrchestratorSA {
				t.Errorf("the line's caller = %q, want the orchestrator", got)
			}
		})
	}
}
